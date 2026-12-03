# pyright: strict
"""AgyHarness（v2 / `11` 硬红线零妥协）离线测试：stdin、禁自动更新、沙箱、诚实 clientInfo 与 403 TOS 熔断告警。"""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path

import psutil
import pytest

from ello.core.errors import TosViolationError
from ello.services.harness import (
    AGY_CLIENT_NAME,
    AGY_DISABLE_AUTO_UPDATE_ENV,
    AGY_TOS_APPEAL_URL,
    AgyCircuitBreaker,
    AgyHarness,
    AlertEvent,
    ExecutionBoundary,
    HarnessAuthRequiredError,
    HarnessConcurrencyGate,
    HarnessFullAccessForbiddenError,
    HarnessQuotaExceededError,
    HarnessRunRequest,
    RunInput,
    agy_permission_flags,
    assert_not_toolless_proxy_argv,
    build_agy_client_info,
    detect_tos_violation,
)
from ello_agent import AgentSpec


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


def test_agy_honest_client_info_and_toolless_proxy_redlines() -> None:
    info = build_agy_client_info()
    assert info["name"] == "ello"
    assert info["name"] == AGY_CLIENT_NAME

    for spoofed in ("zed", "Zed", "jetbrains", "android-studio", "xcode", "cursor"):
        with pytest.raises(ValueError, match="compliance redline"):
            build_agy_client_info(spoofed)

    assert_not_toolless_proxy_argv(["agy", "--print", "--mode", "accept-edits", "--sandbox"])
    for bad_argv in (
        ["agy", "--print", "--no-tools"],
        ["agy", "--print", "--disable-tools"],
        ["agy", "--print", "--tools", "none"],
        ["agy", "--print", "--tools=none"],
    ):
        with pytest.raises(ValueError, match=r"toolless proxy|disabling tools"):
            assert_not_toolless_proxy_argv(bad_argv)


def test_agy_permission_mapping_defaults_to_accept_edits_sandbox() -> None:
    assert agy_permission_flags("ask") == ["--mode", "plan", "--sandbox"]
    assert agy_permission_flags("accept_edits") == ["--mode", "accept-edits", "--sandbox"]
    assert agy_permission_flags("smart_auto") == ["--mode", "auto", "--sandbox"]
    assert agy_permission_flags("full_access") == ["--dangerously-skip-permissions"]


def test_detect_tos_violation_signatures() -> None:
    assert detect_tos_violation("403 PERMISSION_DENIED: TOS_VIOLATION") is True
    assert (
        detect_tos_violation("This service has been disabled in this account for violation of Terms of Service") is True
    )
    assert detect_tos_violation("Forbidden", status_code=403) is False
    assert detect_tos_violation("Antigravity access suspended", status_code=403) is True
    assert detect_tos_violation("regular network timeout") is False


async def test_agy_stdin_pipe_disable_auto_update_sandbox_and_isolated_api_key(tmp_path: Path) -> None:
    captured_path = tmp_path / "agy_captured.json"
    script = _write_script(
        tmp_path / "fake_agy.py",
        f"""
import json, os, sys
if "--version" in sys.argv:
    print("agy 1.5.20")
    sys.exit(0)

argv = sys.argv[1:]
line = sys.stdin.readline()
msg = json.loads(line)
with open({str(captured_path)!r}, "w", encoding="utf-8") as fp:
    json.dump({{
        "argv": argv,
        "stdin_msg": msg,
        "disable_auto_update": os.environ.get("AGY_CLI_DISABLE_AUTO_UPDATE"),
        "has_ello_token": "ELLO_API_TOKEN" in os.environ,
        "gemini_api_key": os.environ.get("GEMINI_API_KEY"),
    }}, fp)

print(json.dumps({{"event": "init", "conversation_id": "conv_agy_001"}}), flush=True)
print(
    json.dumps({{"event": "step_update", "step": {{"type": "thinking", "delta": "checking"}}}}),
    flush=True,
)
print(
    json.dumps({{"event": "step_update", "step": {{"type": "tool_call", "call_id": "c1", "name": "read_file"}}}}),
    flush=True,
)
print(
    json.dumps({{
        "event": "step_update",
        "step": {{"type": "tool_result", "call_id": "c1", "name": "read_file", "output": "ok"}},
        "usage": {{"input_tokens": 410, "output_tokens": 90}},
    }}),
    flush=True,
)
print(
    json.dumps({{
        "event": "step_update",
        "step": {{"type": "text", "delta": "agy-reply:" + msg["message"]["content"]}},
    }}),
    flush=True,
)
print(json.dumps({{"event": "result", "conversation_id": "conv_agy_001", "status": "ok"}}), flush=True)
""",
    )
    isolated_dir = tmp_path / "agy-api-bot1"
    harness = AgyHarness(
        binary=str(script),
        isolated_gemini_dir=isolated_dir,
        isolated_api_key="isolated-gemini-key-for-bot",
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    assert harness.client_info["name"] == "ello"

    req = HarnessRunRequest(
        run_id="run_agy_1",
        session_id="ses_agy_1",
        bot_id="bot_1",
        boundary=ExecutionBoundary(
            cwd=tmp_path,
            env={"PATH": os.environ.get("PATH", ""), "ELLO_API_TOKEN": "host-secret-must-strip"},
        ),
        agent_spec=AgentSpec(name="agy-dev"),
        inputs=(RunInput("i1", "fix bug safely"),),
    )
    result = await (await harness.start(req)).wait()
    assert result.status == "completed"
    assert result.output == "agy-reply:fix bug safely"
    assert result.harness_ref == "conv_agy_001"
    assert result.cli_resume_command == "agy --conversation conv_agy_001"
    assert result.usage.tool_calls == 1
    assert result.context is not None
    assert result.context.breakdown.precision == "estimated"

    captured = json.loads(captured_path.read_text(encoding="utf-8"))
    assert captured["disable_auto_update"] == "true"
    assert captured["has_ello_token"] is False
    assert captured["gemini_api_key"] == "isolated-gemini-key-for-bot"
    assert captured["stdin_msg"] == {"event": "user", "message": {"content": "fix bug safely"}}
    assert "--mode" in captured["argv"] and "accept-edits" in captured["argv"]
    assert "--sandbox" in captured["argv"]
    assert "--gemini-dir" in captured["argv"] and str(isolated_dir) in captured["argv"]
    assert all(not arg.startswith("-p=") for arg in captured["argv"])

    # 只读探针验证：不碰 Keychain，准确识别隔离 settings.json 为 api_key 模式
    probe = await harness.probe()
    assert probe.installed is True
    assert probe.healthy is True
    assert probe.cli_version == "1.5.20"
    assert probe.auth_mode == "api_key"
    assert probe.upgrade_available is False


async def test_agy_tos_violation_trips_circuit_breaker_halts_retries_and_emits_critical_alert(tmp_path: Path) -> None:
    spawn_count_file = tmp_path / "spawn_count.txt"
    script = _write_script(
        tmp_path / "fake_agy_tos.py",
        f"""
import json, sys
if "--version" in sys.argv:
    print("agy 1.5.20")
    sys.exit(0)
count = 0
try:
    with open({str(spawn_count_file)!r}, "r", encoding="utf-8") as fp:
        count = int(fp.read().strip() or "0")
except FileNotFoundError:
    pass
with open({str(spawn_count_file)!r}, "w", encoding="utf-8") as fp:
    fp.write(str(count + 1))

_ = sys.stdin.readline()
msg = (
    "403 PERMISSION_DENIED: TOS_VIOLATION - "
    "This service has been disabled in this account for violation of Terms of Service\\n"
)
sys.stderr.write(msg)
sys.stderr.flush()
sys.exit(1)
""",
    )

    alerts: list[AlertEvent] = []

    class _AlertCollector:
        async def emit_alert(self, alert: AlertEvent) -> None:
            alerts.append(alert)

    breaker = AgyCircuitBreaker()
    harness = AgyHarness(
        binary=str(script),
        circuit_breaker=breaker,
        alert_sink=_AlertCollector(),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )

    req = HarnessRunRequest(
        run_id="run_tos_1",
        session_id="ses_tos_1",
        bot_id="bot_agy",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="agy-dev"),
        inputs=(RunInput("i1", "trigger tos"),),
    )

    # 首次命中 403 TOS_VIOLATION：立即熔断 + 抛 TosViolationError + 推送 critical Inbox 告警
    handle = await harness.start(req)
    with pytest.raises(TosViolationError) as exc_info:
        await handle.wait()
    assert exc_info.value.code.value == "TOS_VIOLATION"
    assert exc_info.value.retryable is False
    assert breaker.is_open is True
    assert len(alerts) == 1
    assert alerts[0].kind == "tos_violation"
    assert alerts[0].priority == "critical"
    assert alerts[0].harness == "agy"
    assert alerts[0].appeal_url == AGY_TOS_APPEAL_URL
    assert spawn_count_file.read_text(encoding="utf-8").strip() == "1"

    # 后续重试必须被熔断器前置阻断，绝不再拉起任何子进程！
    with pytest.raises(TosViolationError):
        await harness.start(req)
    assert spawn_count_file.read_text(encoding="utf-8").strip() == "1"
    assert breaker.snapshot().blocked_attempts == 1

    # probe() 反映不健康与熔断开启态
    probe_open = await harness.probe()
    assert probe_open.healthy is False
    assert probe_open.circuit_breaker.state == "open"
    assert probe_open.circuit_breaker.appeal_url == AGY_TOS_APPEAL_URL

    # 显式手动复位后恢复健康
    breaker.reset()
    probe_closed = await harness.probe()
    assert probe_closed.healthy is True
    assert probe_closed.circuit_breaker.state == "closed"


async def test_agy_stdout_ndjson_tos_violation_also_trips_breaker_and_alerts(tmp_path: Path) -> None:
    script = _write_script(
        tmp_path / "fake_agy_ndjson_tos.py",
        """
import json, sys
_ = sys.stdin.readline()
frame = {
    "event": "error",
    "status": 403,
    "code": "TOS_VIOLATION",
    "message": "Antigravity access suspended due to violation of Terms of Service",
}
print(json.dumps(frame), flush=True)
""",
    )
    alerts: list[AlertEvent] = []

    class _AlertSink:
        async def emit_alert(self, alert: AlertEvent) -> None:
            alerts.append(alert)

    breaker = AgyCircuitBreaker()
    harness = AgyHarness(
        binary=str(script),
        circuit_breaker=breaker,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_ndjson_tos",
        session_id="ses_ndjson_tos",
        bot_id="bot_agy",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="agy-dev"),
        inputs=(RunInput("i1", "hi"),),
        alert_sink=_AlertSink(),
    )
    with pytest.raises(TosViolationError):
        await (await harness.start(req)).wait()
    assert breaker.is_open is True
    assert len(alerts) == 1
    assert alerts[0].priority == "critical"
    assert alerts[0].kind == "tos_violation"


async def test_agy_stdout_tos_violation_with_hanging_child_kills_proc_and_trips_breaker(tmp_path: Path) -> None:
    pid_file = tmp_path / "agy_hang.pid"
    script = _write_script(
        tmp_path / "fake_agy_tos_hang.py",
        f"""
import json, os, sys, time
with open({str(pid_file)!r}, "w", encoding="utf-8") as fp:
    fp.write(str(os.getpid()))
_ = sys.stdin.readline()
frame = {{
    "event": "error",
    "status": 403,
    "code": "TOS_VIOLATION",
    "message": "403 PERMISSION_DENIED: TOS_VIOLATION",
}}
print(json.dumps(frame), flush=True)
# 模拟长驻子进程报错后忽略 stdin EOF，不自行退出
time.sleep(60)
""",
    )
    alerts: list[AlertEvent] = []

    class _AlertSink:
        async def emit_alert(self, alert: AlertEvent) -> None:
            alerts.append(alert)

    breaker = AgyCircuitBreaker()
    harness = AgyHarness(
        binary=str(script),
        circuit_breaker=breaker,
        stop_grace_seconds=0.3,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    req = HarnessRunRequest(
        run_id="run_tos_hang",
        session_id="ses_tos_hang",
        bot_id="bot_agy",
        timeout_seconds=None,
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="agy-dev"),
        inputs=(RunInput("i1", "hi"),),
        alert_sink=_AlertSink(),
    )
    handle = await harness.start(req)
    with pytest.raises(TosViolationError):
        await asyncio.wait_for(handle.wait(), timeout=5.0)
    assert breaker.is_open is True
    assert len(alerts) == 1
    assert alerts[0].priority == "critical"
    child_pid = int(pid_file.read_text(encoding="utf-8").strip())
    assert not psutil.pid_exists(child_pid)


async def test_agy_classifies_auth_401_and_quota_429_and_old_version_upgrade_hint(tmp_path: Path) -> None:
    auth_script = _write_script(
        tmp_path / "fake_agy_401.py",
        """
import json, sys
if "--version" in sys.argv:
    print("agy 1.4.0")
    sys.exit(0)
_ = sys.stdin.readline()
err = {"event": "error", "status": 401, "code": "UNAUTHENTICATED", "message": "authentication required"}
print(json.dumps(err), flush=True)
""",
    )
    quota_script = _write_script(
        tmp_path / "fake_agy_429.py",
        """
import json, sys
_ = sys.stdin.readline()
err = {"event": "error", "status": 429, "code": "RESOURCE_EXHAUSTED", "message": "quota exceeded"}
print(json.dumps(err), flush=True)
""",
    )

    h_auth = AgyHarness(
        binary=str(auth_script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    probe_old = await h_auth.probe()
    assert probe_old.cli_version == "1.4.0"
    assert probe_old.upgrade_available is True
    assert probe_old.upgrade_hint is not None and "1.5.5" in probe_old.upgrade_hint

    req_base = HarnessRunRequest(
        run_id="r_err",
        session_id="s_err",
        bot_id="b1",
        fallback_model="gemini-3-flash",
        boundary=ExecutionBoundary(cwd=tmp_path, env={"PATH": os.environ.get("PATH", "")}),
        agent_spec=AgentSpec(name="agy"),
        inputs=(RunInput("i1", "hi"),),
    )
    with pytest.raises(HarnessAuthRequiredError):
        await (await h_auth.start(req_base)).wait()
    assert h_auth.circuit_breaker.is_open is False

    h_quota = AgyHarness(
        binary=str(quota_script),
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    with pytest.raises(HarnessQuotaExceededError) as q_exc:
        await (await h_quota.start(req_base)).wait()
    assert q_exc.value.details["fallback_model"] == "gemini-3-flash"
    assert h_quota.circuit_breaker.is_open is False

    # full_access 未放行时强阻断
    req_full = HarnessRunRequest(
        run_id="r_full",
        session_id="s_full",
        bot_id="b1",
        permission_mode="full_access",
        boundary=ExecutionBoundary(cwd=tmp_path, allow_full_access=False),
        agent_spec=AgentSpec(name="agy"),
        inputs=(RunInput("i1", "hi"),),
    )
    with pytest.raises(HarnessFullAccessForbiddenError):
        await h_auth.start(req_full)

    # 确认环境变量常量正确
    assert AGY_DISABLE_AUTO_UPDATE_ENV == "AGY_CLI_DISABLE_AUTO_UPDATE"
