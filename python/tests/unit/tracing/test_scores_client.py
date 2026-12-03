# pyright: strict
"""轻量异步 `LangfuseScoresClient`（`POST /api/public/scores`）与安全降级单元测试。"""

from __future__ import annotations

import base64
import json

import httpx
import pytest

from ello.core.settings import LangfuseExporter
from ello.services.realtime.redaction import REDACTED, InMemorySecretRegistry, SecretRedactor
from ello.tracing import (
    SCORES_API_PATH,
    LangfuseScoresClient,
    ScoreSubmission,
    langfuse_trace_url_template,
    sanitize_langfuse_base_url,
)

PK = "pk-lf-scores-test-1122"
SK = "sk-lf-scores-secret-3344"
RUN_TOKEN = "ello-run-token-scores-5566"  # noqa: S105
OPENAI_KEY = "sk-proj-ScoreLeakGuardTestKey1234567890"


async def test_scores_client_submits_user_feedback_and_verifier_scores_with_basic_auth() -> None:
    """验证 Basic Auth、用户点赞/点踩与 Swarm verifier 评分载荷，以及零密钥泄漏。"""
    captured: list[tuple[str, str, dict[str, object]]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content.decode("utf-8"))
        captured.append((request.url.path, request.headers.get("authorization", ""), body))
        return httpx.Response(201, json={"id": "lf-score-001"})

    transport = httpx.MockTransport(handler)
    redactor = SecretRedactor(InMemorySecretRegistry([RUN_TOKEN]))

    async with LangfuseScoresClient(
        base_url="http://127.0.0.1:3000/",
        public_key=PK,
        secret_key=SK,
        transport=transport,
        redactor=redactor,
    ) as client:
        up_res = await client.submit_user_feedback(
            trace_id="1" * 32,
            rating="up",
            run_id="run-1",
            message_id="msg-1",
            comment=f"great answer! debug={SK} pk={PK} run_token={RUN_TOKEN} api={OPENAI_KEY}",
            metadata={"authorization": "Bearer eyJaaa.eyJbbb.ccc", "extra": RUN_TOKEN},
        )
        down_res = await client.submit_user_feedback(
            trace_id="1" * 32,
            rating="down",
            run_id="run-2",
        )
        verifier_verdict = await client.submit_verifier_score(
            trace_id="2" * 32,
            observation_id="obs-99",
            passed=True,
            verdict="approved",
            verifier_name="be-verifier",
            run_id="run-3",
            swarm_id="swarm-59",
            comment=f"all checks green (token={RUN_TOKEN})",
        )
        verifier_numeric = await client.submit_verifier_score(
            trace_id="2" * 32,
            observation_id="obs-100",
            passed=True,
            score=9.5,
            verdict="excellent",
            verifier_name="fe-verifier",
        )

    assert up_res.delivered is True and up_res.status_code == 201 and up_res.score_id == "lf-score-001"
    assert down_res.delivered is True
    assert verifier_verdict.delivered is True
    assert verifier_numeric.delivered is True
    assert len(captured) == 4

    expected_auth = "Basic " + base64.b64encode(f"{PK}:{SK}".encode()).decode()
    for path, auth, _ in captured:
        assert path == SCORES_API_PATH
        assert auth == expected_auth

    # 用户点赞载荷与脱敏验证
    up_body = captured[0][2]
    assert up_body["traceId"] == "1" * 32
    assert up_body["name"] == "user_feedback"
    assert up_body["dataType"] == "BOOLEAN"
    assert up_body["value"] == 1
    dumped_all = json.dumps([item[2] for item in captured])
    for secret in (SK, PK, RUN_TOKEN, OPENAI_KEY):
        assert secret not in dumped_all
    assert REDACTED in str(up_body["comment"])

    # 用户点踩载荷
    down_body = captured[1][2]
    assert down_body["dataType"] == "BOOLEAN"
    assert down_body["value"] == 0

    # verifier 验收结论（BOOLEAN）与数值评分（NUMERIC）
    verdict_body = captured[2][2]
    assert verdict_body["traceId"] == "2" * 32
    assert verdict_body["observationId"] == "obs-99"
    assert verdict_body["name"] == "verifier_verdict"
    assert verdict_body["dataType"] == "BOOLEAN"
    assert verdict_body["value"] == 1

    numeric_body = captured[3][2]
    assert numeric_body["observationId"] == "obs-100"
    assert numeric_body["name"] == "verifier_score"
    assert numeric_body["dataType"] == "NUMERIC"
    assert numeric_body["value"] == pytest.approx(9.5)


async def test_scores_client_degrades_safely_on_http_error_and_network_failure() -> None:
    """Langfuse 返回 500 或网络不可达时静默降级不抛异常，且错误文案零凭据泄漏。"""

    def error_handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(500, text=f"internal error exposing {SK} and {PK}")

    async with LangfuseScoresClient(
        base_url="http://127.0.0.1:3000",
        public_key=PK,
        secret_key=SK,
        transport=httpx.MockTransport(error_handler),
    ) as client:
        res_500 = await client.submit_score(ScoreSubmission(trace_id="3" * 32, name="eval", value=0.8))

    assert res_500.delivered is False
    assert res_500.status_code == 500
    assert res_500.error is not None
    assert SK not in res_500.error and PK not in res_500.error

    def connect_fail(request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError(f"connection refused for {SK}")

    async with LangfuseScoresClient(
        base_url="http://127.0.0.1:3000",
        public_key=PK,
        secret_key=SK,
        transport=httpx.MockTransport(connect_fail),
    ) as client:
        res_down = await client.submit_score(ScoreSubmission(trace_id="3" * 32, name="eval", value="pass"))

    assert res_down.delivered is False
    assert res_down.status_code is None
    assert res_down.error is not None
    assert SK not in res_down.error
    assert REDACTED in res_down.error

    # 关闭后再次提交安全返回失败而非抛异常
    res_closed = await client.submit_score(ScoreSubmission(trace_id="3" * 32, name="eval", value=1))
    assert res_closed.delivered is False
    await client.aclose()


def test_scores_client_from_settings_and_url_sanitization() -> None:
    """验证 `from_settings` 与 `sanitize_langfuse_base_url` / 深链模板剥离 userinfo 与查询串。"""
    settings = LangfuseExporter.model_validate(
        {
            "base_url": "http://127.0.0.1:3000",
            "public_key": PK,
            "secret_key_env": "LANGFUSE_SECRET_KEY",
        }
    )
    assert LangfuseScoresClient.from_settings(settings, environ={}) is None
    client = LangfuseScoresClient.from_settings(settings, environ={"LANGFUSE_SECRET_KEY": SK})
    assert client is not None
    assert client.base_url == "http://127.0.0.1:3000"

    assert sanitize_langfuse_base_url("http://user:supersecret@127.0.0.1:3000/sub/?token=abc#frag") == (
        "http://127.0.0.1:3000/sub"
    )
    assert langfuse_trace_url_template("http://user:supersecret@127.0.0.1:3000/?api_key=xyz") == (
        "http://127.0.0.1:3000/trace/{trace_id}"
    )
    assert sanitize_langfuse_base_url("") is None
    assert langfuse_trace_url_template(None) is None
