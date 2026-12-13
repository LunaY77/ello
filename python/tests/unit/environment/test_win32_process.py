# pyright: strict
"""跨平台进程组原语、Windows Job Object 进程树回收、Shell 回退与 `.cmd`/`.ps1` 可执行文件解析测试。"""

from __future__ import annotations

import asyncio
import subprocess
import sys
from pathlib import Path

import pytest

from ello_agent.environment import (
    LocalEnvironment,
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    resolve_executable_path,
    shell_command_argv,
    terminate_process_tree,
)
from tests.support import wait_gone, wait_pid_file


def test_process_group_spawn_kwargs_matches_platform() -> None:
    kwargs = process_group_spawn_kwargs()
    if sys.platform == "win32":
        assert kwargs == {"creationflags": subprocess.CREATE_NEW_PROCESS_GROUP}
    else:
        assert kwargs == {"start_new_session": True}


def test_shell_command_argv_prefers_pwsh_then_powershell_then_cmd(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    if sys.platform != "win32":
        assert shell_command_argv("echo hi") == ("bash", "-c", "echo hi")
        return

    fake_bin = tmp_path / "bin"
    fake_bin.mkdir()
    pwsh_exe = fake_bin / "pwsh.exe"
    ps_exe = fake_bin / "powershell.exe"
    cmd_exe = fake_bin / "cmd.exe"

    # 1. 仅 cmd.exe 时回退 cmd.exe /c
    cmd_exe.write_bytes(b"")
    env_cmd = {"PATH": str(fake_bin), "PATHEXT": ".EXE", "COMSPEC": str(cmd_exe)}
    assert shell_command_argv("echo hi", env=env_cmd) == (str(cmd_exe), "/c", "echo hi")

    # 2. 有 powershell.exe 时优先 powershell.exe -NoProfile -Command
    ps_exe.write_bytes(b"")
    assert shell_command_argv("echo hi", env=env_cmd) == (str(ps_exe), "-NoProfile", "-Command", "echo hi")

    # 3. 有 pwsh.exe 时最优先 pwsh -NoProfile -Command
    pwsh_exe.write_bytes(b"")
    assert shell_command_argv("echo hi", env=env_cmd) == (str(pwsh_exe), "-NoProfile", "-Command", "echo hi")


@pytest.mark.skipif(sys.platform != "win32", reason="Windows PATHEXT/.cmd/.ps1 resolution test")
def test_resolve_executable_handles_cmd_default_pathext_and_filters_ps1(tmp_path: Path) -> None:
    bin_dir = tmp_path / "npm"
    bin_dir.mkdir()
    # 模拟 npm 全局安装同时落下无后缀 sh、.ps1 与 .cmd 三个文件
    (bin_dir / "fakecli").write_text("#!/bin/sh\necho sh\n", encoding="utf-8")
    (bin_dir / "fakecli.ps1").write_text("Write-Output 'ps1'\n", encoding="utf-8")
    cmd_shim = bin_dir / "fakecli.cmd"
    cmd_shim.write_text("@echo off\r\necho cmd\r\n", encoding="utf-8")

    # 即使 PATHEXT 缺失或把 .PS1 放最前，也要命中可直接执行的 .cmd 而跳过 .ps1
    resolved_default = resolve_executable_path("fakecli", env={"PATH": str(bin_dir), "PATHEXT": ""})
    assert resolved_default == str(cmd_shim)

    resolved_ps1_first = resolve_executable_path("fakecli", env={"PATH": str(bin_dir), "PATHEXT": ".PS1;.CMD"})
    assert resolved_ps1_first == str(cmd_shim)

    # 显式传入 .ps1 路径时，resolve_argv_executable 自动以 PowerShell -File 封装
    ps1_only = bin_dir / "only_ps.ps1"
    ps1_only.write_text("Write-Output 'wrapped'\n", encoding="utf-8")
    wrapped = resolve_argv_executable((str(ps1_only), "--flag"))
    assert "-File" in wrapped and str(ps1_only) in wrapped and wrapped[-1] == "--flag"


@pytest.mark.skipif(sys.platform != "win32", reason="Windows PATHEXT non-exec filter and dotted name test")
def test_resolve_executable_filters_js_vbs_and_supports_dotted_names(tmp_path: Path) -> None:
    """校验 PATHEXT 过滤 `.js`/`.vbs` 等不可直接 CreateProcess 的脚本，并支持带点命令名（如 `python3.12`/`my.cli`）。"""
    bin_dir = tmp_path / "tools"
    bin_dir.mkdir()
    # 1. 仅存在 .js / .vbs 时即使在 PATHEXT 靠前位置也不应命中，避免 WinError 193
    (bin_dir / "scriptonly.js").write_text("console.log('js')\n", encoding="utf-8")
    (bin_dir / "scriptonly.vbs").write_text("WScript.Echo 1\n", encoding="utf-8")
    env_dirty = {"PATH": str(bin_dir), "PATHEXT": ".JS;.VBS;.MSC;.CPL;.PS1;.CMD;.EXE"}
    assert resolve_executable_path("scriptonly", env=env_dirty) is None

    # 若同目录同时存在 .js/.vbs 与 .cmd，应跳过 .js/.vbs 命中 .cmd，且保留 PATHEXT 中 .CMD > .EXE 优先级
    (bin_dir / "mytool.js").write_text("console.log('js')\n", encoding="utf-8")
    (bin_dir / "mytool.vbs").write_text("WScript.Echo 1\n", encoding="utf-8")
    mytool_cmd = bin_dir / "mytool.cmd"
    mytool_exe = bin_dir / "mytool.exe"
    mytool_cmd.write_text("@echo off\r\necho cmd\r\n", encoding="utf-8")
    mytool_exe.write_bytes(b"")
    assert resolve_executable_path("mytool", env=env_dirty) == str(mytool_cmd)

    # 2. 带点号的可执行名（python3.12 -> python3.12.exe；my.cli -> my.cli.cmd）：裸名与绝对路径均应命中
    py_exe = bin_dir / "python3.12.exe"
    py_exe.write_bytes(b"")
    dotted_cmd = bin_dir / "my.cli.cmd"
    dotted_cmd.write_text("@echo off\r\necho dotted\r\n", encoding="utf-8")

    assert resolve_executable_path("python3.12", env=env_dirty) == str(py_exe)
    assert resolve_executable_path(str(bin_dir / "python3.12"), env=env_dirty) == str(py_exe)
    assert resolve_executable_path("my.cli", env=env_dirty) == str(dotted_cmd)
    assert resolve_executable_path(str(bin_dir / "my.cli"), env=env_dirty) == str(dotted_cmd)
    assert resolve_executable_path("my.cli.cmd", env=env_dirty) == str(dotted_cmd)
    assert resolve_executable_path(str(dotted_cmd), env=env_dirty) == str(dotted_cmd)


@pytest.mark.skipif(sys.platform != "win32", reason="Windows Job Object native test")
async def test_win_job_object_terminates_parent_and_grandchild_tree(tmp_path: Path) -> None:
    """实测 Windows WinJobObject 绑定父进程后，终止 Job Object 可原子级回收父进程与孙进程。"""
    grandchild_pid_file = tmp_path / "grandchild.pid"
    parent_script = (
        "import subprocess, sys, time\n"
        "from pathlib import Path\n"
        f"p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])\n"
        f"Path({str(grandchild_pid_file)!r}).write_text(str(p.pid), encoding='utf-8')\n"
        "time.sleep(60)\n"
    )
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-c",
        parent_script,
        stdin=asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
        **process_group_spawn_kwargs(),
    )
    job = attach_process_to_job(proc.pid)
    assert isinstance(job, WinJobObject) and job.handle is not None
    try:
        grandchild_pid = await wait_pid_file(grandchild_pid_file)
        await terminate_process_tree(proc.pid, job_handle=job, grace_sec=2.0)
        await asyncio.wait_for(proc.wait(), timeout=5.0)
        await wait_gone(proc.pid)
        await wait_gone(grandchild_pid)
    finally:
        job.close()
        assert job.is_closed


@pytest.mark.skipif(sys.platform != "win32", reason="Windows taskkill fallback native test")
async def test_terminate_process_tree_taskkill_fallback_kills_grandchild(tmp_path: Path) -> None:
    """不传 job_handle 时，Windows `terminate_process_tree` 通过 `taskkill /T /F` 兜底回收整棵进程树。"""
    grandchild_pid_file = tmp_path / "grandchild_fallback.pid"
    parent_script = (
        "import subprocess, sys, time\n"
        "from pathlib import Path\n"
        "p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'])\n"
        f"Path({str(grandchild_pid_file)!r}).write_text(str(p.pid), encoding='utf-8')\n"
        "time.sleep(60)\n"
    )
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-c",
        parent_script,
        stdin=asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
        **process_group_spawn_kwargs(),
    )
    try:
        grandchild_pid = await wait_pid_file(grandchild_pid_file)
        await terminate_process_tree(proc.pid, job_handle=None, grace_sec=2.0)
        await asyncio.wait_for(proc.wait(), timeout=5.0)
        await wait_gone(proc.pid)
        await wait_gone(grandchild_pid)
    finally:
        if proc.returncode is None:
            proc.kill()
            await proc.wait()


@pytest.mark.skipif(sys.platform != "win32", reason="Windows LocalEnvironment run/spawn native test")
async def test_windows_local_environment_run_timeout_and_spawn_kill(tmp_path: Path) -> None:
    env = LocalEnvironment(tmp_path)
    try:
        ok = await env.commands.run("Write-Output 'hello-win32'")
        assert ok.exit_code == 0 and ok.stdout.strip() == "hello-win32"

        # 验证超时回收孙进程
        pid_file = tmp_path / "timeout_child.pid"
        py = sys.executable.replace("'", "''")
        pf = str(pid_file).replace("'", "''")
        cmd = (
            f"$p = Start-Process -FilePath '{py}' "
            "-ArgumentList '-c','import time; time.sleep(60)' -PassThru -WindowStyle Hidden; "
            f"Set-Content -Path '{pf}' -Value $p.Id; Start-Sleep -Seconds 60"
        )
        with pytest.raises(TimeoutError):
            await env.commands.run(cmd, timeout=1.5)
        if pid_file.exists():
            await wait_gone(int(pid_file.read_text(encoding="utf-8").strip()))

        # 验证后台 spawn 读取与 kill
        bg = await env.commands.spawn("Write-Output 'bg-ready'; Start-Sleep -Seconds 60")
        out = await bg.read(0, timeout=5.0)
        assert "bg-ready" in out.text
        await bg.kill()
        assert (await bg.read()).exit_code is not None
    finally:
        await env.aclose()


def test_win_job_object_posix_raises_not_implemented() -> None:
    if sys.platform == "win32":
        with WinJobObject() as job:
            assert job.handle is not None
            assert job.assign_pid(0) is False
        assert job.is_closed
    else:
        with pytest.raises(NotImplementedError):
            WinJobObject()
