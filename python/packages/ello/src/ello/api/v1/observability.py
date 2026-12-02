# pyright: strict
"""可观测性控制面 API 与入站 Trace 中间件（`/v1/observability/status`、`/v1/runs/{run_id}/score`）。

本模块不导入 `opentelemetry.sdk`，可在 `[tracing] exporter = "none"` 时零开销加载。
"""

from __future__ import annotations

import os
import threading
from collections import deque
from collections.abc import Awaitable, Callable, Mapping, Sequence
from datetime import UTC, datetime
from typing import Annotated, Any, Literal, cast
from uuid import uuid4

from fastapi import APIRouter, Depends, Path, Request
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue
from starlette.types import ASGIApp, Message, Receive, Scope, Send

from ello.core.settings import ContentPolicy, TracingConfig
from ello.observability import log_context_scope
from ello.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.tracing.context import (
    W3CTraceContext,
    extract_trace_context,
    is_valid_trace_id,
    new_trace_context,
    trace_context_scope,
    trace_identity,
)
from ello.tracing.health import (
    TracingExportHealth,
    TracingExportHealthSnapshot,
    get_process_export_health,
)
from ello.tracing.scores import (
    LangfuseScoresClient,
    ScoreDataType,
    ScoreResult,
    ScoreSubmission,
    infer_score_data_type,
    langfuse_trace_url_template,
    sanitize_langfuse_base_url,
)

from ..deps import require_auth

_DEFAULT_AUDIT_CAPACITY = 1000
_SENSITIVE_ENV_VARS: tuple[str, ...] = (
    "LANGFUSE_SECRET_KEY",
    "LANGFUSE_PUBLIC_KEY",
    "ELLO_RUN_TOKEN",
    "ELLO_API_TOKEN",
)

type TracingConfigProvider = TracingConfig | Callable[[], TracingConfig]
type ExportHealthProvider = TracingExportHealth | Callable[[], TracingExportHealth]
type ScoresClientProvider = LangfuseScoresClient | Callable[[], LangfuseScoresClient | None]
type RunTraceResolver = Callable[[str], str | None] | Callable[[str], Awaitable[str | None]]
type ScoreAuditSink = Callable[["RunScoreAuditEvent"], None] | Callable[["RunScoreAuditEvent"], Awaitable[None]]


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat().replace("+00:00", "Z")


def _extract_request_id(headers: Sequence[tuple[bytes, bytes]], scope: Scope) -> str | None:
    raw_state = scope.get("state")
    if isinstance(raw_state, Mapping):
        state_req_id = cast(Mapping[str, object], raw_state).get("request_id")
        if isinstance(state_req_id, str) and state_req_id:
            return state_req_id
    for key, value in headers:
        if key.lower() == b"x-request-id":
            decoded = value.decode("latin-1").strip()
            if decoded:
                return decoded
    return None


class TraceContextMiddleware:
    """ASGI 3.0 入站中间件：提取或生成 W3C Trace Context，绑定 tracing 与 Loguru 上下文，并回传 `x-trace-id`。"""

    def __init__(
        self,
        app: ASGIApp,
        *,
        create_if_missing: bool = True,
        expose_response_headers: bool = True,
    ) -> None:
        self._app = app
        self._create_if_missing = create_if_missing
        self._expose_response_headers = expose_response_headers

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        """为 HTTP/WebSocket 请求绑定 tracing 与 Loguru `contextvars`，并在响应头回传 `x-trace-id`。"""
        scope_type = scope.get("type")
        if scope_type not in ("http", "websocket"):
            await self._app(scope, receive, send)
            return

        raw_headers = scope.get("headers")
        header_pairs = cast(Sequence[tuple[bytes, bytes]], raw_headers) if isinstance(raw_headers, Sequence) else ()
        incoming = extract_trace_context(header_pairs)
        active = self._resolve_context(incoming)
        if active is None:
            await self._app(scope, receive, send)
            return

        state = scope.setdefault("state", {})
        if isinstance(state, dict):
            state["trace_id"] = active.trace_id
            state["span_id"] = active.span_id

        request_id = _extract_request_id(header_pairs, scope)
        send_fn = self._wrap_send(send, active) if (scope_type == "http" and self._expose_response_headers) else send

        with (
            trace_context_scope(active),
            log_context_scope(
                trace_id=active.trace_id,
                span_id=active.span_id,
                request_id=request_id,
            ),
        ):
            await self._app(scope, receive, send_fn)

    def _resolve_context(self, incoming: W3CTraceContext | None) -> W3CTraceContext | None:
        if incoming is not None:
            return incoming.child()
        if self._create_if_missing:
            return new_trace_context()
        return None

    def _wrap_send(self, send: Send, ctx: W3CTraceContext) -> Send:
        async def send_with_trace(message: Message) -> None:
            if message.get("type") == "http.response.start":
                raw = message.get("headers")
                headers: list[tuple[bytes, bytes]] = (
                    list(cast(Sequence[tuple[bytes, bytes]], raw)) if isinstance(raw, Sequence) else []
                )
                existing_keys = {key.lower() for key, _ in headers}
                if b"x-trace-id" not in existing_keys:
                    headers.append((b"x-trace-id", ctx.trace_id.encode("ascii")))
                if b"traceparent" not in existing_keys:
                    headers.append((b"traceparent", ctx.traceparent.encode("ascii")))
                if ctx.tracestate and b"tracestate" not in existing_keys:
                    headers.append((b"tracestate", ctx.tracestate.encode("ascii")))
                message = {**message, "headers": headers}
            await send(message)

        return send_with_trace


class ExportHealthView(BaseModel):
    """本进程 Trace 导出健康计数视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    exported_spans: int = Field(ge=0)
    failed_exports: int = Field(ge=0)
    dropped_spans: int = Field(ge=0)
    last_error: str | None = None
    last_export_at: str | None = None
    last_error_at: str | None = None


class ObservabilityStatusResponse(BaseModel):
    """`GET /v1/observability/status` 响应模型（脱敏后的 Langfuse 配置、深链模板与导出健康状态）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    exporter: Literal["none", "file", "langfuse"]
    content_policy: ContentPolicy
    langfuse_configured: bool
    langfuse_base_url: str | None = None
    trace_url_template: str | None = None
    export_health: ExportHealthView


class RunScoreRequest(BaseModel):
    """`POST /v1/runs/{run_id}/score` 严格请求体（禁止未声明字段）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(default="user_feedback", min_length=1, max_length=128)
    value: float | int | bool | str
    data_type: ScoreDataType | None = None
    trace_id: str | None = Field(default=None, min_length=1, max_length=128)
    observation_id: str | None = Field(default=None, min_length=1, max_length=128)
    comment: str | None = Field(default=None, max_length=4096)
    source: Literal["user", "verifier", "eval", "system"] = "user"
    metadata: dict[str, JsonValue] = Field(default_factory=dict)


class RunScoreAuditEvent(BaseModel):
    """本地记录的 Run 评分审计事件（所有文本与元数据均已脱敏）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    score_id: str
    run_id: str
    trace_id: str
    observation_id: str | None = None
    name: str
    value: float | int | bool | str
    data_type: ScoreDataType
    source: Literal["user", "verifier", "eval", "system"]
    comment: str | None = None
    metadata: dict[str, JsonValue] = Field(default_factory=dict)
    recorded_at: str


class RunScoreResponse(BaseModel):
    """`POST /v1/runs/{run_id}/score` 响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    score_id: str
    run_id: str
    trace_id: str
    name: str
    data_type: ScoreDataType
    recorded_locally: bool = True
    langfuse_forwarded: bool = False
    langfuse_error: str | None = None


class RunScoreAuditStore:
    """线程安全、有界容量的本地评分审计事件缓冲区。"""

    def __init__(self, *, max_entries: int = _DEFAULT_AUDIT_CAPACITY) -> None:
        if max_entries < 1:
            raise ValueError("max_entries must be >= 1")
        self._lock = threading.Lock()
        self._entries: deque[RunScoreAuditEvent] = deque(maxlen=max_entries)

    def append(self, event: RunScoreAuditEvent) -> None:
        """追加一条已脱敏的评分审计事件。"""
        with self._lock:
            self._entries.append(event)

    def list_recent(self, *, run_id: str | None = None) -> tuple[RunScoreAuditEvent, ...]:
        """返回最近记录的审计事件快照，可按 `run_id` 过滤。"""
        with self._lock:
            if run_id is None:
                return tuple(self._entries)
            return tuple(item for item in self._entries if item.run_id == run_id)

    def clear(self) -> None:
        """清空缓冲区（供测试隔离）。"""
        with self._lock:
            self._entries.clear()


def _resolve_tracing_config(request: Request, provider: TracingConfigProvider | None) -> TracingConfig:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "tracing_config", None)
    if isinstance(direct, TracingConfig):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    config = getattr(cp, "config", None)
    tracing_cfg = getattr(config, "tracing", None)
    if isinstance(tracing_cfg, TracingConfig):
        return tracing_cfg
    return TracingConfig()


def _resolve_export_health(request: Request, provider: ExportHealthProvider | None) -> TracingExportHealth:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "tracing_export_health", None)
    if isinstance(direct, TracingExportHealth):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_health = getattr(cp, "tracing_export_health", None)
    if isinstance(cp_health, TracingExportHealth):
        return cp_health
    return get_process_export_health()


def _resolve_run_trace_resolver(
    request: Request,
    explicit: RunTraceResolver | None,
) -> RunTraceResolver | None:
    if explicit is not None:
        return explicit
    direct = getattr(request.app.state, "run_trace_resolver", None)
    if callable(direct):
        return cast(RunTraceResolver, direct)
    cp = getattr(request.app.state, "control_plane", None)
    cp_resolver = getattr(cp, "resolve_run_trace_id", None)
    if callable(cp_resolver):
        return cast(RunTraceResolver, cp_resolver)
    return None


def _resolve_audit_store(
    request: Request,
    explicit: RunScoreAuditStore | None,
    fallback: RunScoreAuditStore,
) -> RunScoreAuditStore:
    if explicit is not None:
        return explicit
    direct = getattr(request.app.state, "score_audit_store", None)
    if isinstance(direct, RunScoreAuditStore):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_store = getattr(cp, "score_audit_store", None)
    if isinstance(cp_store, RunScoreAuditStore):
        return cp_store
    return fallback


def _build_api_redactor(
    config: TracingConfig,
    *,
    base_redactor: SecretRedactor | None,
    environ: Mapping[str, str],
) -> SecretRedactor:
    secrets: list[str] = []
    if base_redactor is not None and base_redactor.registry is not None:
        secrets.extend(base_redactor.registry.get_secrets())
    for env_key in _SENSITIVE_ENV_VARS:
        val = environ.get(env_key, "")
        if val:
            secrets.append(val)
    if config.langfuse is not None:
        secrets.append(config.langfuse.public_key)
        lf_secret = environ.get(config.langfuse.secret_key_env, "")
        if lf_secret:
            secrets.append(lf_secret)
    return SecretRedactor(InMemorySecretRegistry(secrets))


def _snapshot_to_view(snapshot: TracingExportHealthSnapshot, redactor: SecretRedactor) -> ExportHealthView:
    safe_error = redactor.redact_text(snapshot.last_error) if snapshot.last_error else None
    return ExportHealthView(
        exported_spans=snapshot.exported_spans,
        failed_exports=snapshot.failed_exports,
        dropped_spans=snapshot.dropped_spans,
        last_error=safe_error,
        last_export_at=snapshot.last_export_at,
        last_error_at=snapshot.last_error_at,
    )


async def _resolve_trace_id_for_run(
    run_id: str,
    explicit_trace_id: str | None,
    resolver: RunTraceResolver | None,
) -> str:
    if explicit_trace_id:
        return explicit_trace_id
    if resolver is not None:
        resolved = resolver(run_id)
        if isinstance(resolved, Awaitable):
            resolved = await resolved
        if isinstance(resolved, str) and resolved:
            return resolved
    if is_valid_trace_id(run_id):
        return run_id
    active = trace_identity()
    if active is not None:
        return active[0]
    return run_id


async def _forward_score_to_langfuse(
    request: Request,
    config: TracingConfig,
    submission: ScoreSubmission,
    *,
    scores_client_provider: ScoresClientProvider | None,
    redactor: SecretRedactor,
    environ: Mapping[str, str],
) -> ScoreResult | None:
    injected = scores_client_provider() if callable(scores_client_provider) else scores_client_provider
    if injected is not None:
        return await injected.submit_score(submission)

    app_client = getattr(request.app.state, "langfuse_scores_client", None)
    if isinstance(app_client, LangfuseScoresClient):
        return await app_client.submit_score(submission)

    if config.exporter != "langfuse" or config.langfuse is None:
        return None

    ephemeral = LangfuseScoresClient.from_settings(config.langfuse, environ=environ, redactor=redactor)
    if ephemeral is None:
        return None
    async with ephemeral as client:
        return await client.submit_score(submission)


async def _record_audit_event(
    audit_store: RunScoreAuditStore,
    audit_sink: ScoreAuditSink | None,
    event: RunScoreAuditEvent,
) -> None:
    audit_store.append(event)
    if audit_sink is not None:
        maybe_coro = audit_sink(event)
        if isinstance(maybe_coro, Awaitable):
            await maybe_coro
    logger.info(
        "Recorded local run score score_id={} run_id={} trace_id={} name={} source={}",
        event.score_id,
        event.run_id,
        event.trace_id,
        event.name,
        event.source,
    )


def create_observability_router(
    *,
    tracing_config: TracingConfigProvider | None = None,
    export_health: ExportHealthProvider | None = None,
    scores_client: ScoresClientProvider | None = None,
    audit_store: RunScoreAuditStore | None = None,
    audit_sink: ScoreAuditSink | None = None,
    run_trace_resolver: RunTraceResolver | None = None,
    redactor: SecretRedactor | None = None,
    environ: Mapping[str, str] | None = None,
    prefix: str = "",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可注入配置、健康状态、Scores 客户端与审计存储的可观测性 FastAPI 路由。"""
    local_audit = audit_store if audit_store is not None else RunScoreAuditStore()
    effective_deps = list(dependencies) if dependencies is not None else []
    api_router = APIRouter(
        prefix=prefix,
        tags=["observability"],
        dependencies=effective_deps,
    )

    @api_router.get("/observability/status", response_model=ObservabilityStatusResponse)
    async def get_observability_status(request: Request) -> ObservabilityStatusResponse:
        """返回当前 tracing 导出器、脱敏后的 Langfuse 地址、Trace 深链模板与本进程导出健康计数。"""
        env_map = environ if environ is not None else os.environ
        config = _resolve_tracing_config(request, tracing_config)
        health = _resolve_export_health(request, export_health)
        active_redactor = _build_api_redactor(config, base_redactor=redactor, environ=env_map)

        raw_base = str(config.langfuse.base_url) if config.langfuse is not None else None
        sanitized_base = sanitize_langfuse_base_url(raw_base)
        if sanitized_base is not None:
            sanitized_base = active_redactor.redact_text(sanitized_base)
        deep_link_template = langfuse_trace_url_template(sanitized_base)
        langfuse_configured = config.exporter == "langfuse" and config.langfuse is not None

        return ObservabilityStatusResponse(
            exporter=config.exporter,
            content_policy=config.content,
            langfuse_configured=langfuse_configured,
            langfuse_base_url=sanitized_base,
            trace_url_template=deep_link_template,
            export_health=_snapshot_to_view(health.snapshot(), active_redactor),
        )

    @api_router.post("/runs/{run_id}/score", response_model=RunScoreResponse)
    async def create_run_score(
        request: Request,
        run_id: Annotated[str, Path(min_length=1, max_length=128)],
        body: RunScoreRequest,
    ) -> RunScoreResponse:
        """记录本地 Run 评分审计事件，并在配置 Langfuse 时异步上报至 `POST /api/public/scores`。"""
        env_map = environ if environ is not None else os.environ
        config = _resolve_tracing_config(request, tracing_config)
        active_redactor = _build_api_redactor(config, base_redactor=redactor, environ=env_map)

        active_resolver = _resolve_run_trace_resolver(request, run_trace_resolver)
        trace_id = await _resolve_trace_id_for_run(run_id, body.trace_id, active_resolver)
        data_type = body.data_type if body.data_type is not None else infer_score_data_type(body.value)
        score_id = f"score_{uuid4().hex}"
        safe_name = active_redactor.redact_text(body.name)
        safe_comment = active_redactor.redact_text(body.comment) if body.comment is not None else None
        raw_meta: dict[str, JsonValue] = {**body.metadata, "run_id": run_id, "source": body.source}
        safe_meta = active_redactor.redact_value(raw_meta)
        safe_value: float | int | bool | str = (
            active_redactor.redact_text(body.value) if isinstance(body.value, str) else body.value
        )

        audit_event = RunScoreAuditEvent(
            score_id=score_id,
            run_id=run_id,
            trace_id=trace_id,
            observation_id=body.observation_id,
            name=safe_name,
            value=safe_value,
            data_type=data_type,
            source=body.source,
            comment=safe_comment,
            metadata=safe_meta,
            recorded_at=_utc_now_iso(),
        )
        active_audit = _resolve_audit_store(request, audit_store, local_audit)
        await _record_audit_event(active_audit, audit_sink, audit_event)

        submission = ScoreSubmission(
            trace_id=trace_id,
            name=safe_name,
            value=safe_value,
            data_type=data_type,
            observation_id=body.observation_id,
            comment=safe_comment,
            metadata=safe_meta,
            score_id=score_id,
        )
        forward_result = await _forward_score_to_langfuse(
            request,
            config,
            submission,
            scores_client_provider=scores_client,
            redactor=active_redactor,
            environ=env_map,
        )

        safe_forward_error = (
            active_redactor.redact_text(forward_result.error)
            if (forward_result is not None and forward_result.error)
            else None
        )
        return RunScoreResponse(
            score_id=forward_result.score_id if (forward_result and forward_result.score_id) else score_id,
            run_id=run_id,
            trace_id=trace_id,
            name=safe_name,
            data_type=data_type,
            recorded_locally=True,
            langfuse_forwarded=bool(forward_result and forward_result.delivered),
            langfuse_error=safe_forward_error,
        )

    return api_router


router = create_observability_router(dependencies=[Depends(require_auth)])

__all__ = [
    "ExportHealthProvider",
    "ExportHealthView",
    "ObservabilityStatusResponse",
    "RunScoreAuditEvent",
    "RunScoreAuditStore",
    "RunScoreRequest",
    "RunScoreResponse",
    "RunTraceResolver",
    "ScoreAuditSink",
    "ScoresClientProvider",
    "TraceContextMiddleware",
    "TracingConfigProvider",
    "create_observability_router",
    "router",
]
