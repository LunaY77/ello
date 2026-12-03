# pyright: strict
"""Logs ↔ Traces `contextvars` 关联、Loguru `patcher`、`TraceContextMiddleware` 与可观测性 API 单测。"""

from __future__ import annotations

import asyncio
import io
import json
from types import SimpleNamespace

import httpx
from fastapi import FastAPI
from loguru import logger

from ello.api.errors import register_exception_handlers
from ello.api.v1.observability import router as observability_router
from ello.config import TracingConfig
from ello.middleware.trace_context import TraceContextMiddleware
from ello.observability import (
    bind_log_context,
    get_log_context,
    install_loguru_trace_patcher,
    log_context_scope,
    reset_log_context,
)
from ello.observability.audit import RunScoreAuditStore
from ello.schemas.observability import RunScoreAuditEvent
from ello.services.realtime.redaction import REDACTED, InMemorySecretRegistry, SecretRedactor
from ello.tracing import (
    LangfuseScoresClient,
    TracingExportHealth,
    get_current_trace_context,
    new_trace_context,
    parse_traceparent_strict,
    trace_context_scope,
)

VALID_TRACE_ID = "4bf92f3577b34da6a3ce929d0e0e4736"
VALID_SPAN_ID = "00f067aa0ba902b7"
VALID_TRACEPARENT = f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-01"

API_TOKEN = "ello-api-bearer-token-998877"  # noqa: S105
LF_PK = "pk-lf-api-test-4455"
LF_SK = "sk-lf-api-secret-6677"
RUN_TOKEN = "ello-run-token-api-secret-8899"  # noqa: S105


async def test_log_context_scope_and_loguru_patcher_inject_trace_and_run_fields() -> None:
    """验证 `contextvars` 日志绑定、Loguru `patcher` 自动补齐活跃 trace_id/span_id 以及异步任务隔离。"""
    install_loguru_trace_patcher()
    buf = io.StringIO()
    sink_id = logger.add(buf, serialize=True, level="INFO")
    try:
        # 1. 仅存在活跃 tracing 上下文时，patcher 自动补齐 trace_id 与 span_id
        root_ctx = new_trace_context(trace_id=VALID_TRACE_ID, span_id=VALID_SPAN_ID)
        with (
            trace_context_scope(root_ctx),
            log_context_scope(run_id="run-01", session_id="sess-01", bot_id="bot-01"),
        ):
            logger.info("hello correlated log")

        # 2. 验证嵌套 bind_log_context / reset_log_context 与并发协程隔离
        async def worker(tag: str) -> dict[str, str]:
            token = bind_log_context(run_id=f"run-{tag}", session_id=f"sess-{tag}", bot_id=f"bot-{tag}")
            try:
                await asyncio.sleep(0)
                return get_log_context().to_extra()
            finally:
                reset_log_context(token)

        extra_a, extra_b = await asyncio.gather(worker("A"), worker("B"))
        assert extra_a["run_id"] == "run-A" and extra_b["run_id"] == "run-B"
        assert extra_a["bot_id"] == "bot-A" and extra_b["bot_id"] == "bot-B"
        assert get_log_context().to_extra() == {}
    finally:
        logger.remove(sink_id)

    lines = [json.loads(line) for line in buf.getvalue().splitlines() if line.strip()]
    assert len(lines) == 1
    extra = lines[0]["record"]["extra"]
    assert extra["trace_id"] == VALID_TRACE_ID
    assert extra["span_id"] == VALID_SPAN_ID
    assert extra["run_id"] == "run-01"
    assert extra["session_id"] == "sess-01"
    assert extra["bot_id"] == "bot-01"


async def test_trace_context_middleware_binds_tracing_and_loguru_and_returns_x_trace_id() -> None:
    """验证 `TraceContextMiddleware` 提取入站 `traceparent`、绑定 Loguru 上下文并回传 `x-trace-id`。"""
    install_loguru_trace_patcher()
    buf = io.StringIO()
    sink_id = logger.add(buf, serialize=True, level="INFO")

    app = FastAPI()
    app.add_middleware(TraceContextMiddleware)

    @app.get("/ping")
    async def ping() -> dict[str, str]:
        trace_ctx = get_current_trace_context()
        log_ctx = get_log_context()
        assert trace_ctx is not None
        logger.info("inside ping handler")
        return {
            "trace_id": trace_ctx.trace_id,
            "span_id": trace_ctx.span_id,
            "log_trace_id": log_ctx.trace_id or "",
            "log_span_id": log_ctx.span_id or "",
        }

    try:
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
            # 带入站 W3C traceparent
            resp1 = await client.get(
                "/ping",
                headers={"traceparent": VALID_TRACEPARENT, "tracestate": "ello=edge"},
            )
            assert resp1.status_code == 200
            data1 = resp1.json()
            assert data1["trace_id"] == VALID_TRACE_ID
            assert data1["log_trace_id"] == VALID_TRACE_ID
            assert data1["log_span_id"] == data1["span_id"]
            assert resp1.headers["x-trace-id"] == VALID_TRACE_ID
            assert parse_traceparent_strict(resp1.headers["traceparent"]).trace_id == VALID_TRACE_ID
            assert resp1.headers["tracestate"] == "ello=edge"

            # 无入站 traceparent 时自动生成新 trace_id
            resp2 = await client.get("/ping")
            assert resp2.status_code == 200
            data2 = resp2.json()
            assert len(data2["trace_id"]) == 32
            assert resp2.headers["x-trace-id"] == data2["trace_id"]
            assert data2["trace_id"] != VALID_TRACE_ID
    finally:
        logger.remove(sink_id)

    assert get_current_trace_context() is None
    assert get_log_context().to_extra() == {}

    records = [json.loads(line)["record"]["extra"] for line in buf.getvalue().splitlines() if line.strip()]
    assert any(rec.get("trace_id") == VALID_TRACE_ID for rec in records)


def _build_test_app(
    *,
    tracing_config: TracingConfig,
    export_health: TracingExportHealth,
    scores_client: LangfuseScoresClient | None,
    audit_store: RunScoreAuditStore,
    audit_events: list[RunScoreAuditEvent],
    environ: dict[str, str],
) -> FastAPI:
    app = FastAPI()
    register_exception_handlers(app)
    app.state.token = API_TOKEN.encode()
    app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))
    app.state.tracing_config = tracing_config
    app.state.tracing_export_health = export_health
    app.state.langfuse_scores_client = scores_client
    app.state.score_audit_store = audit_store
    app.state.score_audit_sink = audit_events.append
    app.state.observability_environ = environ
    app.add_middleware(TraceContextMiddleware)
    app.include_router(observability_router, prefix="/v1")
    return app


async def test_observability_status_auth_sanitization_and_zero_secret_leakage() -> None:
    """`GET /v1/observability/status` 强制鉴权、返回脱敏 URL/深链模板与导出健康，且绝不泄露凭据。"""
    health = TracingExportHealth()
    health.record_success(12)
    health.record_failure(
        3,
        f"upstream failed pk={LF_PK} sk={LF_SK} run={RUN_TOKEN}",
    )
    config = TracingConfig.model_validate(
        {
            "exporter": "langfuse",
            "content": "metadata",
            "langfuse": {
                "base_url": "http://user:secretpass@127.0.0.1:3000/?api_key=leakme",
                "public_key": LF_PK,
            },
        }
    )
    audit_store = RunScoreAuditStore()
    audit_events: list[RunScoreAuditEvent] = []
    app = _build_test_app(
        tracing_config=config,
        export_health=health,
        scores_client=None,
        audit_store=audit_store,
        audit_events=audit_events,
        environ={"LANGFUSE_SECRET_KEY": LF_SK, "ELLO_RUN_TOKEN": RUN_TOKEN},
    )

    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
        unauth = await client.get("/v1/observability/status")
        assert unauth.status_code == 401

        resp = await client.get(
            "/v1/observability/status",
            headers={"Authorization": f"Bearer {API_TOKEN}"},
        )
        assert resp.status_code == 200
        assert len(resp.headers["x-trace-id"]) == 32

    body = resp.json()
    raw_text = resp.text
    for leaked in (LF_PK, LF_SK, RUN_TOKEN, "secretpass", "leakme", API_TOKEN):
        assert leaked not in raw_text

    assert body["exporter"] == "langfuse"
    assert body["content_policy"] == "metadata"
    assert body["langfuse_configured"] is True
    assert body["langfuse_base_url"] == "http://127.0.0.1:3000"
    assert body["trace_url_template"] == "http://127.0.0.1:3000/trace/{trace_id}"
    assert body["export_health"]["exported_spans"] == 12
    assert body["export_health"]["failed_exports"] == 1
    assert body["export_health"]["dropped_spans"] == 3
    assert REDACTED in body["export_health"]["last_error"]


async def test_post_run_score_records_local_audit_forwards_to_langfuse_and_rejects_extra_fields() -> None:
    """`POST /v1/runs/{run_id}/score` 强制 `extra="forbid"`、本地审计脱敏落盘并异步上报 Langfuse。"""
    forwarded_payloads: list[dict[str, object]] = []

    def mock_langfuse(request: httpx.Request) -> httpx.Response:
        forwarded_payloads.append(json.loads(request.content.decode("utf-8")))
        return httpx.Response(201, json={"id": "lf-remote-score-42"})

    config = TracingConfig.model_validate(
        {
            "exporter": "langfuse",
            "langfuse": {"base_url": "http://127.0.0.1:3000", "public_key": LF_PK},
        }
    )
    scores_client = LangfuseScoresClient(
        base_url="http://127.0.0.1:3000",
        public_key=LF_PK,
        secret_key=LF_SK,
        transport=httpx.MockTransport(mock_langfuse),
        redactor=SecretRedactor(InMemorySecretRegistry([RUN_TOKEN])),
    )
    audit_store = RunScoreAuditStore()
    audit_events: list[RunScoreAuditEvent] = []
    app = _build_test_app(
        tracing_config=config,
        export_health=TracingExportHealth(),
        scores_client=scores_client,
        audit_store=audit_store,
        audit_events=audit_events,
        environ={"LANGFUSE_SECRET_KEY": LF_SK, "ELLO_RUN_TOKEN": RUN_TOKEN},
    )

    run_id = "f" * 32
    headers = {"Authorization": f"Bearer {API_TOKEN}"}
    transport = httpx.ASGITransport(app=app)
    async with scores_client, httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
        # 未知字段触发 extra="forbid" -> 422
        bad = await client.post(
            f"/v1/runs/{run_id}/score",
            headers=headers,
            json={"name": "user_feedback", "value": True, "unexpected_field": "nope"},
        )
        assert bad.status_code == 422

        # 合法评分（包含敏感凭据，必须被全面脱敏）
        ok = await client.post(
            f"/v1/runs/{run_id}/score",
            headers=headers,
            json={
                "name": "verifier_score",
                "value": 0.95,
                "source": "verifier",
                "observation_id": "span-obs-1",
                "comment": f"passed with {LF_SK} and {RUN_TOKEN}",
                "metadata": {"verifier": "be-verifier", "secret_key": "raw-secret"},
            },
        )
        assert ok.status_code == 200
        payload = ok.json()

    assert payload["score_id"] == "lf-remote-score-42"
    assert payload["run_id"] == run_id
    assert payload["trace_id"] == run_id
    assert payload["recorded_locally"] is True
    assert payload["langfuse_forwarded"] is True
    assert payload["langfuse_error"] is None

    # 本地审计存储与转发载荷均零秘密泄漏
    assert len(audit_events) == 1
    assert len(audit_store.list_recent(run_id=run_id)) == 1
    assert len(forwarded_payloads) == 1
    combined_dump = json.dumps(audit_events[0].model_dump(mode="json")) + json.dumps(forwarded_payloads[0])
    for leaked in (LF_SK, LF_PK, RUN_TOKEN, "raw-secret"):
        assert leaked not in combined_dump
    assert REDACTED in (audit_events[0].comment or "")


async def test_post_run_score_degrades_safely_when_langfuse_is_unreachable() -> None:
    """Langfuse 不可达时，`POST /v1/runs/{run_id}/score` 仍成功落本地审计并优雅返回降级状态。"""

    def broken_langfuse(request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError(f"cannot connect using {LF_SK}")

    config = TracingConfig.model_validate(
        {
            "exporter": "langfuse",
            "langfuse": {"base_url": "http://127.0.0.1:3000", "public_key": LF_PK},
        }
    )
    scores_client = LangfuseScoresClient(
        base_url="http://127.0.0.1:3000",
        public_key=LF_PK,
        secret_key=LF_SK,
        transport=httpx.MockTransport(broken_langfuse),
    )
    audit_store = RunScoreAuditStore()
    audit_events: list[RunScoreAuditEvent] = []
    app = _build_test_app(
        tracing_config=config,
        export_health=TracingExportHealth(),
        scores_client=scores_client,
        audit_store=audit_store,
        audit_events=audit_events,
        environ={"LANGFUSE_SECRET_KEY": LF_SK},
    )

    transport = httpx.ASGITransport(app=app)
    async with scores_client, httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
        resp = await client.post(
            "/v1/runs/run-degraded/score",
            headers={"Authorization": f"Bearer {API_TOKEN}"},
            json={"name": "user_feedback", "value": False, "trace_id": VALID_TRACE_ID},
        )
        assert resp.status_code == 200
        body = resp.json()

    assert body["recorded_locally"] is True
    assert body["langfuse_forwarded"] is False
    assert body["langfuse_error"] is not None
    assert LF_SK not in body["langfuse_error"]
    assert len(audit_store.list_recent(run_id="run-degraded")) == 1
