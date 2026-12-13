# pyright: strict
"""真实 POSIX PTY 管理器、128KB 环形缓冲、CredentialFilter 与进程组优雅停机集成测试。"""

from __future__ import annotations

import asyncio
import os
import sys
from pathlib import Path

import psutil
import pytest

from ello.core.errors import HardBlockedL3Error, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.services.realtime import InMemorySecretRegistry, RealtimeHub
from ello.services.workspace.pty import (
    DEFAULT_RING_BUFFER_BYTES,
    ByteRingBuffer,
    CredentialFilter,
    PtyConfig,
    PtyExitedError,
    PtyInvalidCwdError,
    PtyLimitReachedError,
    PtyManager,
    PtySession,
    PtySubscription,
)
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction

_POSIX_ONLY = pytest.mark.skipif(
    sys.platform == "win32",
    reason="POSIX /bin/sh shell commands; Windows ConPTY covered in test_win32_conpty_and_sandbox.py",
)


def _count_open_fds() -> int:
    for fd_dir in ("/dev/fd", "/proc/self/fd"):
        if os.path.isdir(fd_dir):
            return len(os.listdir(fd_dir))
    return -1


async def _collect_until(
    sub: PtySubscription,
    needle: bytes,
    *,
    timeout: float = 5.0,
) -> bytes:
    buf = bytearray(sub.replay_bytes)
    if needle in buf:
        return bytes(buf)
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        remaining = deadline - asyncio.get_running_loop().time()
        if remaining <= 0:
            raise AssertionError(f"Timed out waiting for {needle!r}; got tail={bytes(buf[-400:])!r}")
        item = await asyncio.wait_for(sub.queue.get(), timeout=remaining)
        if item.kind == "output":
            buf.extend(item.data)
            if needle in buf:
                return bytes(buf)
        else:
            raise AssertionError(f"PTY exited (code={item.exit_code}) before emitting {needle!r}; got={bytes(buf)!r}")


async def _wait_for_active_fg(session: PtySession, *, expected: bool, timeout: float = 5.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while True:
        meta = await session.inspect_process_metadata()
        if meta.has_active_foreground_process is expected:
            return
        if asyncio.get_running_loop().time() >= deadline:
            raise AssertionError(f"Timed out waiting for has_active_foreground_process={expected}; last={meta}")
        await asyncio.sleep(0.05)


def test_byte_ring_buffer_bounds_128kb_and_aligns_utf8_wrap() -> None:
    ring = ByteRingBuffer(max_bytes=DEFAULT_RING_BUFFER_BYTES)
    assert ring.max_bytes == 131_072

    # 未溢出时原样返回
    initial = "hello-世界-123".encode()
    ring.append(initial)
    assert ring.truncated is False
    assert ring.snapshot() == initial

    # 连续写入超过 128KB 的多字节 UTF-8 数据（每字符 3 字节），验证容量上限与首字节对齐不乱码
    chunk = ("中" * 1000).encode("utf-8")
    for _ in range(60):
        ring.append(chunk)

    assert ring.truncated is True
    assert ring.size == DEFAULT_RING_BUFFER_BYTES
    snap = ring.snapshot(align_utf8=True)
    assert len(snap) <= DEFAULT_RING_BUFFER_BYTES
    assert len(snap) >= DEFAULT_RING_BUFFER_BYTES - 3
    decoded = snap.decode("utf-8")
    assert decoded.startswith("中")
    assert "\ufffd" not in decoded


def test_credential_filter_strips_ello_tokens_connector_secrets_and_registry_values(tmp_path: Path) -> None:
    dynamic_val = "live_bearer_" + "9876543210"
    registry = InMemorySecretRegistry([dynamic_val])
    cred_filter = CredentialFilter(secret_registry=registry)

    user_home = str(tmp_path / "user")
    ello_home = str(tmp_path / "ello-home")
    worktree_dir = str(tmp_path / "worktree")

    raw_env = {
        "PATH": "/usr/bin:/bin",
        "HOME": user_home,
        "ELLO_HOME": ello_home,
        "ELLO_API_TOKEN": "tok_server_alpha",
        "ELLO_AUTH_TOKEN": "tok_auth_beta",
        "ELLO_MCP_TOKEN": "tok_mcp_gamma",
        "ELLO_BRIDGE_TOKEN": "tok_bridge_delta",
        "ELLO_BRIDGE_URL": "http://127.0.0.1:41999",
        "ELLO_RUN_TOKEN": "tok_run_ephemeral_256bit",
        "ELLO_CONNECTOR_FEISHU_SECRET": "sec_connector_1",
        "ELLO_RUN_ID": "run_01JXYZ",
        "ELLO_SESSION_ID": "ses_01JXYZ",
        "ELLO_BOT_ID": "bot_01JXYZ",
        "ELLO_DISPATCH_ID": "dsp_01JXYZ",
        "FEISHU_APP_SECRET": "sec_feishu_2",
        "FEISHU_ENCRYPT_KEY": "key_feishu_3",
        "LARK_VERIFICATION_TOKEN": "tok_lark_4",
        "ONEBOT_ACCESS_TOKEN": "tok_onebot_5",
        "UNEXPECTED_VAR_WITH_SECRET": f"prefix-{dynamic_val}-suffix",
        "SAFE_DEV_VAR": "keep-me",
    }
    cleaned = cred_filter.sanitize_env(raw_env, cwd=worktree_dir)

    assert cleaned["PATH"] == "/usr/bin:/bin"
    assert cleaned["ELLO_HOME"] == ello_home
    assert cleaned["SAFE_DEV_VAR"] == "keep-me"
    assert cleaned["PWD"] == worktree_dir
    assert cleaned["TERM"] == "xterm-256color"

    for stripped_key in (
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_MCP_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_BRIDGE_URL",
        "ELLO_RUN_TOKEN",
        "ELLO_CONNECTOR_FEISHU_SECRET",
        "ELLO_RUN_ID",
        "ELLO_SESSION_ID",
        "ELLO_BOT_ID",
        "ELLO_DISPATCH_ID",
        "FEISHU_APP_SECRET",
        "FEISHU_ENCRYPT_KEY",
        "LARK_VERIFICATION_TOKEN",
        "ONEBOT_ACCESS_TOKEN",
        "UNEXPECTED_VAR_WITH_SECRET",
    ):
        assert stripped_key not in cleaned


async def test_pty_cwd_realpath_rejects_traversal_and_symlink_escape(tmp_path: Path) -> None:
    worktree = tmp_path / "repo"
    sub_ok = worktree / "nested"
    outside = tmp_path / "outside"
    sub_ok.mkdir(parents=True)
    outside.mkdir(parents=True)

    escape_link = worktree / "escape_link"
    create_dir_link_or_junction(escape_link, outside)

    cfg = (
        PtyConfig(login_shell=False)
        if sys.platform == "win32"
        else PtyConfig(default_shell="/bin/sh", login_shell=False)
    )
    shell_args = None if sys.platform == "win32" else ["-i"]
    async with PtyManager(config=cfg) as manager:
        with pytest.raises(HardBlockedL3Error):
            await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="../outside")

        with pytest.raises(HardBlockedL3Error):
            await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="escape_link")

        with pytest.raises(HardBlockedL3Error):
            await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="escape_link/..")

        with pytest.raises(PtyInvalidCwdError):
            await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="does-not-exist")

        with pytest.raises(PtyInvalidCwdError):
            await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="nested\x00bad")

        snap = await manager.create_terminal("wt_sec", worktree_path=worktree, cwd="nested", args=shell_args)
        assert snap.cwd == await asyncio.to_thread(os.path.realpath, sub_ok)
        assert snap.status == "running"


@_POSIX_ONLY
async def test_real_pty_cd_pwd_ansi_resize_sigint_and_credential_filter(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    worktree = tmp_path / "wt"
    subdir = worktree / "alpha"
    subdir.mkdir(parents=True)

    server_tok = "ello_srv_" + "secret_value_abc"
    monkeypatch.setenv("ELLO_API_TOKEN", server_tok)
    monkeypatch.setenv("FEISHU_APP_SECRET", "feishu_sec_" + "xyz")
    monkeypatch.setenv("CUSTOM_LEAK_VAR", server_tok)
    monkeypatch.setenv("SAFE_USER_MARKER", "hello-user-env")

    registry = InMemorySecretRegistry([server_tok])
    cred_filter = CredentialFilter(secret_registry=registry)

    async with PtyManager(
        config=PtyConfig(default_shell="/bin/sh", login_shell=False),
        credential_filter=cred_filter,
    ) as manager:
        snap = await manager.create_terminal(
            "wt_real",
            worktree_path=worktree,
            cols=92,
            rows=28,
            args=["-i"],
        )
        session = manager.get_session(snap.id)
        sub = session.subscribe()
        try:
            # 1. cd + pwd 持久状态（使用 printf 避免 PTY 回显命中锚点）
            await session.write("cd alpha && pwd && printf 'MARK_%s\\n' CD_OK\n")
            out = await _collect_until(sub, b"MARK_CD_OK")
            subdir_real = await asyncio.to_thread(os.path.realpath, subdir)
            assert subdir_real.encode("utf-8") in out

            # 2. 真实 ANSI 转义输出原样透传
            await session.write("printf '\\033[31mANSI_%s\\033[0m\\n' RED_OK\n")
            out = await _collect_until(sub, b"\x1b[31mANSI_RED_OK\x1b[0m")
            assert b"\x1b[31mANSI_RED_OK\x1b[0m" in out

            # 3. 实时 TIOCSWINSZ resize 验证 stty size
            await session.resize(cols=117, rows=37)
            await session.write("stty size && printf 'MARK_%s\\n' SIZE_OK\n")
            out = await _collect_until(sub, b"MARK_SIZE_OK")
            assert b"37 117" in out

            # 4. CredentialFilter 实测：子进程环境中零敏感凭据，保留普通用户变量
            await session.write(
                'printf "ENV_CHECK:%s|%s|%s|%s:DONE_%s\\n" '
                '"$ELLO_API_TOKEN" "$FEISHU_APP_SECRET" "$CUSTOM_LEAK_VAR" "$SAFE_USER_MARKER" OK\n'
            )
            out = await _collect_until(sub, b":DONE_OK")
            assert b"ENV_CHECK:|||hello-user-env:DONE_OK" in out
            assert server_tok.encode("utf-8") not in out

            # 5. 前台活跃子进程检测 + SIGINT 中断 sleep 且 Shell 继续存活
            await _wait_for_active_fg(session, expected=False)
            await session.write("sleep 30\n")
            await _wait_for_active_fg(session, expected=True)
            meta_busy = await session.inspect_process_metadata()
            assert meta_busy.has_active_foreground_process is True
            assert meta_busy.active_process_count >= 1
            assert meta_busy.foreground_process is not None
            assert "sleep" in meta_busy.foreground_process.cmdline

            sig_name = await session.send_signal("SIGINT")
            assert sig_name == "SIGINT"
            await _wait_for_active_fg(session, expected=False)

            await session.write("printf 'AFTER_%s\\n' SIGINT_ALIVE\n")
            await _collect_until(sub, b"AFTER_SIGINT_ALIVE")
        finally:
            sub.close()


@_POSIX_ONLY
async def test_pty_persists_across_disconnect_and_replays_128kb_ring_buffer(tmp_path: Path) -> None:
    worktree = tmp_path / "wt_replay"
    worktree.mkdir()

    async with PtyManager(
        config=PtyConfig(default_shell="/bin/sh", login_shell=False, ring_buffer_bytes=DEFAULT_RING_BUFFER_BYTES)
    ) as manager:
        snap = await manager.create_terminal("wt_replay", worktree_path=worktree, args=["-i"])
        session = manager.get_session(snap.id)

        # 客户端 1 挂载、输出状态并断开
        sub1 = session.subscribe()
        assert session.attached_client_count == 1
        await session.write("export PERSIST_VAR=still_here && printf 'BEFORE_%s\\n' DISCONNECT\n")
        await _collect_until(sub1, b"BEFORE_DISCONNECT")
        sub1.close()
        assert session.attached_client_count == 0
        assert session.status == "running"

        # 断开期间 PTY 继续存活并产生超过 128KB 的输出，最后打印锚点
        py_bin = sys.executable
        burst_code = "import sys; sys.stdout.write('X' * 150000 + '\\nTAIL_' + 'MARKER_128K\\n'); sys.stdout.flush()"
        await session.write(f'"{py_bin}" -c "{burst_code}"\n')
        deadline = asyncio.get_running_loop().time() + 5.0
        while b"TAIL_MARKER_128K" not in session.ring_buffer.snapshot():
            if asyncio.get_running_loop().time() >= deadline:
                raise AssertionError("Timed out waiting for ring buffer to capture TAIL_MARKER_128K")
            await asyncio.sleep(0.03)

        # 客户端 2 重连：回放有界 <= 128KB、含尾部锚点、旧前缀已被淘汰，且原 Shell 状态保持
        sub2 = session.subscribe()
        try:
            assert len(sub2.replay_bytes) <= DEFAULT_RING_BUFFER_BYTES
            assert b"TAIL_MARKER_128K" in sub2.replay_bytes
            assert b"BEFORE_DISCONNECT" not in sub2.replay_bytes

            await session.write('printf "VAR=%s\\n" "$PERSIST_VAR"\n')
            live_out = await _collect_until(sub2, b"VAR=still_here")
            assert b"VAR=still_here" in live_out
        finally:
            sub2.close()


async def test_pty_multi_split_capacity_and_sleep_worktree_isolation(tmp_path: Path) -> None:
    wt_a = tmp_path / "wt_a"
    wt_b = tmp_path / "wt_b"
    wt_a.mkdir()
    wt_b.mkdir()

    cfg = PtyConfig(
        default_shell=None if sys.platform == "win32" else "/bin/sh",
        login_shell=False,
        max_terminals_per_worktree=2,
        max_total_terminals=4,
    )
    shell_args = None if sys.platform == "win32" else ["-i"]
    async with PtyManager(config=cfg) as manager:
        t1, t2 = await asyncio.gather(
            manager.create_terminal("wt_a", worktree_path=wt_a, args=shell_args, title="left-pane"),
            manager.create_terminal("wt_a", worktree_path=wt_a, args=shell_args, title="right-pane"),
        )
        assert t1.id != t2.id
        assert t1.pid != t2.pid
        assert {t1.title, t2.title} == {"left-pane", "right-pane"}

        with pytest.raises(PtyLimitReachedError):
            await manager.create_terminal("wt_a", worktree_path=wt_a, args=shell_args)

        t3 = await manager.create_terminal("wt_b", worktree_path=wt_b, args=shell_args)
        assert len(await manager.list_terminals("wt_a")) == 2
        assert len(await manager.list_terminals("wt_b")) == 1

        # 休眠 wt_a 仅清理 wt_a 的全部终端，不影响 wt_b
        stopped = await manager.sleep_worktree("wt_a")
        assert stopped == 2
        assert await manager.list_terminals("wt_a") == []
        assert len(await manager.list_terminals("wt_b")) == 1
        assert psutil.pid_exists(t3.pid)


@_POSIX_ONLY
async def test_pty_clean_process_group_shutdown_kills_stubborn_children_zero_leaks(tmp_path: Path) -> None:
    worktree = tmp_path / "wt_shutdown"
    worktree.mkdir()
    pid_file = worktree / "stubborn.pid"

    fd_before = _count_open_fds()
    baseline_tasks = {task for task in asyncio.all_tasks() if not task.done()}

    hub = RealtimeHub()
    coord = LifespanCoordinator(shutdown_grace_sec=3.0)
    manager = PtyManager(
        config=PtyConfig(
            default_shell="/bin/sh",
            login_shell=False,
            sighup_grace_sec=0.15,
            sigterm_grace_sec=0.15,
            sigkill_wait_sec=1.0,
        ),
        realtime_hub=hub,
        lifespan=coord,
    )

    shell_pid = -1
    child_pid = -1
    try:
        snap = await manager.create_terminal("wt_shutdown", worktree_path=worktree, args=["-i"])
        shell_pid = snap.pid
        assert coord.registry.active_pty_count == 1
        session = manager.get_session(snap.id)

        # 启动忽略 SIGHUP 与 SIGTERM 的顽固子进程，验证 SIGHUP -> SIGTERM -> SIGKILL 进程组升级彻底回收
        stubborn_script = (
            "import os, signal, time; "
            "signal.signal(signal.SIGHUP, signal.SIG_IGN); "
            "signal.signal(signal.SIGTERM, signal.SIG_IGN); "
            f"open({str(pid_file)!r}, 'w').write(str(os.getpid())); "
            "time.sleep(60)"
        )
        await session.write(f'"{sys.executable}" -c "{stubborn_script}" &\n')

        deadline = asyncio.get_running_loop().time() + 5.0
        while not pid_file.exists() or not pid_file.read_text(encoding="utf-8").strip().isdigit():
            if asyncio.get_running_loop().time() >= deadline:
                raise AssertionError("Stubborn child did not record PID")
            await asyncio.sleep(0.03)
        child_pid = int(pid_file.read_text(encoding="utf-8").strip())
        assert psutil.pid_exists(child_pid)

        report = await coord.shutdown()
        assert report.stopped_ptys == 1
        assert report.remaining_tasks == 0
        assert report.errors == ()

        # 确认 Shell 与忽略 HUP/TERM 的子进程均已彻底终止
        assert not psutil.pid_exists(shell_pid)
        assert not psutil.pid_exists(child_pid)

        # 停机排水后拒绝新建终端
        with pytest.raises(ServerDrainingError):
            await manager.create_terminal("wt_shutdown", worktree_path=worktree, args=["-i"])

        # 已退出终端拒绝写入/resize/signal
        with pytest.raises(PtyExitedError):
            await session.write("echo nope\n")
        with pytest.raises(PtyExitedError):
            await session.resize(80, 24)
    finally:
        await manager.close()
        await hub.close()
        # 兜底清理（仅当断言失败提前跳出时防止测试进程残留）
        for pid in (child_pid, shell_pid):
            if pid > 1 and psutil.pid_exists(pid):
                with pytest.raises(psutil.NoSuchProcess):
                    p = psutil.Process(pid)
                    p.kill()
                    p.wait(timeout=1.0)
                    p.status()

    await asyncio.sleep(0.05)
    current_tasks = {task for task in asyncio.all_tasks() if not task.done()}
    assert current_tasks <= baseline_tasks
    if fd_before >= 0:
        fd_after = _count_open_fds()
        assert fd_after <= fd_before


@_POSIX_ONLY
async def test_lifespan_force_kill_escalation_leaves_zero_stray_tasks(tmp_path: Path) -> None:
    worktree = tmp_path / "wt_force"
    worktree.mkdir()
    baseline_tasks = {task for task in asyncio.all_tasks() if not task.done()}

    coord = LifespanCoordinator(shutdown_grace_sec=0.1)
    manager = PtyManager(
        config=PtyConfig(
            default_shell="/bin/sh",
            login_shell=False,
            sighup_grace_sec=2.0,
            sigterm_grace_sec=2.0,
            sigkill_wait_sec=1.0,
        ),
        lifespan=coord,
    )
    try:
        snap = await manager.create_terminal("wt_force", worktree_path=worktree, args=["-i"])
        session = manager.get_session(snap.id)
        # Shell 忽略 HUP/TERM，强制触发 LifespanCoordinator 超时升级 on_force_kill
        await session.write("trap '' HUP TERM; sleep 60\n")
        await _wait_for_active_fg(session, expected=True)

        report = await coord.shutdown()
        assert report.grace_exceeded is True
        assert report.force_killed_handles >= 1
        assert report.remaining_tasks == 0
        assert not psutil.pid_exists(snap.pid)
    finally:
        await manager.close()

    await asyncio.sleep(0.05)
    current_tasks = {task for task in asyncio.all_tasks() if not task.done()}
    assert current_tasks <= baseline_tasks
