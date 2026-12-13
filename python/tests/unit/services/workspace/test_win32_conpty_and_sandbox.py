# pyright: strict
"""Windows ConPTY 交互终端、Shell 自动探测链、盘符浏览根与大小写不敏感路径沙箱测试。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import shutil
import subprocess
import sys
import time
from datetime import UTC, datetime
from pathlib import Path

import httpx
import psutil
import pytest
from fastapi import FastAPI

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.terminals import router as default_terminals_router
from ello.core.database import Database
from ello.core.errors import HardBlockedL3Error
from ello.services.realtime import InMemorySecretRegistry, WebSocketManager
from ello.services.workspace._paths import (
    default_browse_roots,
    is_within_roots,
    resolve_browse_path_sync,
    resolve_contained_path_sync,
)
from ello.services.workspace.dirs_models import validate_clone_url_sync
from ello.services.workspace.errors import PathAccessDeniedError
from ello.services.workspace.file_io import delete_path_sync
from ello.services.workspace.gitignore import is_within_root
from ello.services.workspace.ports import PortScanConfig, PortScanner
from ello.services.workspace.pty import (
    ALLOWED_SIGNAL_NAMES,
    CredentialFilter,
    PtyConfig,
    PtyExitedError,
    PtyInvalidSignalError,
    PtyManager,
    PtySession,
    PtySubscription,
    build_shell_command_args,
    normalize_signal_name,
    resolve_shell_sync,
)
from ello.services.workspace.pty._backend_win import WinConPtyBackend
from ello.services.workspace.pty.env_filter import build_shell_argv, validate_cwd_sync
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from tests.runtime_helpers import mount_test_runtime
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction
from tests.unit.services.workspace.test_pty_and_ports_api import (
    _AsgiWebSocketClient,  # pyright: ignore[reportPrivateUsage]
    _recv_bytes_until,  # pyright: ignore[reportPrivateUsage]
    _recv_until_replay_done,  # pyright: ignore[reportPrivateUsage]
)

_WIN32_ONLY = pytest.mark.skipif(sys.platform != "win32", reason="Windows ConPTY live integration test")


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


def test_b1_validate_clone_url_blocks_double_decode_and_malformed_unc_file_url(tmp_path: Path) -> None:
    """B1 回归：`validate_clone_url_sync` 拒绝双重解码穿越与畸形 UNC，且 `exec_url` 严格绑定 canonical 路径。"""
    allowed = tmp_path / "allowed"
    repo_with_space = allowed / "my repo"
    repo_with_space.mkdir(parents=True)
    outside = tmp_path / "outside"
    outside.mkdir()

    allowed_real = os.path.realpath(allowed)
    repo_real = os.path.realpath(repo_with_space)

    # 1. 合法本地 file:// URL 的 exec_url 必须等于校验后的 canonical local_real，杜绝与 git clone 解耦
    exec_url, redacted_url = validate_clone_url_sync(repo_with_space.as_uri(), (allowed_real,))
    assert os.path.normcase(exec_url) == os.path.normcase(repo_real)
    assert os.path.normcase(redacted_url) == os.path.normcase(repo_real)

    # 2. 双重编码 `%252e%252e` 位于 outside 下，单次解码后为字面 `%2e%2e`（仍在 outside 内），必须拒绝
    outside_uri = outside.as_uri().rstrip("/")
    double_encoded = f"{outside_uri}/%252e%252e/allowed/my%20repo"
    with pytest.raises(PathAccessDeniedError):
        validate_clone_url_sync(double_encoded, (allowed_real,))

    # 3. 远程主机与畸形 `file://server/C:/...` 均必须拒绝
    with pytest.raises(PathAccessDeniedError):
        validate_clone_url_sync("file://evilhost/share/repo.git", (allowed_real,))
    with pytest.raises(PathAccessDeniedError):
        validate_clone_url_sync("file://server/C:/allowed/repo.git", (allowed_real,))


def test_b4_workspace_paths_and_cwd_block_drive_root_ads_junction_dotdot_and_strip_prefix(tmp_path: Path) -> None:
    """B4 回归：封堵驱动器相对路径、根相对路径、NTFS ADS、`escape_junc\\..` 折叠并剥离 `\\\\?\\` 前缀。"""
    wt = tmp_path / "wt_b4"
    sub = wt / "sub"
    sub.mkdir(parents=True)
    outside = tmp_path / "outside_b4"
    outside.mkdir()
    create_dir_link_or_junction(wt / "escape_junc", outside)

    wt_real = os.path.realpath(wt)
    sub_real = os.path.realpath(sub)

    # 1. `\\?\` 扩展前缀剥离校验
    if sys.platform == "win32":
        assert is_within_roots(f"\\\\?\\{sub_real}", (wt_real,))
        assert is_within_root(f"\\\\?\\{wt_real}", sub_real)
        resolved_ext = validate_cwd_sync(wt_real, f"\\\\?\\{sub_real}")
        assert os.path.normcase(str(resolved_ext)) == os.path.normcase(sub_real)

    # 2. `resolve_contained_path_sync` 与 `resolve_browse_path_sync` 拒绝驱动器相对路径、ADS 与根相对路径
    for bad_rel in ("E:README.md", "C:ok.png", "sub:stream", "sub::$DATA"):
        with pytest.raises(PathAccessDeniedError):
            resolve_contained_path_sync(wt_real, bad_rel)
        with pytest.raises(PathAccessDeniedError):
            resolve_browse_path_sync(bad_rel, (wt_real,))
    if os.name == "nt":
        with pytest.raises(PathAccessDeniedError):
            resolve_contained_path_sync(wt_real, "/sub")
        with pytest.raises(PathAccessDeniedError):
            resolve_browse_path_sync("/sub", (wt_real,))

    # 3. `validate_cwd_sync` 拦截相对/绝对 `escape_junc\..`、驱动器相对路径、根相对路径与 ADS
    for bad_cwd in (
        "escape_junc/..",
        r"escape_junc\..",
        f"{wt_real}{os.sep}escape_junc{os.sep}..",
        "E:sub",
        "sub:stream",
        "sub::$DATA",
    ):
        with pytest.raises(HardBlockedL3Error):
            validate_cwd_sync(wt_real, bad_cwd)
    if os.name == "nt":
        with pytest.raises(HardBlockedL3Error):
            validate_cwd_sync(wt_real, "/sub")
        with pytest.raises(HardBlockedL3Error):
            validate_cwd_sync(wt_real, r"\sub")

    # 合法内部子目录回退仍允许
    assert os.path.normcase(str(validate_cwd_sync(wt_real, "sub/.."))) == os.path.normcase(wt_real)


class _FakeWinPtyProc:
    """可控 ConPTY 替身：用于跨平台验证写锁/UTF-8 增量解码隔离（B5）与析构防误杀（P2-2）。"""

    def __init__(self) -> None:
        self.pid = 999991
        self.closed = False
        self.writes: list[str] = []
        self.alive = True
        self.destructor_close_called = False

    @property
    def exitstatus(self) -> int | None:
        return None if self.alive else 0

    def isalive(self) -> bool:
        # 复现 pywinpty 3.x 真实行为：isalive() 会把 self.closed 翻回 not alive
        self.closed = not self.alive
        return self.alive

    def read(self, size: int = 1024) -> str:
        _ = size
        return ""

    def write(self, s: str) -> int:
        self.writes.append(s)
        return len(s)

    def setwinsize(self, rows: int, cols: int) -> None:
        _ = (rows, cols)

    def close(self) -> None:
        self.destructor_close_called = True


@pytest.mark.asyncio
async def test_b5_and_p2_win_conpty_write_sigint_utf8_isolation_and_close_guard() -> None:
    """B5 + P2-2 回归：`SIGINT` 不破坏多字节 UTF-8 增量解码器，关闭后 `isalive()` 不翻回 `closed` 且中和析构。"""
    fake_proc = _FakeWinPtyProc()
    backend = WinConPtyBackend(proc=fake_proc, cols=80, rows=24)

    async def _noop_wait_exit() -> int:
        await asyncio.sleep(30)
        return 0

    # 用最小 PtySession 包装以验证同一 _write_lock 串行化
    backend.wait_exit = _noop_wait_exit  # type: ignore[method-assign]
    session = PtySession(  # noqa: S604 — PtySession.shell 仅为展示用路径标签，并非 subprocess shell=True
        terminal_id="term_b5_utf8",
        worktree_id="wt_b5",
        cwd="/tmp",  # noqa: S108 — 纯内存 stub 测试，不触碰磁盘
        shell="powershell.exe",
        title="b5",
        cols=80,
        rows=24,
        backend=backend,
        config=PtyConfig(),
        created_at="2026-01-01T00:00:00Z",
        clock=lambda: datetime.now(UTC),
    )
    try:
        # 1. 跨块多字节 UTF-8（'中' = \xe4\xb8\xad）中间穿插 SIGINT，不得破坏解码器产生 \ufffd
        await session.write(b"\xe4\xb8")
        await session.send_signal("SIGINT")
        await session.write(b"\xad")
        assert fake_proc.writes == ["\x03", "中"]

        # 2. 并发写入与 SIGINT 串行无竞争
        fake_proc.writes.clear()
        await asyncio.gather(
            session.write("你好".encode()),
            session.send_signal("SIGINT"),
            session.write("世界".encode()),
        )
        combined = "".join(fake_proc.writes)
        assert "\ufffd" not in combined
        assert "\x03" in combined
        assert "你好" in combined and "世界" in combined
    finally:
        backend.close()
        session._supervisor_task.cancel()  # pyright: ignore[reportPrivateUsage]
        with contextlib.suppress(asyncio.CancelledError):
            await session._supervisor_task  # pyright: ignore[reportPrivateUsage]

    # P2-2: 关闭后即便并发触发 _is_proc_alive_safe 或 proc.close()，绝不翻回 closed 且不触发真实析构 close
    assert fake_proc.closed is True
    assert backend._is_proc_alive_safe(fake_proc) is False  # pyright: ignore[reportPrivateUsage]
    assert fake_proc.closed is True
    fake_proc.close()
    assert fake_proc.destructor_close_called is False


@_WIN32_ONLY
def test_b5_powershell_command_args_propagates_cmdlet_and_native_exit_codes() -> None:
    """B5 回归（Windows PowerShell 实机）：同时检查 `$?` 与 `$LASTEXITCODE`，避免 cmdlet 报错被 `0` 吞掉。"""
    ps_bin = shutil.which("powershell.exe") or shutil.which("pwsh.exe")
    assert ps_bin is not None

    # 1. 先执行原生退出码 0 再触发 cmdlet 失败 -> 必须返回非零（1）
    cmd_fail_args = build_shell_command_args(
        ps_bin,
        r"cmd /c exit 0; Get-Item C:\definitely_missing_ello_b5_path -ErrorAction Continue",
    )
    res_cmdlet = subprocess.run(  # noqa: S603 — 受控实机 PowerShell 退出码回归测试
        [ps_bin, *cmd_fail_args],
        capture_output=True,
        text=True,
        timeout=15.0,
        check=False,
    )
    assert res_cmdlet.returncode != 0

    # 2. 原生子进程显式退出码 7 -> 必须精确透传 7
    py_fail_args = build_shell_command_args(ps_bin, f'& "{sys.executable}" -c "import sys; sys.exit(7)"')
    res_native = subprocess.run(  # noqa: S603 — 受控实机 PowerShell 退出码回归测试
        [ps_bin, *py_fail_args],
        capture_output=True,
        text=True,
        timeout=15.0,
        check=False,
    )
    assert res_native.returncode == 7

    # 3. 正常命令 -> 退出码 0
    ok_args = build_shell_command_args(ps_bin, "Write-Output 'ok'")
    res_ok = subprocess.run(  # noqa: S603 — 受控实机 PowerShell 退出码回归测试
        [ps_bin, *ok_args],
        capture_output=True,
        text=True,
        timeout=15.0,
        check=False,
    )
    assert res_ok.returncode == 0


def _wait_pid_file_sync(pid_file: Path, timeout_sec: float = 12.0) -> int:
    deadline = time.monotonic() + timeout_sec
    while time.monotonic() < deadline:
        if pid_file.exists():
            content = pid_file.read_text(encoding="utf-8").strip()
            if content.isdigit():
                return int(content)
        time.sleep(0.05)
    raise AssertionError(f"Orphan grandchild PID file not written: {pid_file}")


def _wait_pid_gone_sync(pid: int, timeout_sec: float = 3.0) -> bool:
    deadline = time.monotonic() + timeout_sec
    while time.monotonic() < deadline:
        if not psutil.pid_exists(pid):
            return True
        time.sleep(0.05)
    return not psutil.pid_exists(pid)


def _build_detached_orphan_launcher_cmd(pid_file: Path) -> str:
    launcher = (
        "import subprocess, sys; "
        "p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)'], "
        "stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, "
        "creationflags=subprocess.CREATE_NO_WINDOW | subprocess.CREATE_NEW_PROCESS_GROUP); "
        f"open(r'{pid_file}', 'w').write(str(p.pid))"
    )
    return f'& "{sys.executable}" -c "{launcher}"\r\n'


@_WIN32_ONLY
@pytest.mark.asyncio
async def test_b3_win32_conpty_job_object_reaps_detached_orphan_grandchild(tmp_path: Path) -> None:
    """B3 回归（Windows 实机）：脱离控制台孤儿孙进程在 Shell `exit`/`delete_terminal`/`force_kill` 时 100% 清场。"""
    worktree = tmp_path / "win_b3_orphan"
    worktree.mkdir()
    orphan_pids: list[int] = []
    try:
        async with PtyManager(config=PtyConfig()) as manager:
            # 场景 1：Shell 自然 exit -> reap_residual_members 通过 Job Object 回收脱离父 PID 链的孤儿孙进程
            snap_exit = await manager.create_terminal("wt_b3_exit", worktree_path=worktree)
            sess_exit = manager.get_session(snap_exit.id)
            pid_file_1 = worktree / "orphan_exit.pid"
            await sess_exit.write(_build_detached_orphan_launcher_cmd(pid_file_1))
            orphan_1 = await asyncio.to_thread(_wait_pid_file_sync, pid_file_1)
            orphan_pids.append(orphan_1)
            assert psutil.pid_exists(orphan_1)
            await sess_exit.write("exit\r\n")
            await asyncio.wait_for(sess_exit.wait_exited(), timeout=10.0)
            assert await asyncio.to_thread(_wait_pid_gone_sync, orphan_1)

            # 场景 2：delete_terminal -> terminate_gracefully 通过 Job Object 回收孤儿孙进程
            snap_del = await manager.create_terminal("wt_b3_del", worktree_path=worktree)
            sess_del = manager.get_session(snap_del.id)
            pid_file_2 = worktree / "orphan_del.pid"
            await sess_del.write(_build_detached_orphan_launcher_cmd(pid_file_2))
            orphan_2 = await asyncio.to_thread(_wait_pid_file_sync, pid_file_2)
            orphan_pids.append(orphan_2)
            assert psutil.pid_exists(orphan_2)
            await manager.delete_terminal(snap_del.id)
            assert await asyncio.to_thread(_wait_pid_gone_sync, orphan_2)

            # 场景 3：force_kill -> Job Object 立即强杀孤儿孙进程
            snap_kill = await manager.create_terminal("wt_b3_kill", worktree_path=worktree)
            sess_kill = manager.get_session(snap_kill.id)
            pid_file_3 = worktree / "orphan_kill.pid"
            await sess_kill.write(_build_detached_orphan_launcher_cmd(pid_file_3))
            orphan_3 = await asyncio.to_thread(_wait_pid_file_sync, pid_file_3)
            orphan_pids.append(orphan_3)
            assert psutil.pid_exists(orphan_3)
            await sess_kill._backend.force_kill(PtyConfig())  # pyright: ignore[reportPrivateUsage]
            assert await asyncio.to_thread(_wait_pid_gone_sync, orphan_3)
            await manager.delete_terminal(snap_kill.id)
    finally:
        for pid in orphan_pids:
            if pid > 1 and psutil.pid_exists(pid):
                with contextlib.suppress(psutil.Error):
                    psutil.Process(pid).kill()


@_WIN32_ONLY
@pytest.mark.asyncio
async def test_p2_win32_conpty_ws_process_frame_transitions(tmp_path: Path) -> None:
    """P2-3 回归（Windows 实机）：验证 WebSocket `process` 帧在启动前台子进程与 `SIGINT` 后正确切换。"""
    import json as _json
    from typing import cast

    db = Database(tmp_path / "ello_home_proc")
    await db.init()
    proj_repo = ProjectRepository(db)
    wt_repo = WorktreeRepository(db)
    repo_dir = tmp_path / "win_proc_repo"
    repo_dir.mkdir()
    repo_real = await asyncio.to_thread(os.path.realpath, repo_dir)
    proj = await proj_repo.create(name="win-proc", root_path=repo_real)
    wt = await wt_repo.create(project_id=proj.id, path=repo_real, branch="main", is_primary=True)

    ws_manager = WebSocketManager(default_token="win_proc_" + "tok")
    pty_manager = PtyManager(worktree_repo=wt_repo, config=PtyConfig())
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    mount_test_runtime(
        app,
        token="win_proc_" + "tok",
        pty_manager=pty_manager,
        ws_manager=ws_manager,
        ws_enable_heartbeat=False,
    )
    app.include_router(default_terminals_router, prefix="/v1")
    ws_headers = {"Authorization": "Bearer win_proc_" + "tok"}

    async def _recv_process_frame(
        ws: _AsgiWebSocketClient,
        *,
        expected_active: bool,
        timeout: float = 10.0,
    ) -> dict[str, object]:
        deadline = asyncio.get_running_loop().time() + timeout
        while True:
            remaining = deadline - asyncio.get_running_loop().time()
            assert remaining > 0, f"Timed out waiting for process frame active={expected_active}"
            msg = await ws.receive(timeout=remaining)
            if msg.get("type") != "websocket.send":
                continue
            text = msg.get("text")
            if not isinstance(text, str):
                continue
            raw_obj: object = _json.loads(text)
            if isinstance(raw_obj, dict):
                frame = cast(dict[str, object], raw_obj)
                if frame.get("type") == "process" and frame.get("active") is expected_active:
                    return frame

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            resp = await client.post(f"/v1/worktrees/{wt.id}/terminals", json={"cols": 96, "rows": 28})
            assert resp.status_code == 201
            tid = resp.json()["id"]

            ws = _AsgiWebSocketClient(app, f"/v1/terminals/{tid}/ws", headers=ws_headers)
            assert (await ws.connect())["type"] == "websocket.accept"
            await _recv_until_replay_done(ws)

            # 启动前台睡眠子进程，等待 WS 推送 active=True 的 process 帧
            await ws.send_text(f'& "{sys.executable}" -c "import time; time.sleep(30)"\r\n')
            active_frame = await _recv_process_frame(ws, expected_active=True)
            assert active_frame["active"] is True
            active_label = active_frame.get("label")
            assert isinstance(active_label, str) and "python" in active_label.lower()

            # 发送 SIGINT 中断前台子进程，等待 WS 推送 active=False 的 process 帧
            await ws.send_json({"type": "signal", "signal": "SIGINT"})
            idle_frame = await _recv_process_frame(ws, expected_active=False)
            assert idle_frame["active"] is False

            await ws.disconnect()
            del_resp = await client.delete(f"/v1/terminals/{tid}")
            assert del_resp.status_code == 200
    finally:
        with contextlib.suppress(Exception):
            await pty_manager.close()
        await ws_manager.close()
        await db.close()


class _BackpressuredBackendStub:
    """模拟 POSIX `master_fd` 写背压阻塞的后端替身，验证 `send_signal('SIGINT')` 绝不被写锁死锁（R2-2）。"""

    def __init__(self) -> None:
        self.pid = 999992
        self.pgid = 999992
        self.is_closed = False
        self.write_started = asyncio.Event()
        self.release_write = asyncio.Event()
        self.signals_received: list[str] = []

    def start_reading(
        self,
        loop: asyncio.AbstractEventLoop,
        *,
        terminal_id: str,
        read_chunk_bytes: int,
        on_output: object,
    ) -> None:
        _ = (loop, terminal_id, read_chunk_bytes, on_output)

    def drain_output(self, read_chunk_bytes: int, on_output: object) -> None:
        _ = (read_chunk_bytes, on_output)

    async def write(self, payload: bytes) -> None:
        _ = payload
        self.write_started.set()
        await self.release_write.wait()

    async def resize(self, cols: int, rows: int) -> None:
        _ = (cols, rows)

    def foreground_pgid_nowait(self) -> int | None:
        return None

    async def send_signal(self, sig_name: str, sig: object) -> None:
        _ = sig
        self.signals_received.append(sig_name)

    async def wait_exit(self) -> int:
        await asyncio.sleep(30)
        return 0

    async def reap_residual_members(self) -> None:
        return None

    async def terminate_gracefully(self, supervisor_task: asyncio.Task[None], config: PtyConfig) -> None:
        _ = (supervisor_task, config)
        self.is_closed = True

    async def force_kill(self, config: PtyConfig) -> None:
        _ = config
        self.is_closed = True

    def close(self) -> None:
        self.is_closed = True


@pytest.mark.asyncio
async def test_r2_pty_session_send_signal_not_deadlocked_by_backpressured_write() -> None:
    """R2-2 回归：`write()` 在写背压阻塞持有 `_write_lock` 时，`send_signal('SIGINT')` 仍能立即投递不死锁。"""
    stub = _BackpressuredBackendStub()
    session = PtySession(  # noqa: S604 — 内存 stub 测试，不启动真实进程
        terminal_id="term_r2_bp",
        worktree_id="wt_r2_bp",
        cwd="/tmp",  # noqa: S108 — 纯内存 stub 测试，不触碰磁盘
        shell="/bin/sh",
        title="r2-bp",
        cols=80,
        rows=24,
        backend=stub,  # type: ignore[arg-type]
        config=PtyConfig(),
        created_at="2026-01-01T00:00:00Z",
        clock=lambda: datetime.now(UTC),
    )
    write_task = asyncio.create_task(session.write(b"x" * 65536))
    try:
        await asyncio.wait_for(stub.write_started.wait(), timeout=2.0)
        # 此时 write_task 正持有 session._write_lock 并阻塞在背压上；SIGINT 必须立即穿透到达后端
        delivered = await asyncio.wait_for(session.send_signal("SIGINT"), timeout=1.0)
        assert delivered == "SIGINT"
        assert stub.signals_received == ["SIGINT"]
    finally:
        stub.release_write.set()
        with contextlib.suppress(BaseException):
            await asyncio.wait_for(write_task, timeout=2.0)
        stub.close()
        session._supervisor_task.cancel()  # pyright: ignore[reportPrivateUsage]
        with contextlib.suppress(asyncio.CancelledError):
            await session._supervisor_task  # pyright: ignore[reportPrivateUsage]


def test_r2_delete_path_sync_top_level_junction_preserves_real_target_dir(tmp_path: Path) -> None:
    """R2-3 回归：顶层删除仓内 NTFS Junction / 目录软链 `docs_link` 时仅移除连接点，完整保留真实 `docs` 目录。"""
    repo = tmp_path / "repo_r2_del"
    docs = repo / "docs"
    docs.mkdir(parents=True)
    note = docs / "important.md"
    note.write_text("keep-me", encoding="utf-8")

    docs_link = repo / "docs_link"
    create_dir_link_or_junction(docs_link, docs)
    assert os.path.lexists(docs_link)

    delete_path_sync(repo, "docs_link", recursive=True)

    assert not os.path.lexists(docs_link)
    assert docs.is_dir()
    assert note.read_text(encoding="utf-8") == "keep-me"
