# pyright: strict
"""CodexHarness（D2）双轨离线测试：`codex app-server` JSON-RPC 主轨（Steer + 审批）与 `exec --json` 自动降级。"""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path

import psutil
import pytest

from ello.services.harness import (
    ApprovalDecision,
    ApprovalRequest,
    CodexHarness,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessFullAccessForbiddenError,
    HarnessProcessError,
    HarnessRunRequest,
    RunInput,
    codex_permission_flags,
)
from ello.services.realtime import SessionEventType
from ello_agent import AgentSpec


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


def test_codex_four_level_permission_mapping() -> None:
    assert codex_permission_flags("ask") == ["-s", "read-only", "-c", 'approval_policy="on-request"']
    assert codex_permission_flags("accept_edits") == ["-s", "workspace-write", "-c", 'approval_policy="on-request"']
    assert codex_permission_flags("smart_auto") == ["--approve-for-me"]
    assert codex_permission_flags("full_access") == ["--dangerously-bypass-approvals-and-sandbox"]


async def test_codex_app_server_primary_steer_and_interactive_approval(tmp_path: Path) -> None:
    trace_file = tmp_path / "codex_rpc_trace.json"
    script = _write_script(
        tmp_path / "fake_codex.py",
        f"""
import json, sys
if "--version" in sys.argv:
    print("codex-cli 0.25.0")
    sys.exit(0)

assert sys.argv[1] == "app-server"
recorded = []

def recv():
    line = sys.stdin.readline()
    if not line:
        return None
    obj = json.loads(line)
    recorded.append(obj)
    return obj

def send(obj):
    print(json.dumps(obj), flush=True)

init_req = recv()
assert init_req["method"] == "initialize"
assert init_req["params"]["clientInfo"]["name"] == "ello"
send({{"jsonrpc": "2.0", "id": init_req["id"], "result": {{"serverInfo": {{"name": "codex-app-server"}}}}}})

_initialized = recv()
thread_req = recv()
assert thread_req["method"] == "thread/start"
send({{"jsonrpc": "2.0", "id": thread_req["id"], "result": {{"threadId": "thr_codex_777"}}}})

turn_req = recv()
assert turn_req["method"] == "turn/start"
send({{"jsonrpc": "2.0", "id": turn_req["id"], "result": {{"turnId": "turn_1"}}}})

# 触发交互式命令审批回调
send({{
    "jsonrpc": "2.0",
    "id": 99,
    "method": "item/commandExecution/requestApproval",
    "params": {{"tool": "shell", "arguments": {{"cmd": "git diff"}}}},
}})
approval_resp = recv()
assert approval_resp["id"] == 99
assert approval_resp["result"]["decision"] == "accept"

send({{"jsonrpc": "2.0", "method": "item/reasoning/delta", "params": {{"delta": "analyzing"}}}})
send({{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {{"delta": "part1 "}}}})

# 等待运行中 live steer
steer_req = recv()
assert steer_req["method"] == "turn/steer"
send({{"jsonrpc": "2.0", "id": steer_req["id"], "result": {{"ok": True}}}})
steer_input = steer_req["params"]["input"]
steer_text = steer_input[0]["text"] if isinstance(steer_input, list) else steer_input
send({{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {{"delta": steer_text}}}})
send({{
    "jsonrpc": "2.0",
    "method": "turn/completed",
    "params": {{"usage": {{"input_tokens": 300, "output_tokens": 80, "cached_input_tokens": 100}}}},
}})

with open({str(trace_file)!r}, "w", encoding="utf-8") as fp:
    json.dump({{"argv": sys.argv[1:], "messages": recorded}}, fp)
""",
    )

    harness = CodexHarness(
        binary=str(script),
        prefer_app_server=True,
        handshake_timeout_seconds=3.0,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
    )
    probe = await harness.probe()
    assert probe.installed is True
    assert probe.cli_version == "0.25.0"

    events: list[HarnessEvent] = []
    ready_to_steer = asyncio.Event()

    class _Sink:
        def emit(self, event: HarnessEvent) -> None:
            events.append(event)
            if event.event == SessionEventType.TEXT_DELTA and event.payload.get("delta") == "part1 ":
                ready_to_steer.set()

    approvals: list[ApprovalRequest] = []

    class _ApproveBridge:
        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            approvals.append(request)
            return ApprovalDecision(approved=True)

    req = HarnessRunRequest(
        run_id="run_cdx_1",
        session_id="ses_cdx_1",
        bot_id="bot_1",
        permission_mode="accept_edits",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "inspect repo"),),
        event_sink=_Sink(),
        approval_bridge=_ApproveBridge(),
    )

    handle = await harness.start(req)
    await asyncio.wait_for(ready_to_steer.wait(), timeout=5.0)
    assert await handle.steer(RunInput("i2", "part2-steered")) is True
    result = await asyncio.wait_for(handle.wait(), timeout=5.0)

    assert result.status == "completed"
    assert result.transport_mode == "app_server"
    assert result.output == "part1 part2-steered"
    assert result.harness_ref == "thr_codex_777"
    assert result.cli_resume_command == "codex resume thr_codex_777"
    assert result.context is not None
    assert result.context.breakdown.precision == "estimated"
    assert len(approvals) == 1
    assert approvals[0].tool_name == "shell"

    trace = json.loads(trace_file.read_text(encoding="utf-8"))
    assert trace["argv"] == ["app-server", "--stdio"]
    thread_msg = next(msg for msg in trace["messages"] if msg.get("method") == "thread/start")
    assert thread_msg["params"]["sandbox"] == "workspace-write"
    assert thread_msg["params"]["approvalPolicy"] == "on-request"
    assert thread_msg["params"]["cwd"] == str(tmp_path)


async def test_codex_automatic_fallback_to_exec_json_when_app_server_fails(tmp_path: Path) -> None:
    captured_exec = tmp_path / "exec_captured.json"
    script = _write_script(
        tmp_path / "fake_codex_fallback.py",
        f"""
import json, sys
if sys.argv[1] == "app-server":
    # 模拟 app-server 不受支持或握手失败
    err_obj = {{"jsonrpc": "2.0", "id": 1, "error": {{"code": -32601, "message": "app-server disabled"}}}}
    print(json.dumps(err_obj), flush=True)
    sys.exit(2)

assert sys.argv[1] == "exec"
assert "--json" in sys.argv
assert "-" == sys.argv[-1]
assert "--approve-for-me" in sys.argv
prompt = sys.stdin.read().strip()
print(json.dumps({{"type": "thread.started", "thread_id": "thr_fallback_99"}}), flush=True)
started_item = {{"type": "item.started", "item": {{"id": "t1", "type": "command_execution", "name": "bash"}}}}
print(json.dumps(started_item), flush=True)
done_item = {{
    "type": "item.completed",
    "item": {{"id": "t1", "type": "command_execution", "name": "bash", "output": "ok", "exit_code": 0}},
}}
print(json.dumps(done_item), flush=True)
print(json.dumps({{"type": "agent_message.delta", "delta": "fallback:" + prompt}}), flush=True)
print(json.dumps({{"type": "turn.completed", "usage": {{"input_tokens": 120, "output_tokens": 30}}}}), flush=True)
with open({str(captured_exec)!r}, "w", encoding="utf-8") as fp:
    json.dump({{"argv": sys.argv[1:], "prompt": prompt}}, fp)
""",
    )

    harness = CodexHarness(
        binary=str(script),
        prefer_app_server=True,
        handshake_timeout_seconds=2.0,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_cdx_fb",
        session_id="ses_cdx_fb",
        bot_id="bot_1",
        permission_mode="smart_auto",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "stdin-only prompt"),),
    )
    handle = await harness.start(req)
    result = await asyncio.wait_for(handle.wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.transport_mode == "exec_fallback"
    assert result.output == "fallback:stdin-only prompt"
    assert result.harness_ref == "thr_fallback_99"
    assert result.cli_resume_command == "codex resume thr_fallback_99"
    assert result.usage.tool_calls == 1

    captured = json.loads(captured_exec.read_text(encoding="utf-8"))
    assert captured["prompt"] == "stdin-only prompt"
    assert all(not arg.startswith("-p=") for arg in captured["argv"])


async def test_codex_full_access_gated_by_host_flag(tmp_path: Path) -> None:
    harness = CodexHarness(binary="codex")
    req = HarnessRunRequest(
        run_id="r_deny",
        session_id="s1",
        bot_id="b1",
        permission_mode="full_access",
        boundary=ExecutionBoundary(cwd=tmp_path, allow_full_access=False),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "hi"),),
    )
    with pytest.raises(HarnessFullAccessForbiddenError):
        await harness.start(req)


async def test_codex_app_server_mid_run_crash_and_premature_eof_raise_and_emit_error(tmp_path: Path) -> None:
    crash_script = _write_script(
        tmp_path / "fake_codex_crash.py",
        """
import json, sys
init_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "id": init_req["id"], "result": {}}), flush=True)
_ = sys.stdin.readline()
thr_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "id": thr_req["id"], "result": {"threadId": "thr_crash"}}), flush=True)
_turn = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {"delta": "partial"}}), flush=True)
sys.stderr.write("fatal: transport crashed with Authorization: Bearer secret-tok-123456\\n")
sys.stderr.flush()
sys.exit(1)
""",
    )
    premature_eof_script = _write_script(
        tmp_path / "fake_codex_eof.py",
        """
import json, sys
init_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "id": init_req["id"], "result": {}}), flush=True)
_ = sys.stdin.readline()
thr_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "id": thr_req["id"], "result": {"threadId": "thr_eof"}}), flush=True)
_turn = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": {"delta": "partial"}}), flush=True)
sys.exit(0)
""",
    )

    class _CollectorSink:
        def __init__(self) -> None:
            self.events: list[HarnessEvent] = []

        def emit(self, event: HarnessEvent) -> None:
            self.events.append(event)

    for label, script_path in (("crash", crash_script), ("eof", premature_eof_script)):
        sink = _CollectorSink()
        harness = CodexHarness(
            binary=str(script_path),
            prefer_app_server=True,
            concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
        )
        req = HarnessRunRequest(
            run_id=f"run_{label}",
            session_id=f"ses_{label}",
            bot_id="bot_1",
            boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
            agent_spec=AgentSpec(name="dev"),
            inputs=(RunInput("i1", "go"),),
            event_sink=sink,
        )
        with pytest.raises(HarnessProcessError):
            await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
        error_events = [ev for ev in sink.events if ev.event == SessionEventType.ERROR]
        assert len(error_events) == 1
        assert "secret-tok-123456" not in str(error_events[0].payload)


async def test_codex_app_server_handshake_correlates_id_past_unsolicited_notifications(tmp_path: Path) -> None:
    script = _write_script(
        tmp_path / "fake_codex_notif.py",
        """
import json, sys
init_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "method": "server/banner", "params": {"msg": "warming up"}}), flush=True)
print(json.dumps({"jsonrpc": "2.0", "id": init_req["id"], "result": {}}), flush=True)
_ = sys.stdin.readline()
thr_req = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "method": "status/notice", "params": {"ready": True}}), flush=True)
print(json.dumps({"jsonrpc": "2.0", "id": thr_req["id"], "result": {"threadId": "thr_correlated_42"}}), flush=True)
_turn = json.loads(sys.stdin.readline())
print(json.dumps({"jsonrpc": "2.0", "method": "turn/completed", "params": {"output": "correlated-ok"}}), flush=True)
""",
    )
    harness = CodexHarness(
        binary=str(script),
        prefer_app_server=True,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_corr",
        session_id="ses_corr",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "ping"),),
    )
    result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.harness_ref == "thr_correlated_42"
    assert result.output == "correlated-ok"


async def test_codex_exec_fallback_cancel_kills_fallback_subprocess(tmp_path: Path) -> None:
    pid_file = tmp_path / "fallback_child.pid"
    script = _write_script(
        tmp_path / "fake_codex_fb_cancel.py",
        f"""
import json, os, sys, time
if sys.argv[1] == "app-server":
    print(json.dumps({{"jsonrpc": "2.0", "id": 1, "error": {{"code": -32601, "message": "disabled"}}}}), flush=True)
    sys.exit(2)
with open({str(pid_file)!r}, "w", encoding="utf-8") as fp:
    fp.write(str(os.getpid()))
_ = sys.stdin.read()
print(json.dumps({{"type": "agent_message.delta", "delta": "running-fallback"}}), flush=True)
time.sleep(60)
""",
    )
    started = asyncio.Event()

    class _Sink:
        def emit(self, event: HarnessEvent) -> None:
            if event.event == SessionEventType.TEXT_DELTA:
                started.set()

    harness = CodexHarness(
        binary=str(script),
        prefer_app_server=True,
        stop_grace_seconds=0.3,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_fb_cancel",
        session_id="ses_fb_cancel",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "sleep"),),
        event_sink=_Sink(),
    )
    handle = await harness.start(req)
    await asyncio.wait_for(started.wait(), timeout=5.0)
    fallback_pid = int(pid_file.read_text(encoding="utf-8").strip())
    await asyncio.wait_for(handle.cancel(), timeout=5.0)
    result = await handle.wait()
    assert result.status == "cancelled"
    assert not psutil.pid_exists(fallback_pid)


async def test_codex_exec_fallback_accumulates_thinking_deltas(tmp_path: Path) -> None:
    """验证 `codex exec --json` 降级轨的 `reasoning.delta`/`thinking.delta` 均累积入 `result.thinking`。"""
    script = _write_script(
        tmp_path / "fake_codex_fb_thinking.py",
        """
import json, sys
if sys.argv[1] == "app-server":
    print(json.dumps({"jsonrpc": "2.0", "id": 1, "error": {"code": -32601, "message": "unsupported"}}), flush=True)
    sys.exit(2)
_ = sys.stdin.read()
print(json.dumps({"type": "reasoning.delta", "delta": "step 1; "}), flush=True)
print(json.dumps({"type": "thinking.delta", "delta": "step 2"}), flush=True)
print(json.dumps({"type": "agent_message.delta", "delta": "done"}), flush=True)
print(json.dumps({"type": "turn.completed"}), flush=True)
""",
    )
    events: list[HarnessEvent] = []

    class _Sink:
        def emit(self, event: HarnessEvent) -> None:
            events.append(event)

    harness = CodexHarness(
        binary=str(script),
        prefer_app_server=True,
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=3, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_fb_think",
        session_id="ses_fb_think",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="dev"),
        inputs=(RunInput("i1", "think"),),
        event_sink=_Sink(),
    )
    result = await asyncio.wait_for((await harness.start(req)).wait(), timeout=5.0)
    assert result.status == "completed"
    assert result.thinking == "step 1; step 2"
    assert result.output == "done"
    thinking_deltas = [ev.payload["delta"] for ev in events if ev.event == SessionEventType.THINKING_DELTA]
    assert thinking_deltas == ["step 1; ", "step 2"]
