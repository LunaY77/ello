# pyright: strict
"""Antigravity 官方 `agy acp` 协议握手、共享进程池、会话路由、审批硬锁与隔离探测离线测试。"""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path
from typing import Any

import pytest

from ello.services.harness import (
    AgyHarness,
    ApprovalDecision,
    ApprovalRequest,
    ExecutionBoundary,
    HarnessAuthRequiredError,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessRunRequest,
    RunInput,
)
from ello.services.harness.agy_acp_rpc import (
    AgyAcpHandshakeError,
    validate_initialize_result,
)
from ello.services.harness.agy_guard import fold_agy_model_families
from ello.services.realtime import SessionEventType
from ello_agent import AgentSpec


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


def _valid_init_result(*, version: str = "1.5.24") -> dict[str, Any]:
    return {
        "protocolVersion": 1,
        "agentInfo": {"name": "Antigravity ACP Server", "version": version},
        "agentCapabilities": {
            "loadSession": True,
            "sessionCapabilities": {"resume": {}, "list": {}, "close": {}},
            "_meta": {"antigravity": {"systemPrompt": {"append": True}}},
        },
    }


def test_validate_initialize_result_enforces_hard_requirements() -> None:
    info = validate_initialize_result(_valid_init_result(version="1.5.24"))
    assert info.server_version == "1.5.24"
    assert info.outdated_hint is None

    outdated = validate_initialize_result(_valid_init_result(version="1.5.10"))
    assert outdated.outdated_hint is not None and "1.5.15" in outdated.outdated_hint

    bad_proto = _valid_init_result()
    bad_proto["protocolVersion"] = 2
    with pytest.raises(AgyAcpHandshakeError, match="protocolVersion"):
        validate_initialize_result(bad_proto)

    bad_name = _valid_init_result()
    bad_name["agentInfo"] = {"name": "Other Server", "version": "1.5.24"}
    with pytest.raises(AgyAcpHandshakeError, match=r"agentInfo\.name"):
        validate_initialize_result(bad_name)

    bad_ver = _valid_init_result(version="1.5.4")
    with pytest.raises(AgyAcpHandshakeError, match="below minimum"):
        validate_initialize_result(bad_ver)

    missing_sp = _valid_init_result()
    missing_sp["agentCapabilities"]["_meta"] = {"antigravity": {"systemPrompt": {"append": False}}}
    with pytest.raises(AgyAcpHandshakeError, match=r"systemPrompt\.append"):
        validate_initialize_result(missing_sp)


def test_fold_agy_model_families_sorts_efforts_and_groups_variants() -> None:
    models = fold_agy_model_families(
        available_models=[
            {"modelId": "gemini-4-neon-xhigh", "name": "Gemini 4 Neon (XHigh)"},
            {"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
            {"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
            {"modelId": "custom-gw:medium", "name": "Custom GW (Medium)"},
            {"modelId": "custom-gw:high", "name": "Custom GW (High)"},
        ],
        config_options=[
            {
                "id": "model",
                "category": "model",
                "options": [{"value": "gemini-4-neon", "name": "Gemini 4 Neon"}],
            }
        ],
        cli_version="1.5.24",
    )
    by_id = {m.model_id: m for m in models}
    assert by_id["gemini-4-neon"].effort_levels == ("low", "high", "xhigh")
    assert by_id["gemini-4-neon"].display_name == "Gemini 4 Neon"
    assert by_id["custom-gw"].effort_levels == ("medium", "high")


_MOCK_ACP_SERVER = """
import json, os, sys, time

if "--version" in sys.argv:
    print("agy 1.5.24")
    sys.exit(0)

pid = os.getpid()
mode = os.environ.get("MOCK_ACP_MODE", "normal")
log_file = os.environ.get("MOCK_ACP_LOG", "")
sessions = {}

def record(item):
    if not log_file:
        return
    with open(log_file, "a", encoding="utf-8") as fp:
        fp.write(json.dumps(item) + "\\n")

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    req_id = msg.get("id")
    params = msg.get("params") or {}
    record({"pid": pid, "method": method, "params": params})

    if method == "initialize":
        send({
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {
                "protocolVersion": 1,
                "agentInfo": {"name": "Antigravity ACP Server", "version": "1.5.24"},
                "agentCapabilities": {
                    "loadSession": True,
                    "sessionCapabilities": {"resume": {}, "list": {}, "close": {}},
                    "_meta": {"antigravity": {"systemPrompt": {"append": True}}},
                },
            },
        })
    elif method == "session/list":
        if mode == "auth_required":
            send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32000, "message": "Authentication required"}})
        else:
            send({"jsonrpc": "2.0", "id": req_id, "result": {"sessions": []}})
    elif method == "session/new":
        sid = f"acp_ses_{len(sessions) + 1}"
        sessions[sid] = {"sys": params.get("_meta")}
        send({
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {
                "sessionId": sid,
                "models": {
                    "availableModels": [
                        {"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
                        {"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
                    ]
                },
                "configOptions": [
                    {
                        "id": "model",
                        "category": "model",
                        "currentValue": "gemini-4-neon",
                        "options": [{"value": "gemini-4-neon", "name": "Gemini 4 Neon"}],
                    },
                    {"id": "thought_level", "category": "thought_level", "currentValue": "medium"},
                    {"id": "mode", "category": "mode", "currentValue": "default"},
                ],
            },
        })
    elif method == "session/resume":
        sid = params.get("sessionId")
        if sid == "poisoned_ref":
            send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32603, "message": "Session not found"}})
        else:
            send({
                "jsonrpc": "2.0",
                "id": req_id,
                "result": {
                    "sessionId": sid,
                    "configOptions": [{"id": "mode", "category": "mode", "currentValue": "auto"}],
                },
            })
    elif method == "session/set_config_option":
        send({"jsonrpc": "2.0", "id": req_id, "result": {}})
    elif method == "session/close":
        send({"jsonrpc": "2.0", "id": req_id, "result": {}})
    elif method == "session/cancel":
        record({"pid": pid, "cancelled_session": params.get("sessionId")})
    elif method == "session/prompt":
        sid = params.get("sessionId")
        if mode == "auth_required":
            send({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32000, "message": "Authentication required"}})
            continue
        if mode == "permission_lock":
            send({
                "jsonrpc": "2.0",
                "id": 9001,
                "method": "session/request_permission",
                "params": {
                    "sessionId": sid,
                    "toolCall": {"toolCallId": "interaction_choice_1", "title": "Choose target"},
                    "options": [{"optionId": "opt_a", "name": "Option A", "kind": "allow_once"}],
                },
            })
            resp_line = sys.stdin.readline()
            record({"perm_resp_interaction": json.loads(resp_line)})
            send({
                "jsonrpc": "2.0",
                "id": 9002,
                "method": "session/request_permission",
                "params": {
                    "sessionId": sid,
                    "toolCall": {"toolCallId": "call_danger_1", "title": "rm -rf"},
                    "options": [{
                        "optionId": "opt_allow",
                        "name": "Allow",
                        "kind": "allow_once",
                        "_meta": {"agy.security.warning": True},
                    }],
                },
            })
            resp_line2 = sys.stdin.readline()
            record({"perm_resp_warning": json.loads(resp_line2)})
            send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
            continue

        def emit_upd(upd):
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": upd}})

        emit_upd({
            "sessionUpdate": "available_commands_update",
            "availableCommands": [{"name": "compact"}, {"name": "logout"}],
        })
        emit_upd({"sessionUpdate": "agent_thought_chunk", "content": {"type": "text", "text": "thinking..."}})
        emit_upd({
            "sessionUpdate": "tool_call",
            "toolCallId": "tc1",
            "title": "run_command",
            "status": "in_progress",
            "rawInput": {"CommandLine": "ls", "Cwd": "/tmp"},
        })
        emit_upd({
            "sessionUpdate": "tool_call_update",
            "toolCallId": "tc1",
            "title": "run_command",
            "status": "completed",
            "rawOutput": {"combinedOutput": "file.txt", "exitCode": 0},
        })
        emit_upd({"sessionUpdate": "usage_update", "used": 1200, "size": 1000000})
        emit_upd({"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": f"hello from {pid}"}})
        send({"jsonrpc": "2.0", "id": req_id, "result": {"stopReason": "end_turn"}})
"""


async def test_agy_acp_shared_pool_new_and_resume_reuse_same_process(tmp_path: Path) -> None:
    log_path = tmp_path / "acp_calls.jsonl"
    script = _write_script(tmp_path / "mock_agy.py", _MOCK_ACP_SERVER)
    harness = AgyHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
        shared_server_idle_seconds=0.2,
        register_global_quota=False,
    )
    events: list[HarnessEvent] = []

    class _Sink:
        def emit(self, event: HarnessEvent) -> None:
            events.append(event)

    try:
        base_env = {"PATH": os.environ.get("PATH", ""), "MOCK_ACP_LOG": str(log_path)}
        req1 = HarnessRunRequest(
            run_id="r1",
            session_id="s1",
            bot_id="b1",
            model="gemini-4-neon",
            effort="high",
            permission_mode="accept_edits",
            boundary=ExecutionBoundary(cwd=tmp_path, env=base_env),
            agent_spec=AgentSpec(name="dev", prompt="SOUL: You are backend-dev."),
            inputs=(RunInput("i1", "turn 1"),),
            event_sink=_Sink(),
        )
        res1 = await (await harness.start(req1)).wait()
        assert res1.transport_mode == "acp"
        assert res1.harness_ref == "acp_ses_1"
        assert "hello from" in res1.output
        assert res1.thinking == "thinking..."
        event_types = {e.event for e in events}
        assert SessionEventType.THINKING_DELTA in event_types
        assert SessionEventType.TEXT_DELTA in event_types
        assert SessionEventType.TOOL_STARTED in event_types
        assert SessionEventType.TOOL_FINISHED in event_types
        assert SessionEventType.CONTEXT_UPDATED in event_types

        # 第二轮使用 session/resume，必须复用同一常驻进程 PID
        req2 = HarnessRunRequest(
            run_id="r2",
            session_id="s1",
            bot_id="b1",
            harness_ref=res1.harness_ref,
            permission_mode="smart_auto",
            boundary=ExecutionBoundary(cwd=tmp_path, env=base_env),
            agent_spec=AgentSpec(name="dev", prompt="SOUL: You are backend-dev."),
            inputs=(RunInput("i2", "turn 2"),),
        )
        res2 = await (await harness.start(req2)).wait()
        assert res2.harness_ref == "acp_ses_1"
        assert res1.output == res2.output  # 相同 PID 说明命中了共享进程池！

        calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines()]
        pids = {c["pid"] for c in calls}
        assert len(pids) == 1
        methods = [c["method"] for c in calls]
        assert "session/new" in methods
        assert "session/resume" in methods
        assert methods.count("initialize") == 1
        new_call = next(c for c in calls if c["method"] == "session/new")
        assert new_call["params"]["_meta"]["antigravity"]["systemPrompt"]["append"] == "SOUL: You are backend-dev."

        # 等待 0.2s 空闲回收生效
        await asyncio.sleep(0.35)
        assert harness.acp_pool.active_server_count == 0
    finally:
        await harness.aclose()


async def test_agy_acp_permission_hard_lock_blocks_auto_approve_for_interaction_and_warning(tmp_path: Path) -> None:
    log_path = tmp_path / "perm_calls.jsonl"
    script = _write_script(tmp_path / "mock_agy_perm.py", _MOCK_ACP_SERVER)
    harness = AgyHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
        register_global_quota=False,
    )
    approvals_seen: list[ApprovalRequest] = []

    class _Bridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            approvals_seen.append(request)
            if request.kind == "choice":
                return ApprovalDecision(approved=True, choice_value="opt_a")
            return ApprovalDecision(approved=False, reason="security warning denied")

    try:
        req = HarnessRunRequest(
            run_id="r_perm",
            session_id="s_perm",
            bot_id="b1",
            permission_mode="full_access",
            boundary=ExecutionBoundary(
                cwd=tmp_path,
                allow_full_access=True,
                env={
                    "PATH": os.environ.get("PATH", ""),
                    "MOCK_ACP_MODE": "permission_lock",
                    "MOCK_ACP_LOG": str(log_path),
                },
            ),
            agent_spec=AgentSpec(name="dev"),
            inputs=(RunInput("i1", "run dangerous"),),
            approval_bridge=_Bridge(),
        )
        res = await (await harness.start(req)).wait()
        assert res.status == "completed"
        # 即使 full_access + allow_full_access=True，interaction_* 与 agy.security.warning 也必须走审批桥！
        assert len(approvals_seen) == 2
        assert approvals_seen[0].kind == "choice"
        assert approvals_seen[1].risk_meta["security_warning"] is True
    finally:
        await harness.aclose()


async def test_agy_acp_poisoned_session_auto_replaces_and_auth_required_32000(tmp_path: Path) -> None:
    script = _write_script(tmp_path / "mock_agy_err.py", _MOCK_ACP_SERVER)
    harness = AgyHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
        register_global_quota=False,
    )
    try:
        # 1. 中毒会话（Session not found）自动新建替代会话
        req_poison = HarnessRunRequest(
            run_id="r_poison",
            session_id="s_poison",
            bot_id="b1",
            harness_ref="poisoned_ref",
            boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
            agent_spec=AgentSpec(name="dev", prompt="fresh context"),
            inputs=(RunInput("i1", "recover"),),
        )
        res = await (await harness.start(req_poison)).wait()
        assert res.harness_ref == "acp_ses_1"

        # 2. JSON-RPC -32000 映射为 HarnessAuthRequiredError(code="HARNESS_AUTH_REQUIRED")
        await harness.acp_pool.evict_all()
        auth_events: list[HarnessEvent] = []

        class _AuthSink:
            def emit(self, event: HarnessEvent) -> None:
                auth_events.append(event)

        req_auth = HarnessRunRequest(
            run_id="r_auth",
            session_id="s_auth",
            bot_id="b1",
            boundary=ExecutionBoundary(
                cwd=tmp_path,
                env={"PATH": os.environ.get("PATH", ""), "MOCK_ACP_MODE": "auth_required"},
            ),
            agent_spec=AgentSpec(name="dev"),
            inputs=(RunInput("i1", "hi"),),
            event_sink=_AuthSink(),
        )
        with pytest.raises(HarnessAuthRequiredError) as exc_info:
            await (await harness.start(req_auth)).wait()
        assert exc_info.value.public_code == "HARNESS_AUTH_REQUIRED"
        assert any(
            e.event == SessionEventType.ERROR and e.payload.get("code") == "HARNESS_AUTH_REQUIRED" for e in auth_events
        )
    finally:
        await harness.aclose()


async def test_agy_isolated_probe_detects_real_auth_and_models(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    script = _write_script(tmp_path / "mock_agy_probe.py", _MOCK_ACP_SERVER)
    harness = AgyHarness(binary=str(script), register_global_quota=False)
    try:
        # 已登录态：authenticated=True, healthy=True, 动态水合模型家族
        probe_ok = await harness.probe()
        assert probe_ok.installed is True
        assert probe_ok.authenticated is True
        assert probe_ok.healthy is True
        assert any(m.model_id == "gemini-4-neon" and m.effort_levels == ("low", "high") for m in probe_ok.models)

        # 未登录态（-32000）：authenticated=False, healthy=False（消除假健康！）
        harness.invalidate_probe_cache()
        monkeypatch.setenv("MOCK_ACP_MODE", "auth_required")
        probe_unauth = await harness.probe()
        assert probe_unauth.installed is True
        assert probe_unauth.authenticated is False
        assert probe_unauth.healthy is False
    finally:
        await harness.aclose()
