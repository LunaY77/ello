# pyright: strict
"""SubprocessHarness 基类、凭据清洗、进程组生命周期、显式状态机与静态架构红线测试。"""

from __future__ import annotations

import ast
import asyncio
import json
import os
import sys
from pathlib import Path
from typing import Any

import psutil
import pytest

from ello.services.harness import (
    BoundedStderrBuffer,
    CredentialFilter,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessId,
    HarnessRunRequest,
    RealtimeHubEventSink,
    RunInput,
    SubprocessHarness,
    SubprocessStreamState,
    assert_no_prompt_cli_args,
)
from ello.services.harness.subprocess_exec import (
    MAX_THINKING_CHARS,
    THINKING_TRUNCATED_MARKER,
)
from ello.services.realtime import RealtimeHub, SessionEventType
from ello_agent import AgentSpec

HARNESS_ROOT = Path(__file__).resolve().parents[4] / "packages/ello/src/ello/services/harness"


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


class _EchoHarness(SubprocessHarness):
    id: HarnessId = "claude"

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        return [executable, "--stream"]

    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        return (json.dumps({"prompt": prompt_text}) + "\n").encode("utf-8")

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        kind = frame.get("type")
        if kind == "tool_out":
            safe = self.redact_output("bash", str(frame.get("output", "")))
            return [
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=request.session_id,
                    harness=self.id,
                    run_id=request.run_id,
                    payload={"call_id": "c1", "outcome": "ok", "output": safe},
                )
            ]
        if kind == "delta":
            text = str(frame.get("text", ""))
            state.text_chunks.append(text)
            return [
                HarnessEvent(
                    event=SessionEventType.TEXT_DELTA,
                    session_id=request.session_id,
                    harness=self.id,
                    run_id=request.run_id,
                    payload={"delta": text},
                )
            ]
        if kind == "done":
            state.turn_completed = True
        return []


def _non_docstring_literals(tree: ast.AST) -> list[str]:
    doc_nodes: set[int] = set()
    for node in ast.walk(tree):
        if (
            isinstance(node, (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef))
            and node.body
            and isinstance(node.body[0], ast.Expr)
            and isinstance(node.body[0].value, ast.Constant)
            and isinstance(node.body[0].value.value, str)
        ):
            doc_nodes.add(id(node.body[0].value))
    return [
        node.value
        for node in ast.walk(tree)
        if isinstance(node, ast.Constant) and isinstance(node.value, str) and id(node) not in doc_nodes
    ]


_ALLOWED_HARNESS_SERVICE_IMPORTS = ("ello.services.realtime", "ello.services.harness")


def _is_forbidden_service_import(module_name: str) -> bool:
    if not module_name.startswith("ello.services"):
        return False
    return not any(
        module_name == allowed or module_name.startswith(f"{allowed}.") for allowed in _ALLOWED_HARNESS_SERVICE_IMPORTS
    )


def _assert_clean_ast(py_file: Path, tree: ast.AST) -> None:
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                assert not _is_forbidden_service_import(alias.name), f"Circular import in {py_file}: {alias.name}"
        elif isinstance(node, ast.ImportFrom) and node.level == 0 and node.module:
            assert not _is_forbidden_service_import(node.module), f"Circular import in {py_file}: {node.module}"
        elif isinstance(node, ast.Call):
            for kw in node.keywords:
                if kw.arg == "shell" and isinstance(kw.value, ast.Constant):
                    assert kw.value.value is not True, f"shell=True forbidden in {py_file.name}"


def test_static_architecture_and_compliance_redlines() -> None:
    """静态 AST 审计：确认零循环导入、零 shell=True、零 pkill、零 Keychain/代理/伪造。"""
    forbidden_code_literals = (
        "cloudcode-pa",
        "antigravity-oauth-token",
        "state.vscdb",
        "/usr/bin/security",
        "secret-tool",
        "pkill",
        "killall",
    )
    for py_file in sorted(HARNESS_ROOT.glob("*.py")):
        source = py_file.read_text(encoding="utf-8")
        assert "pyright: ignore" not in source, f"pyright: ignore forbidden in {py_file.name}"
        tree = ast.parse(source)
        _assert_clean_ast(py_file, tree)
        for literal in _non_docstring_literals(tree):
            for token in forbidden_code_literals:
                assert token not in literal, f"Forbidden literal {token!r} found in {py_file.name}"


def test_assert_no_prompt_cli_args_rejects_prompt_flags() -> None:
    assert_no_prompt_cli_args(["agy", "--print", "--input-format", "stream-json"])
    with pytest.raises(ValueError, match="stdin pipe"):
        assert_no_prompt_cli_args(["agy", "-p=secret prompt text"])
    with pytest.raises(ValueError, match="stdin pipe"):
        assert_no_prompt_cli_args(["claude", "--prompt=secret prompt text"])


def test_credential_filter_strips_host_secrets_and_aliases() -> None:
    sample_val = "sk-host-very-demo-val-99999"
    filt = CredentialFilter(denied_values=frozenset({"explicit-demo-xyz123"}))
    cleaned = filt.sanitize(
        {
            "PATH": "/usr/bin:/bin",
            "ELLO_API_TOKEN": sample_val,
            "OPENAI_API_KEY": "sk-openai-1234567890",
            "ALIAS_COPY": sample_val,
            "ANOTHER_ALIAS": "explicit-demo-xyz123",
            "SAFE_FLAG": "1",
        },
        explicit_overrides={"AGY_CLI_DISABLE_AUTO_UPDATE": "true"},
    )
    assert cleaned["PATH"] == "/usr/bin:/bin"
    assert cleaned["SAFE_FLAG"] == "1"
    assert cleaned["AGY_CLI_DISABLE_AUTO_UPDATE"] == "true"
    assert "ELLO_API_TOKEN" not in cleaned
    assert "OPENAI_API_KEY" not in cleaned
    assert "ALIAS_COPY" not in cleaned
    assert "ANOTHER_ALIAS" not in cleaned


def test_bounded_stderr_buffer_keeps_tail_only() -> None:
    buf = BoundedStderrBuffer(max_bytes=128)
    buf.append(b"A" * 200)
    buf.append(b"TAIL_MARKER")
    text = buf.text()
    assert len(text.encode("utf-8")) <= 128
    assert text.endswith("TAIL_MARKER")


def test_stream_state_append_thinking_bounds_memory_and_marks_truncation_once() -> None:
    """验证超长 thinking 严格按 `MAX_THINKING_CHARS` 截断、仅附加一次截断标记且后续分片不再驻留内存。"""
    state = SubprocessStreamState()
    assert state.has_thinking is False
    state.append_thinking("")
    assert state.has_thinking is False

    state.append_thinking("a" * 100_000, separator="\n\n")
    assert state.has_thinking is True
    assert not state.thinking_text().startswith("\n\n")

    state.append_thinking("b" * 100_000, separator="\n\n")
    state.append_thinking("c" * 100_000)
    chunks_after_truncation = len(state.thinking_chunks)

    for _ in range(10):
        state.append_thinking("d" * 50_000, separator="\n\n")

    assert len(state.thinking_chunks) == chunks_after_truncation
    assert state.has_thinking is True
    full = state.thinking_text()
    assert full.count(THINKING_TRUNCATED_MARKER) == 1
    assert full.endswith(THINKING_TRUNCATED_MARKER)
    prefix = full.removesuffix(THINKING_TRUNCATED_MARKER)
    assert len(prefix) == MAX_THINKING_CHARS
    assert prefix.startswith("a" * 100_000 + "\n\n" + "b" * 100_000)


async def test_subprocess_redacts_tool_output_and_raw_log(tmp_path: Path) -> None:
    script = _write_script(
        tmp_path / "fake_cli.py",
        """
import json, os, sys
raw = sys.stdin.readline()
msg = json.loads(raw)
assert "-p=" not in " ".join(sys.argv)
assert "ELLO_API_TOKEN" not in os.environ
out_text = "url=https://x.test?token=tok123456789&ok=1 Authorization: Bearer supersecret123456"
print(json.dumps({"type": "tool_out", "output": out_text}), flush=True)
print(json.dumps({"type": "delta", "text": "echo:" + msg["prompt"]}), flush=True)
print(json.dumps({"type": "done"}), flush=True)
""",
    )
    hub = RealtimeHub()
    sink = RealtimeHubEventSink(hub, max_retained=64)
    raw_log = tmp_path / "debug.raw.jsonl"
    harness = _EchoHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_sub_1",
        session_id="ses_sub_1",
        bot_id="bot_1",
        boundary=ExecutionBoundary(
            cwd=tmp_path,
            env={"PATH": os.environ.get("PATH", ""), "ELLO_API_TOKEN": "host-token-999999"},
        ),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="in1", content="hello via stdin"),),
        event_sink=sink,
        raw_log_path=raw_log,
    )
    handle = await harness.start(req)
    result = await handle.wait()
    assert result.status == "completed"
    assert result.output == "echo:hello via stdin"
    assert handle.state == "closing"

    tool_events = [ev for ev in sink.published if ev.event == SessionEventType.TOOL_FINISHED]
    assert len(tool_events) == 1
    out_str = str(tool_events[0].payload["output"])
    assert "tok123456789" not in out_str
    assert "supersecret123456" not in out_str
    assert "[REDACTED]" in out_str

    raw_text = raw_log.read_text(encoding="utf-8")
    assert "tok123456789" not in raw_text
    assert "supersecret123456" not in raw_text
    await hub.close()


async def test_subprocess_cancel_kills_process_group_and_pending_never_deadlocks(tmp_path: Path) -> None:
    grandchild_pid_file = tmp_path / "grandchild.pid"
    script = _write_script(
        tmp_path / "slow_cli.py",
        f"""
import json, subprocess, sys, time
_ = sys.stdin.readline()
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
with open({str(grandchild_pid_file)!r}, "w", encoding="utf-8") as fp:
    fp.write(str(child.pid))
print(json.dumps({{"type": "delta", "text": "started"}}), flush=True)
time.sleep(60)
""",
    )
    gate = HarnessConcurrencyGate("claude", max_concurrency=1, stagger_seconds=0.0)
    harness = _EchoHarness(binary=str(script), concurrency_gate=gate, stop_grace_seconds=0.5)

    started_evt = asyncio.Event()

    class _Sink:
        def emit(self, event: HarnessEvent) -> None:
            if event.event == SessionEventType.TEXT_DELTA:
                started_evt.set()

    req1 = HarnessRunRequest(
        run_id="run_pg_1",
        session_id="ses_pg_1",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="i1", content="sleep"),),
        event_sink=_Sink(),
    )
    req2 = HarnessRunRequest(
        run_id="run_pg_2",
        session_id="ses_pg_2",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="i2", content="queued"),),
    )

    h1 = await harness.start(req1)
    await asyncio.wait_for(started_evt.wait(), timeout=5.0)
    assert h1.state == "streaming"

    # h2 处于 pending（等待唯一并发槽），立即取消不得阻塞死锁！
    h2 = await harness.start(req2)
    await asyncio.sleep(0.05)
    assert h2.state == "pending"
    await asyncio.wait_for(h2.cancel(), timeout=2.0)
    res2 = await h2.wait()
    assert res2.status == "cancelled"
    assert h2.state == "closing"

    # 取消 h1：进程组及其子孙进程都应被彻底回收。
    grandchild_pid = int(grandchild_pid_file.read_text(encoding="utf-8").strip())
    await asyncio.wait_for(h1.cancel(), timeout=5.0)
    res1 = await h1.wait()
    assert res1.status == "cancelled"
    assert not psutil.pid_exists(grandchild_pid)


async def test_subprocess_timeout_terminates_cleanly(tmp_path: Path) -> None:
    script = _write_script(
        tmp_path / "timeout_cli.py",
        """
import json, sys, time
_ = sys.stdin.readline()
print(json.dumps({"type": "delta", "text": "working..."}), flush=True)
time.sleep(30)
""",
    )
    harness = _EchoHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
        stop_grace_seconds=0.3,
    )
    req = HarnessRunRequest(
        run_id="run_to_1",
        session_id="ses_to_1",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="i1", content="wait"),),
        timeout_seconds=0.35,
    )
    handle = await harness.start(req)
    result = await asyncio.wait_for(handle.wait(), timeout=5.0)
    assert result.status == "timeout"
    assert result.error_code == "RUN_TIMEOUT"
    assert handle.state == "closing"


async def test_harness_concurrency_gate_limits_concurrency_and_staggers_launches() -> None:
    gate = HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.06)
    peak_active = 0
    launch_times: list[float] = []

    async def _worker() -> None:
        nonlocal peak_active
        async with gate.acquire():
            launch_times.append(asyncio.get_running_loop().time())
            peak_active = max(peak_active, gate.active_count)
            await asyncio.sleep(0.12)

    await asyncio.gather(_worker(), _worker(), _worker())
    assert peak_active <= 2
    assert gate.active_count == 0
    assert len(launch_times) == 3
    assert launch_times[1] - launch_times[0] >= 0.045


async def test_realtime_hub_event_sink_defaults_to_zero_retention_and_caps_bounded() -> None:
    hub = RealtimeHub()
    default_sink = RealtimeHubEventSink(hub)
    bounded_sink = RealtimeHubEventSink(hub, max_retained=2)

    for idx in range(5):
        ev = HarnessEvent(
            event=SessionEventType.TEXT_DELTA,
            session_id="ses_mem",
            harness="native",
            run_id="run_mem",
            payload={"delta": f"chunk-{idx}"},
        )
        default_sink.emit(ev)
        bounded_sink.emit(ev)

    assert default_sink.published == ()
    assert len(bounded_sink.published) == 2
    assert [e.payload["delta"] for e in bounded_sink.published] == ["chunk-3", "chunk-4"]
    assert hub.session_bus.latest_seq("ses_mem") == 10
    await hub.close()


def test_credential_filter_blocks_master_token_even_in_overrides_and_allows_run_scoped() -> None:
    master_val = "ello_master_" + "api_val_999"
    openai_val = "sk-host-openai-" + "123456"
    stale_run_tok = "stale_inherited_" + "run_val_888"
    fresh_run_tok = "fresh_ephemeral_" + "run_val_256bit_abc"

    filt = CredentialFilter(denied_values=frozenset({master_val}))
    cleaned = filt.sanitize(
        {
            "PATH": "/usr/bin:/bin",
            "ELLO_API_TOKEN": master_val,
            "OPENAI_API_KEY": openai_val,
            "ELLO_RUN_TOKEN": stale_run_tok,
            "FEISHU_APP_SECRET": "feishu_val_" + "xyz",
            "STALE_COPY": stale_run_tok,
        },
        explicit_overrides={
            "ELLO_API_TOKEN": master_val,
            "ELLO_AUTH_TOKEN": "sneaky_override_" + "auth",
            "OPENAI_API_KEY": openai_val,
            "ELLO_BRIDGE_URL": "http://127.0.0.1:41901",
            "ELLO_RUN_TOKEN": fresh_run_tok,
            "ELLO_SESSION_ID": "ses_1",
            "ELLO_BOT_ID": "bot_1",
            "ELLO_RUN_ID": "run_1",
            "ELLO_DISPATCH_ID": "dsp_1",
        },
    )
    assert "ELLO_API_TOKEN" not in cleaned
    assert "ELLO_AUTH_TOKEN" not in cleaned
    assert "OPENAI_API_KEY" not in cleaned
    assert "FEISHU_APP_SECRET" not in cleaned
    assert "STALE_COPY" not in cleaned
    assert cleaned["ELLO_BRIDGE_URL"] == "http://127.0.0.1:41901"
    assert cleaned["ELLO_RUN_TOKEN"] == fresh_run_tok
    assert cleaned["ELLO_SESSION_ID"] == "ses_1"
    assert cleaned["ELLO_BOT_ID"] == "bot_1"
    assert cleaned["ELLO_RUN_ID"] == "run_1"
    assert cleaned["ELLO_DISPATCH_ID"] == "dsp_1"

    # 若误将宿主主 Token 值塞进 ELLO_RUN_TOKEN，必须被值重合防护拦截
    smuggled = filt.sanitize(
        {"PATH": "/usr/bin:/bin", "ELLO_API_TOKEN": master_val},
        explicit_overrides={"ELLO_RUN_TOKEN": master_val},
    )
    assert "ELLO_RUN_TOKEN" not in smuggled


async def test_subprocess_and_native_inject_run_scoped_env_and_redact_run_token(tmp_path: Path) -> None:
    from collections.abc import AsyncGenerator

    from ello.services.harness import CodexHarness, HarnessProcessError, JsonlSessionStoreV4, NativeHarness
    from ello_agent.errors import ElloError
    from ello_agent.messages import JsonObject
    from ello_agent.models import ResolvedModel, StaticResolver
    from ello_agent.models.base import StreamEvent

    fresh_tok = "ephemeral_run_tok_9876543210abcdef"
    script = _write_script(
        tmp_path / "env_check_cli.py",
        f"""
import json, os, sys
_ = sys.stdin.readline()
assert "ELLO_API_TOKEN" not in os.environ
assert os.environ["ELLO_BRIDGE_URL"] == "unix:///tmp/ello-test.sock"
assert os.environ["ELLO_RUN_TOKEN"] == {fresh_tok!r}
assert os.environ["ELLO_SESSION_ID"] == "ses_scope_1"
assert os.environ["ELLO_BOT_ID"] == "bot_scope_1"
assert os.environ["ELLO_RUN_ID"] == "run_scope_1"
assert os.environ["ELLO_DISPATCH_ID"] == "dsp_scope_1"
print(json.dumps({{"type": "tool_out", "output": "tool=" + os.environ["ELLO_RUN_TOKEN"]}}), flush=True)
print(json.dumps({{"type": "delta", "text": "leaked=" + os.environ["ELLO_RUN_TOKEN"]}}), flush=True)
print(json.dumps({{"type": "done"}}), flush=True)
""",
    )
    hub = RealtimeHub()
    sink = RealtimeHubEventSink(hub, max_retained=64)
    raw_log = tmp_path / "run_scope.raw.jsonl"
    harness = _EchoHarness(
        binary=str(script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_scope_1",
        session_id="ses_scope_1",
        bot_id="bot_scope_1",
        boundary=ExecutionBoundary(
            cwd=tmp_path,
            env={"PATH": os.environ.get("PATH", ""), "ELLO_API_TOKEN": "master-secret-must-strip"},
        ),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="in1", content="verify env"),),
        bridge_url="unix:///tmp/ello-test.sock",
        run_token=fresh_tok,
        dispatch_id="dsp_scope_1",
        event_sink=sink,
        raw_log_path=raw_log,
    )
    handle = await harness.start(req)
    res = await handle.wait()
    assert res.status == "completed"
    # 1. SubprocessRunHandle：output、全部事件与 raw_log 均严禁出现明文 run_token
    assert fresh_tok not in res.output
    assert "[REDACTED]" in res.output
    assert fresh_tok not in raw_log.read_text(encoding="utf-8")
    for ev in sink.published:
        assert fresh_tok not in json.dumps(ev.payload, ensure_ascii=False)

    # 2. SubprocessRunHandle 非零退出 stderr 包含 run_token：异常与 ERROR 事件均脱敏
    fail_script = _write_script(
        tmp_path / "fail_leak_cli.py",
        """
import os, sys
_ = sys.stdin.readline()
sys.stderr.write("fatal leak=" + os.environ["ELLO_RUN_TOKEN"] + "\\n")
sys.stderr.flush()
sys.exit(2)
""",
    )
    fail_sink = RealtimeHubEventSink(hub, max_retained=64)
    fail_harness = _EchoHarness(
        binary=str(fail_script),
        concurrency_gate=HarnessConcurrencyGate("claude", max_concurrency=2, stagger_seconds=0.0),
    )
    fail_req = HarnessRunRequest(
        run_id="run_scope_err",
        session_id="ses_scope_err",
        bot_id="bot_scope_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="in_err", content="fail"),),
        run_token=fresh_tok,
        event_sink=fail_sink,
    )
    with pytest.raises(HarnessProcessError) as exc_info:
        await (await fail_harness.start(fail_req)).wait()
    assert fresh_tok not in str(exc_info.value)
    assert fresh_tok not in json.dumps(exc_info.value.details, ensure_ascii=False)
    for ev in fail_sink.published:
        assert fresh_tok not in json.dumps(ev.payload, ensure_ascii=False)

    # 3. CodexDualTrackHandle (app-server 主轨)：output、事件与 turn/failed 均严禁泄漏 run_token
    codex_script = _write_script(
        tmp_path / "fake_codex_leak.py",
        """
import json, os, sys
tok = os.environ["ELLO_RUN_TOKEN"]
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    rpc_id = msg.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc": "2.0", "id": rpc_id, "result": {"ok": True}}), flush=True)
    elif method == "thread/start":
        print(json.dumps({"jsonrpc": "2.0", "id": rpc_id, "result": {"threadId": "th_1"}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"jsonrpc": "2.0", "id": rpc_id, "result": {"turnId": "tn_1"}}), flush=True)
        print(
            json.dumps(
                {
                    "jsonrpc": "2.0",
                    "method": "item/toolCall/completed",
                    "params": {"callId": "c1", "name": "bash", "output": "out=" + tok},
                }
            ),
            flush=True,
        )
        print(
            json.dumps(
                {
                    "jsonrpc": "2.0",
                    "method": "item/agentMessage/delta",
                    "params": {"delta": "reply=" + tok},
                }
            ),
            flush=True,
        )
        print(json.dumps({"jsonrpc": "2.0", "method": "turn/completed", "params": {}}), flush=True)
        break
""",
    )
    codex_sink = RealtimeHubEventSink(hub, max_retained=64)
    codex_harness = CodexHarness(
        binary=str(codex_script),
        concurrency_gate=HarnessConcurrencyGate("codex", max_concurrency=2, stagger_seconds=0.0),
    )
    codex_req = HarnessRunRequest(
        run_id="run_codex_leak",
        session_id="ses_codex_leak",
        bot_id="bot_scope_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker"),
        inputs=(RunInput(input_id="in_c", content="check"),),
        run_token=fresh_tok,
        event_sink=codex_sink,
    )
    codex_res = await (await codex_harness.start(codex_req)).wait()
    assert codex_res.status == "completed"
    assert fresh_tok not in codex_res.output
    assert "[REDACTED]" in codex_res.output
    for ev in codex_sink.published:
        assert fresh_tok not in json.dumps(ev.payload, ensure_ascii=False)

    # 4. NativeHarness：build_env 注入单 Run 环境变量并剥离主 Token，同时对 TEXT/THINKING/output/RunFailed 脱敏
    async def _leak_completion(**_kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
        yield {"type": "response.reasoning_summary_text.delta", "delta": f"think={fresh_tok}", "output_index": 0}
        yield {"type": "response.output_text.delta", "delta": f"ans={fresh_tok}", "output_index": 1}
        yield {
            "type": "response.completed",
            "response": {
                "id": "resp_leak",
                "model": "gpt-5.4",
                "output": [
                    {
                        "type": "message",
                        "role": "assistant",
                        "status": "completed",
                        "content": [{"type": "output_text", "text": f"ans={fresh_tok}"}],
                    }
                ],
                "usage": {"input_tokens": 10, "output_tokens": 5},
            },
        }

    native = NativeHarness(
        model_resolver=StaticResolver(
            ResolvedModel(params={"model": "gpt-5.4"}, context_window=128_000, completion=_leak_completion)
        ),
        session_store=JsonlSessionStoreV4(tmp_path / "native_sessions"),
    )
    native_env = native.build_env(req)
    assert "ELLO_API_TOKEN" not in native_env
    assert native_env["ELLO_BRIDGE_URL"] == "unix:///tmp/ello-test.sock"
    assert native_env["ELLO_RUN_TOKEN"] == fresh_tok
    assert native_env["ELLO_SESSION_ID"] == "ses_scope_1"
    assert native_env["ELLO_BOT_ID"] == "bot_scope_1"
    assert native_env["ELLO_RUN_ID"] == "run_scope_1"
    assert native_env["ELLO_DISPATCH_ID"] == "dsp_scope_1"

    native_sink = RealtimeHubEventSink(hub, max_retained=64)
    native_req = HarnessRunRequest(
        run_id="run_native_leak",
        session_id="ses_native_leak",
        bot_id="bot_scope_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker", model="gpt-5.4"),
        inputs=(RunInput(input_id="in_n", content="hi"),),
        run_token=fresh_tok,
        event_sink=native_sink,
    )
    native_res = await (await native.start(native_req)).wait()
    assert native_res.status == "completed"
    assert fresh_tok not in native_res.output
    assert "[REDACTED]" in native_res.output
    for ev in native_sink.published:
        assert fresh_tok not in json.dumps(ev.payload, ensure_ascii=False)
    await native.aclose()

    # NativeHarness RunFailed 错误路径脱敏
    async def _fail_completion(**_kwargs: Any) -> AsyncGenerator[StreamEvent | JsonObject]:
        raise ElloError(f"upstream failed with {fresh_tok}")
        yield {}

    native_fail = NativeHarness(
        model_resolver=StaticResolver(
            ResolvedModel(params={"model": "gpt-5.4"}, context_window=128_000, completion=_fail_completion)
        ),
        session_store=JsonlSessionStoreV4(tmp_path / "native_fail_sessions"),
    )
    native_fail_sink = RealtimeHubEventSink(hub, max_retained=64)
    native_fail_req = HarnessRunRequest(
        run_id="run_native_fail",
        session_id="ses_native_fail",
        bot_id="bot_scope_1",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="worker", model="gpt-5.4"),
        inputs=(RunInput(input_id="in_nf", content="hi"),),
        run_token=fresh_tok,
        event_sink=native_fail_sink,
    )
    native_fail_res = await (await native_fail.start(native_fail_req)).wait()
    assert native_fail_res.status == "failed"
    assert native_fail_res.error_message is not None
    assert fresh_tok not in native_fail_res.error_message
    for ev in native_fail_sink.published:
        assert fresh_tok not in json.dumps(ev.payload, ensure_ascii=False)
    await native_fail.aclose()
    await hub.close()
