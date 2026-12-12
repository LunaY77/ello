# pyright: strict
"""零 Token `--precheck` 短路测试：0 退出注入、非 0 零 Token 跳过、环境脱敏、8KB 截断与超时进程组清理。"""

from __future__ import annotations

import os
import shlex
import sys
from pathlib import Path

import psutil
import pytest

from ello.services.harness.subprocess_base import CredentialFilter
from ello.services.workflows import (
    DEFAULT_PRECHECK_MAX_OUTPUT_BYTES,
    PrecheckRunner,
    WorkflowValidationError,
    parse_precheck_pipeline,
    render_workflow_prompt,
)


def _py_cmd(code: str) -> str:
    return f"{shlex.quote(sys.executable)} -c {shlex.quote(code)}"


def test_parse_precheck_pipeline_rejects_shell_injection_operators() -> None:
    """禁用重定向与命令串联符，仅放行直接 argv 与纯 `|` 只读管道。"""
    stages = parse_precheck_pipeline('python3 -c "import sys; sys.exit(0)"')
    assert stages == (("python3", "-c", "import sys; sys.exit(0)"),)

    pipe_stages = parse_precheck_pipeline("echo hello | grep hello")
    assert pipe_stages == (("echo", "hello"), ("grep", "hello"))

    for bad in ("", "   ", "| echo hi", "echo hi |", "echo hi; rm -rf /", "echo hi && whoami", "echo hi > /tmp/out"):
        with pytest.raises(WorkflowValidationError):
            parse_precheck_pipeline(bad)


async def test_precheck_exit_zero_and_nonzero_with_pipe(tmp_path: Path) -> None:
    """`exit_code == 0` 标记通过并输出正文；非 0 退出标记跳过；支持纯 exec `|` 管道。"""
    runner = PrecheckRunner()

    ok = await runner.run(_py_cmd("print('open_prs=3')"), cwd=tmp_path, timeout_s=5)
    assert ok.passed is True
    assert ok.skipped is False
    assert ok.exit_code == 0
    assert ok.output == "open_prs=3"
    assert ok.duration_ms >= 0

    skipped = await runner.run(_py_cmd("import sys; print('no changes'); sys.exit(2)"), cwd=tmp_path, timeout_s=5)
    assert skipped.passed is False
    assert skipped.skipped is True
    assert skipped.exit_code == 2
    assert "no changes" in skipped.output

    # 多段 exec 管道（无 shell=True）
    stage1 = _py_cmd("print('alpha\\nbeta-alert\\ngamma')")
    stage2 = _py_cmd("import sys; lines = [l for l in sys.stdin if 'alert' in l]; print(''.join(lines).strip())")
    piped = await runner.run(f"{stage1} | {stage2}", cwd=tmp_path, timeout_s=5)
    assert piped.passed is True
    assert piped.output == "beta-alert"


async def test_precheck_sanitizes_env_and_redacts_secrets_and_truncates_8kb(tmp_path: Path) -> None:
    """验证 `CredentialFilter` 剥离宿主密钥、`SecretRedactor` 脱敏输出以及严格 8KB 截断。"""
    dummy_api_key = "sk-proj-" + "supersecretvalue1234567890"
    fake_env = {
        "PATH": os.environ.get("PATH", ""),
        "OPENAI_API_KEY": dummy_api_key,
        "GEMINI_API_KEY": "AIzaSy" + "DummySecretKeyValue123456789012345",
        "ELLO_API_TOKEN": "ello-host-" + "secret-token-xyz",
        "ALIAS_SECRET": dummy_api_key,
        "SAFE_MARKER": "visible-ok",
    }
    runner = PrecheckRunner(
        credential_filter=CredentialFilter(denied_values=frozenset({dummy_api_key})),
        base_env=fake_env,
    )

    check_env_code = (
        "import os; "
        "assert 'OPENAI_API_KEY' not in os.environ; "
        "assert 'GEMINI_API_KEY' not in os.environ; "
        "assert 'ELLO_API_TOKEN' not in os.environ; "
        "assert 'ALIAS_SECRET' not in os.environ; "
        "assert os.environ.get('ELLO_PRECHECK') == '1'; "
        "assert os.environ.get('GIT_TERMINAL_PROMPT') == '0'; "
        "assert os.environ.get('SAFE_MARKER') == 'visible-ok'; "
        f"print('leaked={dummy_api_key}')"
    )
    res = await runner.run(_py_cmd(check_env_code), cwd=tmp_path, timeout_s=5)
    assert res.passed is True
    assert dummy_api_key not in res.output
    assert "[REDACTED]" in res.output

    # 32KB 大输出必须截断至 <= 8KB
    big = await runner.run(_py_cmd("print('A' * 32768)"), cwd=tmp_path, timeout_s=5)
    assert big.passed is True
    assert big.truncated is True
    assert len(big.output.encode("utf-8")) <= DEFAULT_PRECHECK_MAX_OUTPUT_BYTES
    assert big.output.endswith("...[truncated]")


async def test_precheck_timeout_cleans_up_entire_process_group(tmp_path: Path) -> None:
    """超时后经 `stop_process_group` 清理整个子进程组（含派生孙进程），零僵尸与孤儿进程。"""
    pid_file = tmp_path / "grandchild.pid"
    spawn_code = (
        "import pathlib, subprocess, sys, time; "
        f"child = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)']); "
        f"pathlib.Path({str(pid_file)!r}).write_text(str(child.pid), encoding='utf-8'); "
        "time.sleep(60)"
    )
    runner = PrecheckRunner()
    res = await runner.run(_py_cmd(spawn_code), cwd=tmp_path, timeout_s=1)
    assert res.timed_out is True
    assert res.passed is False
    assert res.exit_code == -1
    assert res.error is not None and "timed out" in res.error

    if pid_file.exists():
        gc_pid = int(pid_file.read_text(encoding="utf-8").strip())
        assert not psutil.pid_exists(gc_pid), f"grandchild pid {gc_pid} leaked after precheck timeout"


def test_render_workflow_prompt_injects_precheck_and_event() -> None:
    """支持 `{{precheck_output}}` 模板占位符与默认 XML 上下文块注入。"""
    templated = render_workflow_prompt("Inspect PRs:\n{{precheck_output}}", precheck_output="PR #42")
    assert templated == "Inspect PRs:\nPR #42"

    appended = render_workflow_prompt(
        "Check CI failure",
        precheck_output="failed test_auth.py",
        event_name="pr.ci_failed",
        event_payload={"pr": 42, "branch": "dev"},
    )
    assert "<precheck_output>\nfailed test_auth.py\n</precheck_output>" in appended
    assert "SECURITY BOUNDARY" in appended
    assert 'name="pr.ci_failed">' in appended
    assert '"pr": 42' in appended
