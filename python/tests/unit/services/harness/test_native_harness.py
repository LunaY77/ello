# pyright: strict
"""NativeHarness 离线测试：纯 AgentSpec、DAG v4、ApprovalBridge、精确 7 行 Context 与 MODEL_UNAVAILABLE。"""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncGenerator, Sequence
from pathlib import Path
from typing import Any

import pytest
from pydantic import BaseModel, SecretStr

from ello.core.errors import ModelUnavailableError
from ello.core.settings import FileResolver
from ello.services.harness import (
    ApprovalDecision,
    ApprovalRequest,
    ExecutionBoundary,
    HarnessCompactRequest,
    HarnessForkRequest,
    HarnessRunRequest,
    JsonlSessionStoreV4,
    ModelCapabilitySchema,
    NativeHarness,
    RealtimeHubEventSink,
    RunInput,
)
from ello.services.realtime import RealtimeHub, SessionEventType
from ello_agent import AgentSpec, Tool, ToolContext
from ello_agent.errors import ModelConfigError
from ello_agent.messages import JsonObject
from ello_agent.models import (
    CatalogResolver,
    FileModelResolver,
    ModelClientPool,
    ModelProfile,
    ResolvedModel,
    StaticResolver,
)
from ello_agent.models.base import StreamEvent
from ello_agent.session import new_v4_session_id


def _queued_completion(turns: Sequence[Sequence[JsonObject]]) -> Any:
    queue = list(turns)

    async def _complete(**_kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
        current = queue.pop(0)
        for item in current:
            yield item

    return _complete


class _EchoArgs(BaseModel):
    value: str


class _EchoTool(Tool[_EchoArgs, str]):
    name = "echo_secret"
    description = "Return text containing a secret token for redaction test"
    args_type = _EchoArgs

    async def call(self, args: _EchoArgs, ctx: ToolContext) -> str:
        return f"done:{args.value} Authorization: Bearer my-secret-token-98765"


def _completed_text(text: str, *, input_tokens: int = 320, output_tokens: int = 40) -> list[dict[str, Any]]:
    return [
        {"type": "response.reasoning_summary_text.delta", "delta": "thinking...", "output_index": 0},
        {"type": "response.output_text.delta", "delta": text, "output_index": 1},
        {
            "type": "response.completed",
            "response": {
                "id": "resp_1",
                "model": "gpt-5.4",
                "output": [
                    {
                        "type": "message",
                        "role": "assistant",
                        "status": "completed",
                        "content": [{"type": "output_text", "text": text}],
                    }
                ],
                "usage": {
                    "input_tokens": input_tokens,
                    "output_tokens": output_tokens,
                    "input_tokens_details": {"cached_tokens": 50},
                    "output_tokens_details": {"reasoning_tokens": 12},
                },
            },
        },
    ]


def _tool_call_response(call_id: str, name: str, arguments_json: str) -> list[dict[str, Any]]:
    return [
        {
            "type": "response.completed",
            "response": {
                "id": "resp_tool",
                "model": "gpt-5.4",
                "output": [
                    {
                        "type": "function_call",
                        "call_id": call_id,
                        "name": name,
                        "arguments": arguments_json,
                    }
                ],
                "usage": {"input_tokens": 250, "output_tokens": 20},
            },
        }
    ]


async def test_native_harness_streaming_exact_context_approval_and_v4_fork(tmp_path: Path) -> None:
    scripted = _queued_completion(
        [
            _tool_call_response("call_1", "echo_secret", '{"value":"hi"}'),
            _completed_text("all done"),
            _completed_text("## Goal\nCompacted summary."),
        ]
    )
    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=200_000,
        completion=scripted,
    )
    store = JsonlSessionStoreV4(tmp_path / "sessions")
    pool = ModelClientPool()
    harness = NativeHarness(
        model_resolver=StaticResolver(resolved),
        session_store=store,
        client_pool=pool,
        extra_tools=(_EchoTool(),),
        models=(
            ModelCapabilitySchema(
                model_id="gpt-5.4",
                display_name="GPT-5.4",
                context_window=200_000,
                available=True,
                effort_levels=("low", "medium", "high"),
                fast=True,
            ),
        ),
    )

    approvals_seen: list[ApprovalRequest] = []

    class _AllowBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            approvals_seen.append(request)
            return ApprovalDecision(approved=True)

    hub = RealtimeHub()
    sink = RealtimeHubEventSink(hub, max_retained=64)
    sid = new_v4_session_id()
    req = HarnessRunRequest(
        run_id="run_nat_1",
        session_id=sid,
        bot_id="bot_dev",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev-bot", prompt="You are a concise engineering assistant.", model="gpt-5.4"),
        inputs=(RunInput(input_id="in1", content="Run echo_secret"),),
        event_sink=sink,
        approval_bridge=_AllowBridge(),
    )

    handle = await harness.start(req)
    result = await handle.wait()
    assert result.status == "completed"
    assert result.output == "all done"
    assert result.transport_mode == "in_process"
    assert result.usage.requests == 2
    assert result.usage.tool_calls == 1
    assert result.usage.reasoning_tokens == 12
    assert len(approvals_seen) == 1
    assert approvals_seen[0].tool_name == "echo_secret"

    # 验证 7 行精确 ContextBreakdown
    assert result.context is not None
    assert result.context.window == 200_000
    assert result.context.breakdown.precision == "exact"
    assert result.context.breakdown.system_prompt > 0
    assert result.context.breakdown.system_tools > 0
    assert result.context.breakdown.autocompact_buffer > 0
    assert result.context.breakdown.free_space > 0

    # 验证工具输出已脱敏并发布至 RealtimeHub 通道二
    tool_done_events = [e for e in sink.published if e.event == SessionEventType.TOOL_FINISHED]
    assert len(tool_done_events) == 1
    assert "my-secret-token-98765" not in str(tool_done_events[0].payload["output"])
    assert "[REDACTED]" in str(tool_done_events[0].payload["output"])

    # 验证 DAG v4 零拷贝 fork 与 compact
    forked_sid = new_v4_session_id()
    fork_res = await harness.fork(
        HarnessForkRequest(
            source_session_id=sid,
            new_session_id=forked_sid,
            boundary=ExecutionBoundary(cwd=tmp_path),
        )
    )
    assert fork_res.fork_mode == "native"
    assert fork_res.handoff_required is False
    compact_res = await harness.compact(HarnessCompactRequest(session_id=sid, boundary=ExecutionBoundary(cwd=tmp_path)))
    assert compact_res.compacted is True
    assert compact_res.tokens_before > 0

    await hub.close()
    await harness.aclose()


async def test_native_harness_approval_denial_blocks_tool_execution(tmp_path: Path) -> None:
    executed = False

    class _SensitiveTool(Tool[_EchoArgs, str]):
        name = "danger_tool"
        description = "Should not run when denied"
        args_type = _EchoArgs

        async def call(self, args: _EchoArgs, ctx: ToolContext) -> str:
            nonlocal executed
            executed = True
            return "executed"

    scripted = _queued_completion(
        [
            _tool_call_response("call_deny", "danger_tool", '{"value":"rm"}'),
            _completed_text("understood, aborted"),
        ]
    )
    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=128_000,
        completion=scripted,
    )
    harness = NativeHarness(
        model_resolver=StaticResolver(resolved),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
        extra_tools=(_SensitiveTool(),),
    )

    class _DenyBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            return ApprovalDecision(approved=False, reason="blocked by policy")

    req = HarnessRunRequest(
        run_id="run_deny_1",
        session_id=new_v4_session_id(),
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev-bot", model="gpt-5.4"),
        inputs=(RunInput(input_id="i1", content="run danger_tool"),),
        approval_bridge=_DenyBridge(),
    )
    result = await (await harness.start(req)).wait()
    assert result.status == "completed"
    assert executed is False
    await harness.aclose()


async def test_native_harness_model_unavailable_and_optional_fallback(tmp_path: Path) -> None:
    scripted = _queued_completion([_completed_text("fallback ok")])
    fallback_resolved = ResolvedModel(
        params={"model": "fallback-mini", "base_url": "https://example.invalid/v1"},
        context_window=128_000,
        completion=scripted,
    )

    class _CatalogResolver:
        async def resolve(self, ref: str) -> ResolvedModel:
            if ref == "fallback-mini":
                return fallback_resolved
            raise ModelConfigError(f"Unknown model {ref}")

        async def aclose(self) -> None:
            return None

    harness = NativeHarness(
        model_resolver=_CatalogResolver(),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
        models=(
            ModelCapabilitySchema(
                model_id="broken-pro", display_name="Broken Pro", context_window=200_000, available=False
            ),
            ModelCapabilitySchema(
                model_id="fallback-mini", display_name="Fallback Mini", context_window=128_000, available=True
            ),
        ),
    )

    # 默认不自动降级 -> 抛出结构化 MODEL_UNAVAILABLE 并携带 fallback_model 建议
    req_strict = HarnessRunRequest(
        run_id="run_mu_1",
        session_id=new_v4_session_id(),
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev-bot", model="broken-pro"),
        model="broken-pro",
        fallback_model="fallback-mini",
        auto_fallback=False,
        inputs=(RunInput(input_id="i1", content="hi"),),
    )
    with pytest.raises(ModelUnavailableError) as exc_info:
        await harness.start(req_strict)
    assert exc_info.value.code.value == "MODEL_UNAVAILABLE"
    assert exc_info.value.details["model"] == "broken-pro"
    assert exc_info.value.details["fallback_model"] == "fallback-mini"
    assert exc_info.value.details["in_place_handoff_allowed"] is True

    # 开启 auto_fallback=True -> 无缝切至 fallback_model 执行
    req_auto = HarnessRunRequest(
        run_id="run_mu_2",
        session_id=new_v4_session_id(),
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev-bot", model="broken-pro"),
        model="broken-pro",
        fallback_model="fallback-mini",
        auto_fallback=True,
        inputs=(RunInput(input_id="i2", content="hi"),),
    )
    result = await (await harness.start(req_auto)).wait()
    assert result.status == "completed"
    assert result.output == "fallback ok"
    await harness.aclose()


async def test_native_harness_cancel_during_streaming_has_no_deadlock(tmp_path: Path) -> None:
    started = asyncio.Event()

    async def _slow_completion(**_kwargs: Any):
        started.set()
        yield {"type": "response.output_text.delta", "delta": "part", "output_index": 0}
        await asyncio.sleep(30)

    resolved = ResolvedModel(
        params={"model": "gpt-5.4", "base_url": "https://example.invalid/v1"},
        context_window=128_000,
        completion=_slow_completion,
    )
    harness = NativeHarness(
        model_resolver=StaticResolver(resolved),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
    )
    req = HarnessRunRequest(
        run_id="run_cancel_1",
        session_id=new_v4_session_id(),
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev-bot", model="gpt-5.4"),
        inputs=(RunInput(input_id="i1", content="long task"),),
    )
    handle = await harness.start(req)
    await asyncio.wait_for(started.wait(), timeout=5.0)
    await asyncio.wait_for(handle.cancel(), timeout=2.0)
    result = await handle.wait()
    assert result.status == "cancelled"
    assert handle.state == "closing"
    await harness.aclose()


async def test_native_harness_probe_discovers_catalog_profiles_from_config(tmp_path: Path) -> None:
    """回归 P1-1：未显式传 `models` 时，`NativeHarness.probe()` 从 `CatalogResolver` 映射 `config.toml` 模型档案。"""
    resolver = CatalogResolver(
        profiles={
            "fast-mini": ModelProfile(
                api_model="openai/gpt-5-mini",
                base_url="https://api.example.invalid/v1",
                api_key=SecretStr("sk-secret-do-not-leak"),
                context_window=128_000,
                image_input=False,
            ),
            "main-pro": ModelProfile(
                api_model="zai/glm-5.4",
                base_url="https://api.example.invalid/v1",
                api_key=SecretStr("sk-secret-do-not-leak-2"),
                context_window=1_000_000,
                reasoning_effort="high",
                image_input=True,
            ),
            "extra": ModelProfile(
                api_model="extra",
                base_url="https://api.example.invalid/v1",
                api_key_env="EXTRA_API_KEY",
            ),
        },
        roles={"primary": "main-pro", "auxiliary": "fast-mini"},
    )
    harness = NativeHarness(
        model_resolver=resolver,
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
    )
    try:
        probe = await harness.probe()
        assert probe.installed is True
        assert probe.healthy is True
        ids = [m.model_id for m in probe.models]
        assert ids == ["main-pro", "fast-mini", "extra"]

        main = probe.models[0]
        assert main.display_name == "main-pro (zai/glm-5.4)"
        assert main.routing_group == "zai"
        assert main.context_window == 1_000_000
        assert main.effort_levels == ("low", "medium", "high")
        assert main.supports_vision is True
        assert main.available is True

        mini = probe.models[1]
        assert mini.fast is True
        assert mini.supports_vision is False
        assert mini.effort_levels == ()

        assert probe.models[2].display_name == "extra"
        assert probe.models[2].routing_group == "Native"
        assert "sk-secret-do-not-leak" not in probe.model_dump_json()
    finally:
        await harness.aclose()


async def test_native_harness_probe_discovers_models_from_models_json_and_handles_corrupt_file(
    tmp_path: Path,
) -> None:
    """回归 P1-1：`NativeHarness.probe()` 从 `models.json` 映射模型且不泄漏密钥。"""
    models_file = tmp_path / "models.json"
    models_file.write_text(
        json.dumps(
            {
                "default": "zai/glm-5.4",
                "base_url": "https://api.example.invalid/v1",
                "api_key": "sk-file-secret-canary-999",
                "models": [
                    {
                        "id": "gpt-5-mini",
                        "name": "GPT-5 Mini",
                        "context": 128000,
                        "output": 16384,
                        "images": False,
                        "efforts": ["low", "medium"],
                    },
                    {
                        "id": "zai/glm-5.4",
                        "name": "GLM 5.4",
                        "context": 1000000,
                        "output": 32768,
                        "images": True,
                        "efforts": ["low", "medium", "high"],
                    },
                ],
            }
        ),
        encoding="utf-8",
    )

    for resolver in (FileResolver(models_file, None), FileModelResolver(models_file)):
        harness = NativeHarness(
            model_resolver=resolver,
            session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
        )
        try:
            probe = await harness.probe()
            assert [m.model_id for m in probe.models] == ["zai/glm-5.4", "gpt-5-mini"]
            assert probe.models[0].display_name == "GLM 5.4"
            assert probe.models[0].context_window == 1_000_000
            assert probe.models[0].effort_levels == ("low", "medium", "high")
            assert probe.models[0].supports_vision is True
            assert probe.models[1].fast is True
            assert "sk-file-secret-canary-999" not in probe.model_dump_json()
        finally:
            await harness.aclose()

    # 损坏或缺失的 models.json 安全降级为空列表且不抛异常
    corrupt_file = tmp_path / "corrupt_models.json"
    corrupt_file.write_text("{broken json", encoding="utf-8")
    corrupt_harness = NativeHarness(
        model_resolver=FileResolver(corrupt_file, None),
        session_store=JsonlSessionStoreV4(tmp_path / "sessions"),
    )
    try:
        assert (await corrupt_harness.probe()).models == ()
    finally:
        await corrupt_harness.aclose()
