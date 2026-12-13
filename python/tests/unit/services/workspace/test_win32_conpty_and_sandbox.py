# pyright: strict
"""Windows ConPTY 交互终端、Shell 自动探测链、盘符浏览根与大小写不敏感路径沙箱测试。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import sys
from pathlib import Path

import httpx
import psutil
import pytest
from fastapi import FastAPI
from pydantic import JsonValue, TypeAdapter

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.terminals import router as default_terminals_router
from ello.core.database import Database
from ello.core.errors import HardBlockedL3Error
from ello.services.realtime import InMemorySecretRegistry, WebSocketManager
from ello.services.workspace._paths import default_browse_roots, is_within_roots
from ello.services.workspace.gitignore import is_within_root
from ello.services.workspace.ports import PortScanConfig, PortScanner
from ello.services.workspace.pty import (
    ALLOWED_SIGNAL_NAMES,
    CredentialFilter,
    PtyConfig,
    PtyExitedError,
    PtyInvalidSignalError,
    PtyManager,
    PtySubscription,
    build_shell_command_args,
    normalize_signal_name,
    resolve_shell_sync,
)
from ello.services.workspace.pty.env_filter import build_shell_argv, validate_cwd_sync
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from tests.runtime_helpers import mount_test_runtime
from tests.unit.services.workspace.test_pty_and_ports_api import (
    _AsgiWebSocketClient,  # pyright: ignore[reportPrivateUsage]
    _recv_bytes_until,  # pyright: ignore[reportPrivateUsage]
    _recv_until_replay_done,  # pyright: ignore[reportPrivateUsage]
)

_WIN32_ONLY = pytest.mark.skipif(sys.platform != "win32", reason="Windows ConPTY live integration test")
_JSON_DICT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])


async def _collect_until(
    sub: PtySubscription,
    needle: bytes,
    *,
    timeout: float = 12.0,
) -> bytes:
    buf = bytearray(sub.replay_bytes)
    if needle in buf:
        return bytes(buf)
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        remaining = deadline - asyncio.get_running_loop().time()
        if remaining <= 0:
            raise AssertionError(f"Timed out waiting for {needle!r}; tail={bytes(buf[-500:])!r}")
        item = await asyncio.wait_for(sub.queue.get(), timeout=remaining)
        if item.kind == "output":
            buf.extend(item.data)
            if needle in buf:
                return bytes(buf)
        else:
            raise AssertionError(f"PTY exited (code={item.exit_code}) before {needle!r}; got={bytes(buf[-500:])!r}")


def test_signal_models_safe_import_and_normalize_across_platforms() -> None:
    expected = {"SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT", "SIGTSTP", "SIGCONT", "SIGKILL", "SIGWINCH"}
    assert expected == ALLOWED_SIGNAL_NAMES
    for name in expected:
        norm_name, _sig = normalize_signal_name(name.lower())
        assert norm_name == name
    with pytest.raises(PtyInvalidSignalError):
        normalize_signal_name("SIGNOPE")


def test_build_shell_argv_never_adds_login_flag_for_windows_shells() -> None:
    assert build_shell_argv(r"C:\Program Files\PowerShell\7\pwsh.exe", None, login_shell=True) == [
        r"C:\Program Files\PowerShell\7\pwsh.exe"
    ]
    assert build_shell_argv(r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe", None, login_shell=True) == [
        r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe"
    ]
    assert build_shell_argv(r"C:\Windows\System32\cmd.exe", None, login_shell=True) == [r"C:\Windows\System32\cmd.exe"]
    if sys.platform != "win32":
        assert build_shell_argv("/bin/bash", None, login_shell=True) == ["/bin/bash", "-l"]
        assert build_shell_argv("/bin/bash", None, login_shell=False) == ["/bin/bash"]


def test_build_shell_command_args_adapts_powershell_cmd_and_posix() -> None:
    ps_args = build_shell_command_args(r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe", "echo hi")
    assert ps_args[:3] == ["-NoLogo", "-NoProfile", "-EncodedCommand"]
    assert len(ps_args) == 4

    cmd_args = build_shell_command_args(r"C:\Windows\System32\cmd.exe", "echo hi")
    assert cmd_args == ["/d", "/c", "echo hi"]

    sh_args = build_shell_command_args("/bin/sh", "echo hi")
    assert sh_args == ["-c", "echo hi"]


def test_win32_shell_detection_order_pwsh_powershell_comspec_cmd(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """校验 Windows 下 `pwsh.exe -> powershell.exe -> COMSPEC -> cmd.exe` 自动探测顺序。"""
    from ello.services.workspace.pty import env_filter

    def _always_file(path: str | bytes | os.PathLike[str]) -> bool:
        return bool(path)

    def _identity_realpath(path: str | bytes | os.PathLike[str]) -> str:
        return os.fspath(path) if isinstance(path, (str, os.PathLike)) else path.decode()

    monkeypatch.setattr(env_filter.sys, "platform", "win32")
    monkeypatch.setenv("COMSPEC", r"C:\Windows\System32\cmd.exe")
    monkeypatch.setattr(env_filter.os.path, "isfile", _always_file)
    monkeypatch.setattr(env_filter.os.path, "realpath", _identity_realpath)

    # 1. pwsh.exe 存在时优先命中 pwsh.exe
    all_shells = {
        "pwsh.exe": r"C:\Program Files\PowerShell\7\pwsh.exe",
        "powershell.exe": r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe",
        "cmd.exe": r"C:\Windows\System32\cmd.exe",
    }

    def _which_all(name: str) -> str | None:
        return all_shells.get(name)

    monkeypatch.setattr(env_filter.shutil, "which", _which_all)
    assert resolve_shell_sync(None, None) == r"C:\Program Files\PowerShell\7\pwsh.exe"

    # 2. 无 pwsh.exe 时自动降级命中 powershell.exe
    ps_and_cmd = {
        "powershell.exe": r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe",
        "cmd.exe": r"C:\Windows\System32\cmd.exe",
    }

    def _which_ps(name: str) -> str | None:
        return ps_and_cmd.get(name)

    monkeypatch.setattr(env_filter.shutil, "which", _which_ps)
    assert resolve_shell_sync(None, None) == r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe"

    # 3. 均不存在时降级命中 COMSPEC (cmd.exe)
    def _which_none(_name: str) -> str | None:
        return None

    monkeypatch.setattr(env_filter.shutil, "which", _which_none)
    assert resolve_shell_sync(None, None) == r"C:\Windows\System32\cmd.exe"


def test_normcase_path_containment_handles_windows_drive_letter_casing(tmp_path: Path) -> None:
    root = tmp_path / "WorkSpace"
    nested = root / "SubDir"
    outside = tmp_path / "OutsideDir"
    nested.mkdir(parents=True)
    outside.mkdir(parents=True)

    root_real = os.path.realpath(root)
    nested_real = os.path.realpath(nested)
    outside_real = os.path.realpath(outside)

    if sys.platform == "win32":
        # 将盘符转为相反大小写验证 normcase 后仍判定位于根目录内
        swapped_nested = nested_real[0].swapcase() + nested_real[1:]
        swapped_root = root_real[0].swapcase() + root_real[1:]
        assert is_within_roots(swapped_nested, (root_real,))
        assert is_within_root(swapped_root, nested_real)
        resolved = validate_cwd_sync(swapped_root, swapped_nested)
        assert os.path.normcase(str(resolved)) == os.path.normcase(nested_real)
    else:
        assert is_within_roots(nested_real, (root_real,))
        assert is_within_root(root_real, nested_real)
        assert validate_cwd_sync(root_real, nested_real) == Path(nested_real)

    assert not is_within_roots(outside_real, (root_real,))
    assert not is_within_root(root_real, outside_real)
    with pytest.raises(HardBlockedL3Error):
        validate_cwd_sync(root_real, outside_real)


@_WIN32_ONLY
def test_win32_default_browse_roots_enumerates_logical_drives() -> None:
    roots = default_browse_roots()
    assert roots
    norm_roots = {os.path.normcase(r) for r in roots}
    home_real = os.path.normcase(os.path.realpath(os.path.expanduser("~")))
    assert home_real in norm_roots
    # 至少包含系统盘根（如 c:\）
    system_drive = os.path.normcase(os.path.realpath(os.environ.get("SYSTEMDRIVE", "C:") + "\\"))
    assert system_drive in norm_roots


@_WIN32_ONLY
async def test_win32_conpty_powershell_interactive_echo_resize_sigint_and_cleanup(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Windows 实机验证 ConPTY 启动自动探测 Shell -> 命令回显 -> setwinsize -> SIGINT(\\x03) -> 零残留清场。"""
    worktree = tmp_path / "win_wt"
    subdir = worktree / "alpha"
    subdir.mkdir(parents=True)

    secret_val = "ello_win_secret_" + "xyz987"
    monkeypatch.setenv("ELLO_API_TOKEN", secret_val)
    monkeypatch.setenv("SAFE_WIN_MARKER", "win-env-kept")
    cred_filter = CredentialFilter(secret_registry=InMemorySecretRegistry([secret_val]))

    shell_pid = -1
    async with PtyManager(config=PtyConfig(), credential_filter=cred_filter) as manager:
        snap = await manager.create_terminal("wt_win_ps", worktree_path=worktree, cols=90, rows=26)
        shell_pid = snap.pid
        assert snap.shell.lower().endswith(("pwsh.exe", "powershell.exe", "cmd.exe"))

        session = manager.get_session(snap.id)
        sub = session.subscribe()
        try:
            # 1. cd 切换目录与输出回显（使用字符串拼接避免命中 ConPTY 输入回显）
            await session.write("Set-Location alpha; Write-Output ('DIR_' + 'OK:' + (Get-Location).Path)\r\n")
            out_dir = await _collect_until(sub, b"DIR_OK:")
            assert b"alpha" in out_dir.lower()

            # 2. CredentialFilter 剥离敏感环境变量、保留普通用户变量
            await session.write(
                "Write-Output ('ENV_' + 'CHK:' + $env:ELLO_API_TOKEN + '|' + $env:SAFE_WIN_MARKER + ':END')\r\n"
            )
            out_env = await _collect_until(sub, b"ENV_CHK:|win-env-kept:END")
            assert secret_val.encode("utf-8") not in out_env

            # 3. 实时 setwinsize 生效验证
            await session.resize(cols=114, rows=35)
            await session.write(
                '$sz = $Host.UI.RawUI.WindowSize; Write-Output ("WIN_SZ_" + $sz.Width + "x" + $sz.Height)\r\n'
            )
            await _collect_until(sub, b"WIN_SZ_114x35")

            # 4. 启动前台睡眠 Python 子进程 -> 探测活跃前台进程 -> SIGINT(\x03) 中断且 Shell 继续存活
            sleep_script = "import time; print('CHILD_' + 'WAIT_READY', flush=True); time.sleep(30)"
            await session.write(f'& "{sys.executable}" -c "{sleep_script}"\r\n')
            await _collect_until(sub, b"CHILD_WAIT_READY")

            deadline = asyncio.get_running_loop().time() + 5.0
            while True:
                meta_busy = await session.inspect_process_metadata()
                if meta_busy.has_active_foreground_process:
                    assert meta_busy.active_process_count >= 1
                    assert meta_busy.foreground_process is not None
                    break
                assert asyncio.get_running_loop().time() < deadline
                await asyncio.sleep(0.05)

            delivered = await session.send_signal("SIGINT")
            assert delivered == "SIGINT"

            deadline = asyncio.get_running_loop().time() + 5.0
            while True:
                meta_idle = await session.inspect_process_metadata()
                if not meta_idle.has_active_foreground_process:
                    break
                assert asyncio.get_running_loop().time() < deadline
                await asyncio.sleep(0.05)

            await session.write("Write-Output ('AFTER_' + 'SIGINT_ALIVE')\r\n")
            await _collect_until(sub, b"AFTER_SIGINT_ALIVE")
        finally:
            sub.close()

        # 5. 客户端断线重连后保留 128KB 环形缓冲回放
        assert session.attached_client_count == 0
        sub_reconnect = session.subscribe()
        try:
            assert b"AFTER_SIGINT_ALIVE" in sub_reconnect.replay_bytes
        finally:
            sub_reconnect.close()

        # 6. 关闭终端无残留进程且拒绝后续写/resize
        deleted = await manager.delete_terminal(snap.id)
        assert deleted.status == "exited"
        assert not psutil.pid_exists(shell_pid)
        with pytest.raises(PtyExitedError):
            await session.write("echo nope\r\n")
        with pytest.raises(PtyExitedError):
            await session.resize(80, 24)


@_WIN32_ONLY
async def test_win32_conpty_cmd_exe_echo_and_clean_exit(tmp_path: Path) -> None:
    """验证显式指定 `cmd.exe` 时 ConPTY 读写回显与 `exit /b 7` 退出码回传。"""
    worktree = tmp_path / "win_cmd"
    worktree.mkdir()
    async with PtyManager(config=PtyConfig(default_shell="cmd.exe")) as manager:
        snap = await manager.create_terminal("wt_cmd", worktree_path=worktree)
        session = manager.get_session(snap.id)
        sub = session.subscribe()
        try:
            await session.write("echo CMD_HELLO^_WORLD\r\n")
            await _collect_until(sub, b"CMD_HELLO_WORLD")
            await session.write("exit /b 7\r\n")
            code = await asyncio.wait_for(session.wait_exited(), timeout=8.0)
            assert code == 7
            assert session.status == "exited"
        finally:
            sub.close()
        assert not psutil.pid_exists(snap.pid)


@_WIN32_ONLY
async def test_win32_conpty_ws_streaming_and_psutil_port_discovery(tmp_path: Path) -> None:
    """Windows 端到端验证：REST + WebSocket ConPTY 双向流 + 无 lsof 自动降级 psutil 发现监听 TCP 端口。"""
    db = Database(tmp_path / "ello_home")
    await db.init()
    proj_repo = ProjectRepository(db)
    wt_repo = WorktreeRepository(db)
    repo_dir = tmp_path / "win_ws_repo"
    repo_dir.mkdir()
    repo_real = await asyncio.to_thread(os.path.realpath, repo_dir)
    proj = await proj_repo.create(name="win-demo", root_path=repo_real)
    wt = await wt_repo.create(project_id=proj.id, path=repo_real, branch="main", is_primary=True)

    ws_manager = WebSocketManager(default_token="win_ws_" + "tok")
    pty_manager = PtyManager(worktree_repo=wt_repo, config=PtyConfig())
    port_scanner = PortScanner(
        pid_providers=[pty_manager],
        worktree_repo=wt_repo,
        config=PortScanConfig(cache_ttl_sec=0.0),
    )

    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(
        app,
        token="win_ws_" + "tok",
        pty_manager=pty_manager,
        port_scanner=port_scanner,
        ws_manager=ws_manager,
        ws_enable_heartbeat=False,
    )
    app.include_router(default_terminals_router, prefix="/v1")
    ws_headers = {"Authorization": "Bearer win_ws_" + "tok"}

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            resp = await client.post(f"/v1/worktrees/{wt.id}/terminals", json={"cols": 96, "rows": 28})
            assert resp.status_code == 201
            tid = resp.json()["id"]

            ws = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=ws_headers)
            assert (await ws.connect())["type"] == "websocket.accept"
            _, done_frame = await _recv_until_replay_done(ws)
            assert done_frame["status"] == "running"

            await ws.send_json({"type": "resize", "cols": 108, "rows": 32})
            await ws.send_text("Write-Output ('WS_WIN_' + 'OK')\r\n")
            await _recv_bytes_until(ws, b"WS_WIN_OK", timeout=10.0)

            # 在 ConPTY 子进程内绑定真实 TCP 监听端口，校验 PortScanner 自动降级 psutil 精准发现
            port_file = repo_dir / "win_port.txt"
            srv_code = (
                "import os, socket, time; "
                "s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); "
                "s.bind(('127.0.0.1', 0)); s.listen(1); "
                f"open(r'{port_file}', 'w').write(f'{{os.getpid()}}:{{s.getsockname()[1]}}'); "
                "time.sleep(30)"
            )
            await ws.send_text(f'& "{sys.executable}" -c "{srv_code}"\r\n')

            deadline = asyncio.get_running_loop().time() + 10.0
            while not port_file.exists() or ":" not in port_file.read_text(encoding="utf-8"):
                assert asyncio.get_running_loop().time() < deadline
                await asyncio.sleep(0.05)
            child_pid_str, bound_port_str = port_file.read_text(encoding="utf-8").strip().split(":", 1)
            bound_port = int(bound_port_str)
            child_pid = int(child_pid_str)

            ports_resp = await client.get(f"/v1/worktrees/{wt.id}/ports", params={"refresh": "true"})
            assert ports_resp.status_code == 200
            matched = [p for p in ports_resp.json()["items"] if p["port"] == bound_port]
            assert len(matched) == 1
            assert matched[0]["pid"] == child_pid
            assert matched[0]["terminal_id"] == tid

            await ws.disconnect()
            del_resp = await client.delete(f"/v1/terminals/{tid}")
            assert del_resp.status_code == 200
            assert not psutil.pid_exists(child_pid)

            ports_after = await client.get(f"/v1/worktrees/{wt.id}/ports", params={"refresh": "true"})
            assert ports_after.status_code == 200
            assert ports_after.json()["items"] == []
    finally:
        with contextlib.suppress(Exception):
            await pty_manager.close()
        await ws_manager.close()
        await db.close()
        _ = (json, _JSON_DICT_ADAPTER)
