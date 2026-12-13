# pyright: strict
"""Windows Job Object 4 级租约清场、`file:///` URL 解析与无 `dir_fd` 路径沙箱测试。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import socket
import subprocess
import sys
import time
from pathlib import Path

import psutil
import pytest

from ello.core.database import Database
from ello.services.realtime.hub import RealtimeHub
from ello.services.workbench import (
    VisualPayloadTooLargeError,
    VisualScratchService,
    WorkbenchError,
    WorkbenchLeaseManager,
    WorkbenchPathForbiddenError,
    WorkbenchStageService,
    ensure_session_scratch_dir_sync,
    read_confined_regular_file_sync,
    terminate_pgid_sync,
)
from ello.services.workbench._win_job import WindowsJobObject
from ello.services.workbench.artifact_collector import collect_run_artifacts_sync
from ello.services.workbench.visual_scratch import file_url_to_local_path
from ello.services.workspace.pty import PtyConfig, PtyManager, build_shell_command_args, resolve_shell_sync
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction

_WIN32_ONLY = pytest.mark.skipif(sys.platform != "win32", reason="Windows Job Object live integration test")
_TINY_PNG = (
    b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01"
    b"\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc`\x00\x01"
    b"\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82"
)


def _is_port_listening(port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.settimeout(0.2)
        return sock.connect_ex(("127.0.0.1", port)) == 0


def test_file_url_to_local_path_handles_windows_drive_unc_and_encoded_chars() -> None:
    if os.name == "nt":
        assert file_url_to_local_path("file:///C:/Users/demo/page.html") == r"C:\Users\demo\page.html"
        assert file_url_to_local_path("file://localhost/E:/code/%E6%B5%8B%E8%AF%95%20%E9%A1%B5.html") == (
            r"E:\code\测试 页.html"
        )
        assert file_url_to_local_path("file://fileserver/share/report.html") == r"\\fileserver\share\report.html"
        # 容错双斜杠盘符写法
        assert file_url_to_local_path("file://C:/Users/demo/arch.png") == r"C:\Users\demo\arch.png"
    else:
        assert file_url_to_local_path("file:///var/data/demo/page.html") == "/var/data/demo/page.html"
        assert (
            file_url_to_local_path("file://localhost/var/data/%E6%B5%8B%E8%AF%95%20a.html") == "/var/data/测试 a.html"
        )

    with pytest.raises(ValueError, match="Unsupported URL scheme"):
        file_url_to_local_path("https://example.com/index.html")


def test_artifact_collector_handles_file_uri_and_case_insensitive_workspace(tmp_path: Path) -> None:
    ws = tmp_path / "WinWorkspace"
    (ws / "assets").mkdir(parents=True)
    img = ws / "assets" / "diagram.png"
    img.write_bytes(_TINY_PNG)

    uri = img.as_uri()
    if sys.platform == "win32":
        # 模拟盘符小写差异的 file:///c:/... 引用
        uri = uri[:8] + uri[8].lower() + uri[9:]

    artifacts = collect_run_artifacts_sync(
        assistant_text=f"架构图见 {uri}。",
        workspace_root=ws,
    )
    assert len(artifacts) == 1
    assert artifacts[0].path == "assets/diagram.png"
    assert artifacts[0].category == "image"
    assert artifacts[0].source == "text"


@pytest.mark.asyncio
async def test_stage_service_browser_url_accepts_file_uri_and_windows_drive_path(tmp_path: Path) -> None:
    ello_home = tmp_path / "ello_home"
    ello_home.mkdir()
    ws = tmp_path / "bound_project"
    ws.mkdir()
    html = ws / "preview.html"
    html.write_text("<html><body>OK</body></html>", encoding="utf-8")

    scratch = ensure_session_scratch_dir_sync(ello_home, "sess_win_url")
    scratch_html = scratch / "card.html"
    scratch_html.write_text("<html><body>Scratch</body></html>", encoding="utf-8")

    db = Database(ello_home)
    hub = RealtimeHub()
    pty = PtyManager()
    leases = WorkbenchLeaseManager(pty_manager=pty, realtime_hub=hub)
    visual = VisualScratchService(ello_home)
    stage = WorkbenchStageService(
        db=db,
        ello_home=ello_home,
        pty_manager=pty,
        realtime_hub=hub,
        lease_manager=leases,
        visual_scratch=visual,
    )
    try:
        # 1. 本地绝对路径（Windows 含 `C:\...` 盘符）不得被误判为非法 URL scheme
        uri_from_abs = stage._validate_browser_url_sync(  # pyright: ignore[reportPrivateUsage]
            str(html),
            worktree_id="wt_bound",
            wt_root=ws,
            scratch_dir=scratch,
        )
        assert uri_from_abs.startswith("file:///")

        # 2. 标准 file:/// URL（含 Windows 盘符大小写变换）合法放行
        raw_uri = html.as_uri()
        if sys.platform == "win32":
            raw_uri = raw_uri[:8] + raw_uri[8].swapcase() + raw_uri[9:]
        uri_from_file_url = stage._validate_browser_url_sync(  # pyright: ignore[reportPrivateUsage]
            raw_uri,
            worktree_id="wt_bound",
            wt_root=ws,
            scratch_dir=scratch,
        )
        html_real = await asyncio.to_thread(os.path.realpath, html)
        assert uri_from_file_url == Path(html_real).as_uri()

        # 3. ELLO_CHAT_SCRATCH_DIR 内 HTML 仍被 422 阻断
        with pytest.raises(WorkbenchError) as exc_info:
            stage._validate_browser_url_sync(  # pyright: ignore[reportPrivateUsage]
                scratch_html.as_uri(),
                worktree_id="wt_bound",
                wt_root=ws,
                scratch_dir=scratch,
            )
        assert exc_info.value.http_status == 422
    finally:
        await leases.close()
        await pty.close()
        await hub.close()


def test_read_confined_regular_file_binary_png_and_junction_escape_blocked(tmp_path: Path) -> None:
    """验证无 `dir_fd`（Windows）安全读取能无损读取含 0x1A 的 PNG 并阻断 Junction 逃逸与超限。"""
    root = tmp_path / "root_sandbox"
    (root / "nested").mkdir(parents=True)
    png_path = root / "nested" / "pixel.png"
    png_path.write_bytes(_TINY_PNG)

    raw, digest, resolved = read_confined_regular_file_sync(root, ("nested", "pixel.png"), max_bytes=1024)
    assert raw == _TINY_PNG
    assert len(digest) == 64
    assert os.path.normcase(str(resolved)) == os.path.normcase(os.path.realpath(png_path))

    # 超限立即抛 413
    with pytest.raises(VisualPayloadTooLargeError):
        read_confined_regular_file_sync(root, ("nested", "pixel.png"), max_bytes=8)

    # 目录符号链接 / Windows NTFS Directory Junction 逃逸必须返回 403
    outside = tmp_path / "outside_secret"
    outside.mkdir()
    (outside / "leak.png").write_bytes(_TINY_PNG)
    create_dir_link_or_junction(root / "linked_out", outside)
    with pytest.raises(WorkbenchPathForbiddenError):
        read_confined_regular_file_sync(root, ("linked_out", "leak.png"), max_bytes=1024)


@_WIN32_ONLY
def test_win32_job_object_kill_on_close_terminates_process_tree_and_grandchildren(tmp_path: Path) -> None:
    """Windows 实机验证 Job Object 原子清场：父进程拉起监听端口的孙进程，关闭/终止 Job 后全部清零。"""
    pid_port_file = tmp_path / "grandchild.txt"
    grandchild_code = (
        "import os, socket, time; "
        "s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); "
        "s.bind(('127.0.0.1', 0)); s.listen(1); "
        f"open(r'{pid_port_file}', 'w').write(f'{{os.getpid()}}:{{s.getsockname()[1]}}'); "
        "time.sleep(60)"
    )
    parent_code = (
        f"import subprocess, sys, time; subprocess.Popen([sys.executable, '-c', {grandchild_code!r}]); time.sleep(60)"
    )
    parent = subprocess.Popen(  # noqa: S603 — 测试夹具使用当前 Python 解释器拉起受控睡眠树
        [sys.executable, "-c", parent_code],
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    job = WindowsJobObject.create()
    assert job is not None
    grandchild_pid = -1
    try:
        assert job.assign_pid(parent.pid) is True
        deadline = time.monotonic() + 8.0
        while not pid_port_file.exists() or ":" not in pid_port_file.read_text(encoding="utf-8"):
            assert time.monotonic() < deadline, "Grandchild process did not start in time"
            time.sleep(0.05)

        gc_pid_str, port_str = pid_port_file.read_text(encoding="utf-8").strip().split(":", 1)
        grandchild_pid = int(gc_pid_str)
        port = int(port_str)
        assert psutil.pid_exists(parent.pid)
        assert psutil.pid_exists(grandchild_pid)
        assert _is_port_listening(port)

        # 通过 TerminateJobObject + close 原子回收父进程与孙进程
        assert job.terminate_and_close(exit_code=1) is True
        parent.wait(timeout=3.0)

        deadline = time.monotonic() + 3.0
        while (psutil.pid_exists(grandchild_pid) or _is_port_listening(port)) and time.monotonic() < deadline:
            time.sleep(0.05)

        assert not psutil.pid_exists(parent.pid)
        assert not psutil.pid_exists(grandchild_pid)
        assert not _is_port_listening(port)
    finally:
        job.close()
        for pid in (grandchild_pid, parent.pid):
            if pid > 1 and psutil.pid_exists(pid):
                with contextlib.suppress(psutil.Error):
                    psutil.Process(pid).kill()


@_WIN32_ONLY
@pytest.mark.asyncio
async def test_win32_lease_manager_4_level_reclaim_and_host_pid_protection(tmp_path: Path) -> None:
    """Windows 实机验证 4 级租约（run/session/acceptance/manual）Job Object 回收与宿主机 PID 保护。"""
    # 1. 严禁误杀宿主机自身 PID
    self_verdict = terminate_pgid_sync(terminal_id="term_self", pgid=os.getpid(), name="self-guard")
    assert self_verdict.stopped is False
    assert self_verdict.error is not None and "protected" in self_verdict.error.lower()

    ws = tmp_path / "lease_ws"
    ws.mkdir()
    fake_now = [1000.0]
    shell_path = resolve_shell_sync(None, None)
    sleep_args = build_shell_command_args(shell_path, f'& "{sys.executable}" -c "import time; time.sleep(60)"')

    async with PtyManager(config=PtyConfig()) as pty:
        mgr = WorkbenchLeaseManager(
            pty_manager=pty,
            acceptance_ttl_seconds=7200.0,
            sigterm_grace_seconds=0.25,
            sigkill_wait_seconds=1.0,
            monotonic=lambda: fake_now[0],
        )
        try:
            # run 级租约：reclaim_for_run 立即回收
            snap_run = await pty.create_terminal(
                "wt_l", worktree_path=ws, shell=shell_path, args=sleep_args, title="run-srv"
            )
            l_run = await mgr.create_or_reuse_lease(level="run", bot_id="bot_1", session_id="sess_1", run_id="run_1")
            await mgr.attach_terminal(l_run.lease_id, terminal_id=snap_run.id, pgid=snap_run.pid, name="run-srv")

            # acceptance 级租约：reclaim_for_run 不动，reclaim_for_item 回收
            snap_acc = await pty.create_terminal(
                "wt_l", worktree_path=ws, shell=shell_path, args=sleep_args, title="acc-srv"
            )
            l_acc = await mgr.create_or_reuse_lease(
                level="acceptance", bot_id="bot_1", session_id="sess_1", run_id="run_1", item_id="item_1"
            )
            await mgr.attach_terminal(l_acc.lease_id, terminal_id=snap_acc.id, pgid=snap_acc.pid, name="acc-srv")

            # acceptance TTL 租约：超过 2h 空闲后 reclaim_expired_acceptance 回收
            snap_ttl = await pty.create_terminal(
                "wt_l", worktree_path=ws, shell=shell_path, args=sleep_args, title="ttl-srv"
            )
            l_ttl = await mgr.create_or_reuse_lease(level="acceptance", bot_id="bot_1", session_id="sess_1")
            await mgr.attach_terminal(l_ttl.lease_id, terminal_id=snap_ttl.id, pgid=snap_ttl.pid, name="ttl-srv")

            # manual 级租约：session 关闭不回收，仅显式 cleanup 回收
            snap_man = await pty.create_terminal(
                "wt_l", worktree_path=ws, shell=shell_path, args=sleep_args, title="man-srv"
            )
            l_man = await mgr.create_or_reuse_lease(level="manual", bot_id="bot_1", session_id="sess_1")
            await mgr.attach_terminal(l_man.lease_id, terminal_id=snap_man.id, pgid=snap_man.pid, name="man-srv")

            rep_run = await mgr.reclaim_for_run("run_1")
            assert rep_run.stopped_count == 1 and rep_run.failed_count == 0
            assert not psutil.pid_exists(snap_run.pid)
            assert psutil.pid_exists(snap_acc.pid)

            rep_item = await mgr.reclaim_for_item("item_1")
            assert rep_item.stopped_count == 1 and rep_item.failed_count == 0
            assert not psutil.pid_exists(snap_acc.pid)

            fake_now[0] += 7300.0
            rep_ttl = await mgr.reclaim_expired_acceptance()
            assert rep_ttl.stopped_count == 1 and rep_ttl.failed_count == 0
            assert not psutil.pid_exists(snap_ttl.pid)

            # session 关闭保留 manual
            await mgr.reclaim_for_session("sess_1")
            assert psutil.pid_exists(snap_man.pid)

            rep_man = await mgr.reclaim_lease(l_man.lease_id, caller_bot_id="bot_1", caller_session_id="sess_1")
            assert rep_man.stopped_count == 1 and rep_man.failed_count == 0
            assert not psutil.pid_exists(snap_man.pid)
        finally:
            await mgr.close()
