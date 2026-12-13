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
from ello.services.workbench.stage_service import (
    _resolve_confined_path_sync,  # pyright: ignore[reportPrivateUsage]
)
from ello.services.workbench.visual_scratch import (
    file_url_to_local_path,
    is_path_within_root_normcase,
    read_visual_image_sync,
    relative_parts_under_root_normcase,
    snapshot_dir_mtimes_sync,
)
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
        # B1: 严格单次解码，%2520 不得被双重解码为空格
        assert file_url_to_local_path("file:///C:/Users/demo/a%2520b.png") == r"C:\Users\demo\a%20b.png"
        # 容错双斜杠盘符写法（同样严格单次解码）
        assert file_url_to_local_path("file://C:/Users/demo/a%2520b.png") == r"C:\Users\demo\a%20b.png"
        # 默认拒绝非本地主机
        with pytest.raises(ValueError, match="Non-local file:// host"):
            file_url_to_local_path("file://fileserver/share/report.html")
        # 显式允许 UNC 时合法主机正常转换，但畸形 `file://server/C:/...` 必须拒绝，严禁拼出 `\\serverC:\...`
        assert (
            file_url_to_local_path("file://fileserver/share/report.html", allow_remote_host=True)
            == r"\\fileserver\share\report.html"
        )
        with pytest.raises(ValueError, match="Malformed file:// URL"):
            file_url_to_local_path("file://server/C:/Users/demo/leak.png", allow_remote_host=True)
        with pytest.raises(ValueError, match="Malformed file:// URL"):
            file_url_to_local_path("file://server/C%3A/Windows/win.ini", allow_remote_host=True)
        with pytest.raises(ValueError, match="Malformed file:// URL"):
            file_url_to_local_path("file://server/share/leak.png:ads", allow_remote_host=True)
    else:
        assert file_url_to_local_path("file:///var/data/demo/page.html") == "/var/data/demo/page.html"
        assert file_url_to_local_path("file:///var/data/a%2520b.png") == "/var/data/a%20b.png"
        assert (
            file_url_to_local_path("file://localhost/var/data/%E6%B5%8B%E8%AF%95%20a.html") == "/var/data/测试 a.html"
        )
        with pytest.raises(ValueError, match="Non-local file:// host"):
            file_url_to_local_path("file://fileserver/share/report.html")
        with pytest.raises(ValueError, match="Malformed file:// URL"):
            file_url_to_local_path("file://server/C:/Users/demo/leak.png", allow_remote_host=True)
        with pytest.raises(ValueError, match="Malformed file:// URL"):
            file_url_to_local_path("file://server/C%3A/Windows/win.ini", allow_remote_host=True)

    with pytest.raises(ValueError, match="Unsupported URL scheme"):
        file_url_to_local_path("https://example.com/index.html")


def test_b1_visual_image_single_decode_and_remote_file_url_blocked(tmp_path: Path) -> None:
    """B1 回归：验证本地图片 `file://` URL 严格单次解码，且拒绝非本地主机与畸形 UNC 拼接。"""
    root = tmp_path / "img_root"
    root.mkdir()
    literal_pct = root / "a%20b.png"
    spaced = root / "a b.png"
    literal_pct.write_bytes(_TINY_PNG)
    # 写入不同字节的合法 GIF 以区分命中文件
    spaced.write_bytes(b"GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,")

    # a%2520b.png 经单次解码应精准命中 `a%20b.png`（PNG），绝非 `a b.png`（GIF）
    res = read_visual_image_sync(literal_pct.as_uri(), (root,))
    assert res.media_type == "image/png"
    assert res.resolved_path.name == "a%20b.png"

    for bad_url in (
        "file://evilhost/share/leak.png",
        "file://server/C:/Users/demo/leak.png",
    ):
        with pytest.raises(WorkbenchPathForbiddenError):
            read_visual_image_sync(bad_url, (root,))
        with pytest.raises(WorkbenchPathForbiddenError):
            _resolve_confined_path_sync(bad_url, (root,))


def test_b2_snapshot_dir_mtimes_blocks_outward_and_cyclic_junctions(tmp_path: Path) -> None:
    """B2 回归：验证 `snapshot_dir_mtimes_sync` 跳过外指 NTFS Junction/软链且对成环 Junction 零死循环。"""
    root = tmp_path / "scratch_root"
    sub = root / "sub"
    sub.mkdir(parents=True)
    (root / "ok.html").write_text("<html>ok</html>", encoding="utf-8")
    (sub / "nested.html").write_text("<html>nested</html>", encoding="utf-8")

    outside = tmp_path / "outside_dir"
    outside.mkdir()
    (outside / "secret.html").write_text("<html>secret</html>", encoding="utf-8")

    create_dir_link_or_junction(root / "escape_junc", outside)
    create_dir_link_or_junction(sub / "loop_to_root", root)

    mtimes = snapshot_dir_mtimes_sync(root)
    assert set(mtimes.keys()) == {"ok.html", "sub/nested.html"}


def test_b2_relative_probe_blocks_outward_and_dangling_junction_across_roots(tmp_path: Path) -> None:
    """B2 回归：多根目录探测遇到 NTFS Junction（含悬空 Junction）必须命中并报 403，绝不静默跳过。"""
    scratch = tmp_path / "scratch"
    workspace = tmp_path / "workspace"
    (workspace / "assets").mkdir(parents=True)
    (workspace / "assets" / "pic.png").write_bytes(_TINY_PNG)
    scratch.mkdir()

    outside = tmp_path / "outside_assets"
    outside.mkdir()
    (outside / "pic.png").write_bytes(_TINY_PNG)
    create_dir_link_or_junction(scratch / "assets", outside)

    with pytest.raises(WorkbenchPathForbiddenError):
        read_visual_image_sync("assets/pic.png", (scratch, workspace))
    with pytest.raises(WorkbenchPathForbiddenError):
        _resolve_confined_path_sync("assets/pic.png", (scratch, workspace))

    # 删除外部目标形成悬空 Junction，同样必须报 403 而非穿透回落到 workspace
    (outside / "pic.png").unlink()
    outside.rmdir()
    with pytest.raises(WorkbenchPathForbiddenError):
        read_visual_image_sync("assets/pic.png", (scratch, workspace))
    with pytest.raises(WorkbenchPathForbiddenError):
        _resolve_confined_path_sync("assets/pic.png", (scratch, workspace))


def test_b4_workbench_blocks_drive_relative_root_relative_ads_and_handles_extended_prefix(tmp_path: Path) -> None:
    """B4 回归：封堵驱动器相对路径、根相对路径、NTFS ADS 与绝对 `..` 折叠，并正确剥离 `\\\\?\\` 扩展前缀。"""
    root = tmp_path / "b4_root"
    root.mkdir()
    ok_png = root / "ok.png"
    ok_png.write_bytes(_TINY_PNG)
    ok_html = root / "index.html"
    ok_html.write_text("<html>ok</html>", encoding="utf-8")

    # 1. `\\?\` 扩展前缀规整与包含判定
    root_real = Path(os.path.realpath(root))
    ok_real = Path(os.path.realpath(ok_png))
    if sys.platform == "win32":
        ext_ok = Path(f"\\\\?\\{ok_real}")
        assert is_path_within_root_normcase(root_real, ext_ok)
        assert relative_parts_under_root_normcase(ext_ok, root_real) == ("ok.png",)
        img = read_visual_image_sync(str(ext_ok), (root,))
        assert img.media_type == "image/png"
        _, resolved_html = _resolve_confined_path_sync(
            f"\\\\?\\{os.path.realpath(ok_html)}",
            (root,),
            require_html=True,
        )
        assert os.path.normcase(str(resolved_html)) == os.path.normcase(os.path.realpath(ok_html))

    # 2. 驱动器相对路径、无盘符根相对路径、NTFS ADS（无论文件是否存在均统一 403，消除 403/404 Oracle）
    forbidden_inputs = [
        "C:ok.png",
        "E:README.md",
        "ok.png:stream",
        "ok.png::$DATA",
        "nonexistent.png::$DATA",
        f"{ok_real}:hidden",
        f"{ok_real}::$DATA",
        f"{root_real}{os.sep}sub{os.sep}..{os.sep}ok.png",
    ]
    if os.name == "nt":
        forbidden_inputs.extend(["/sub/ok.png", r"\sub\ok.png", "/nonexistent.png"])

    for bad in forbidden_inputs:
        with pytest.raises(WorkbenchPathForbiddenError):
            read_visual_image_sync(bad, (root,))
        with pytest.raises(WorkbenchPathForbiddenError):
            _resolve_confined_path_sync(bad, (root,))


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


@_WIN32_ONLY
@pytest.mark.asyncio
async def test_r2_win32_concurrent_attach_terminal_and_close_without_kill_preserve_live_process() -> None:
    """R2-1 回归（Windows 实机）：`close_without_kill()` 与并发 `attach_terminal` 绝不误杀存活进程。"""
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-c",
        "import time; time.sleep(60)",
        stdin=asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
    )
    job_primary = WindowsJobObject.create()
    job_dup = WindowsJobObject.create()
    assert job_primary is not None and job_dup is not None
    try:
        # 1. 同一存活 PID 挂载两个 Job Object，重复句柄调用 close_without_kill() 绝不杀死存活进程
        assert job_primary.assign_pid(proc.pid) is True
        assert job_dup.assign_pid(proc.pid) is True
        job_dup.close_without_kill()
        await asyncio.sleep(0.15)
        assert proc.returncode is None and psutil.pid_exists(proc.pid)

        # 2. asyncio.gather 并发多次 attach_terminal 绑定同一存活 PID，不得误杀存活进程
        mgr = WorkbenchLeaseManager(sigterm_grace_seconds=0.25, sigkill_wait_seconds=1.0)
        try:
            lease = await mgr.create_or_reuse_lease(level="manual", bot_id="bot_r2", session_id="sess_r2")
            await asyncio.gather(
                *(
                    mgr.attach_terminal(
                        lease.lease_id,
                        terminal_id="term_r2_shared",
                        pgid=proc.pid,
                        name="concurrent-srv",
                        ports=(31000 + idx,),
                    )
                    for idx in range(8)
                )
            )
            await asyncio.sleep(0.2)
            assert proc.returncode is None and psutil.pid_exists(proc.pid)

            # 即使手动向已绑定 Job 的终端重复提交新 Job，也应通过 close_without_kill() 释放且不杀进程
            extra_job = WindowsJobObject.create()
            assert extra_job is not None
            assert extra_job.assign_pid(proc.pid) is True
            mgr._commit_bound_win_job_locked(  # pyright: ignore[reportPrivateUsage]
                lease_id=lease.lease_id,
                terminal_id="term_r2_shared",
                existing_job=None,
                bound_job=extra_job,
            )
            await asyncio.sleep(0.15)
            assert proc.returncode is None and psutil.pid_exists(proc.pid)

            # 正常回收租约时干净终止存活进程
            rep = await mgr.reclaim_lease(lease.lease_id, caller_bot_id="bot_r2", caller_session_id="sess_r2")
            assert rep.stopped_count == 1 and rep.failed_count == 0
            assert not psutil.pid_exists(proc.pid)
        finally:
            await mgr.close()
    finally:
        job_dup.close_without_kill()
        job_primary.close_without_kill()
        if psutil.pid_exists(proc.pid):
            with contextlib.suppress(psutil.Error):
                psutil.Process(proc.pid).kill()
            with contextlib.suppress(TimeoutError, OSError):
                await asyncio.wait_for(proc.wait(), timeout=3.0)
