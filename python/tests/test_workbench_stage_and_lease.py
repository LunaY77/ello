# pyright: strict
"""集成测试：`ello space` 全命令族、真实 HTTP 探活、失败 PGID 回滚、4 级租约清场与 403 Fail-Closed。"""

from __future__ import annotations

import asyncio
import json
import os
import shutil
import socket
import subprocess
import sys
from pathlib import Path
from typing import Any

import httpx
import psutil
import pytest
from typer.testing import CliRunner

from ello.assembly import AppRuntime, Paths, build_runtime
from ello.cli.agent_cli import bridge_transport_override
from ello.cli.serve import app as root_cli_app
from ello.core.settings import ElloConfig
from ello.services.bots.models import CreateBotInput
from ello.services.items import CreateWorkItemInput, UpdateWorkItemInput
from ello.services.realtime.session_bus import SessionEventType, SessionStreamEvent
from ello.services.sessions import SessionCreateRequest, SessionPatchRequest
from ello.services.workbench import (
    WorkbenchLeaseManager,
    ensure_session_scratch_dir_sync,
)
from ello.services.workspace.pty import build_shell_command_args, resolve_shell_sync
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


def _free_tcp_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _pgid_is_alive(pgid: int) -> bool:
    if sys.platform == "win32":
        return psutil.pid_exists(pgid)
    try:
        os.killpg(pgid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    except OSError:
        return False
    return True


_TEST_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url = "https://example.invalid/v1"
api_model = "flash-model"
"""


def _make_runtime(tmp_path: Path, token: str) -> tuple[Paths, AppRuntime]:
    home = tmp_path / "ello_home"
    home.mkdir(parents=True, exist_ok=True)
    cfg = home / "config.toml"
    cfg.write_text(_TEST_CONFIG, encoding="utf-8")
    cfg.chmod(0o600)
    paths = Paths(home)
    return paths, build_runtime(
        paths,
        config=ElloConfig.load(paths.config),
        api_token=token,
        allowed_browse_roots=(tmp_path,),
        configure_logs=False,
    )


@pytest.mark.asyncio
async def test_stage_real_http_server_sse_ack_and_run_lease_cleanup(tmp_path: Path) -> None:
    _paths, runtime = _make_runtime(tmp_path, "tok-stage-e2e")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="stage-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="Stage E2E")
        )
        issued = runtime.token_registry.issue(
            run_id="run_stage_1",
            session_id=session.id,
            bot_id=bot.id,
            harness="claude",
        )
        port = _free_tcp_port()
        cmd = f"{sys.executable} -m http.server {port} --bind 127.0.0.1"

        # 订阅会话 SSE 流，并在收到 workbench.command 时自动回调 record_ack
        received_commands: list[dict[str, Any]] = []
        sub = runtime.realtime_hub.session_bus.subscribe(session.id)

        async def _consume_sse() -> None:
            async for item in sub:
                if isinstance(item, SessionStreamEvent) and item.event == SessionEventType.WORKBENCH_COMMAND:
                    payload: dict[str, Any] = dict(item.payload)
                    received_commands.append(payload)
                    cmd_id = payload.get("command_id")
                    if isinstance(cmd_id, str):
                        runtime.modules.workbench_stage_service.record_ack(
                            command_id=cmd_id,
                            status="layout_applied",
                        )

        consumer_task = asyncio.create_task(_consume_sse())
        try:
            async with httpx.AsyncClient(
                transport=httpx.ASGITransport(app=runtime.internal_bridge_app),
                base_url="http://ello-bridge.local",
            ) as client:
                resp = await client.post(
                    "/internal/v1/workbench/stage",
                    headers={"Authorization": f"Bearer {issued.token}"},
                    json={
                        "cmd": cmd,
                        "name": "tmp-http",
                        "wait_port": port,
                        "wait_http": "/",
                        "url": f"http://127.0.0.1:{port}/",
                        "timeout": 15.0,
                        "lease": "run",
                    },
                )
                assert resp.status_code == 200, resp.text
                data = resp.json()
                assert data["ok"] is True
                assert data["pane"] == "secondary"
                assert data["url"] == f"http://127.0.0.1:{port}/"
                assert data["ack_status"] == "layout_applied"
                pgid = int(data["pgid"])
                lease_id = str(data["lease_id"])
                assert _pgid_is_alive(pgid)

                # 验证 SSE 下发了 terminal + browser 指令，且严禁出现已删除的 preview tab_kind 或 ello-preview://
                assert any(c.get("tab_kind") == "terminal" for c in received_commands)
                browser_cmds = [c for c in received_commands if c.get("tab_kind") == "browser"]
                assert len(browser_cmds) == 1
                assert browser_cmds[0]["url"] == f"http://127.0.0.1:{port}/"
                assert all(c.get("tab_kind") != "preview" for c in received_commands)
                assert all("ello-preview://" not in str(c.get("url", "")) for c in received_commands)

                # 验证 list 返回该租约
                list_resp = await client.get(
                    "/internal/v1/workbench/list",
                    headers={"Authorization": f"Bearer {issued.token}"},
                )
                assert list_resp.status_code == 200
                assert any(item["lease_id"] == lease_id for item in list_resp.json()["leases"])

            # 模拟 Run 结束触发 run 租约自动清场
            report = await runtime.modules.workbench_lease_manager.reclaim_for_run("run_stage_1")
            assert report.stopped_count == 1
            assert report.failed_count == 0
            assert port in report.released_ports
            assert not _pgid_is_alive(pgid)
            assert "已自动清场" in report.receipt_text

            # 核验清场系统回执已落盘到会话 .v4.jsonl
            records = await runtime.session_journal.read_active_records(session.id)
            notices = [rec for rec in records if getattr(rec, "kind", None) == "system.notice"]
            assert any(getattr(n.data, "code", None) == "workbench.lease_reclaimed" for n in notices)
        finally:
            sub.close()
            consumer_task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await consumer_task
    finally:
        await runtime.stop()


@pytest.mark.asyncio
async def test_stage_premature_crash_and_timeout_rollback_pgid(tmp_path: Path) -> None:
    _paths, runtime = _make_runtime(tmp_path, "tok-stage-rollback")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="rb-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="Rollback")
        )
        issued = runtime.token_registry.issue(run_id="run_rb_1", session_id=session.id, bot_id=bot.id)
        unused_port = _free_tcp_port()

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=runtime.internal_bridge_app),
            base_url="http://ello-bridge.local",
        ) as client:
            # 1. 进程提前崩溃：立即中断并返回尾部日志（<= 40 行）+ 回滚
            crash_resp = await client.post(
                "/internal/v1/workbench/stage",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={
                    "cmd": f"{sys.executable} -c \"print('BOOT_ERR_LINE_42'); import sys; sys.exit(7)\"",
                    "wait_port": unused_port,
                    "timeout": 10.0,
                },
            )
            assert crash_resp.status_code == 502
            crash_body = crash_resp.json()
            assert crash_body["error_code"] == "WORKBENCH_PROBE_FAILED"
            assert crash_body["details"]["rolled_back"] is True
            assert "BOOT_ERR_LINE_42" in str(crash_body["details"]["tail_output"])

            # 2. 进程存活但探活超时：自动回滚按 PGID 杀死进程，活跃租约归零
            timeout_resp = await client.post(
                "/internal/v1/workbench/terminal/run",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={
                    "cmd": f"{sys.executable} -c \"import time; print('SILENT_SLEEP', flush=True); time.sleep(60)\"",
                    "wait_port": unused_port,
                    "timeout": 0.6,
                },
            )
            assert timeout_resp.status_code == 502
            assert timeout_resp.json()["details"]["rolled_back"] is True
            assert runtime.modules.pty_manager.active_count == 0
    finally:
        await runtime.stop()


@pytest.mark.asyncio
async def test_acceptance_lease_item_close_and_ttl_and_session_archive_reclaim(tmp_path: Path) -> None:
    _paths, runtime = _make_runtime(tmp_path, "tok-leases")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="lease-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="Leases")
        )
        work_item = await runtime.modules.work_item_service.create_item(
            CreateWorkItemInput(owner_bot_id=bot.id, title="Acceptance check", done_means="Verified")
        )
        issued = runtime.token_registry.issue(run_id="run_l1", session_id=session.id, bot_id=bot.id)

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=runtime.internal_bridge_app),
            base_url="http://ello-bridge.local",
        ) as client:
            # 1. acceptance 租约绑定 WorkItem -> item done 自动清场
            r_acc = await client.post(
                "/internal/v1/workbench/terminal/run",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={
                    "cmd": f"{sys.executable} -c \"import time; print('ACC_READY', flush=True); time.sleep(60)\"",
                    "name": "acc-srv",
                    "wait_pattern": "ACC_READY",
                    "lease": "acceptance",
                    "item_id": work_item.id,
                    "timeout": 5.0,
                },
            )
            assert r_acc.status_code == 200
            acc_pgid = int(r_acc.json()["pgid"])
            assert _pgid_is_alive(acc_pgid)

            # run 结束不会回收 acceptance 租约
            await runtime.modules.workbench_lease_manager.reclaim_for_run("run_l1")
            assert _pgid_is_alive(acc_pgid)

            # WorkItem 结单 -> 立即回收 acceptance 租约 PGID
            await runtime.modules.work_item_service.update_item(
                work_item.id,
                UpdateWorkItemInput(expected_revision=work_item.revision, status="done"),
            )
            assert not _pgid_is_alive(acc_pgid)

            # 2. session 租约 -> session 归档自动清场
            r_sess = await client.post(
                "/internal/v1/workbench/terminal/run",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={
                    "cmd": f"{sys.executable} -c \"import time; print('SESS_READY', flush=True); time.sleep(60)\"",
                    "name": "sess-srv",
                    "wait_pattern": "SESS_READY",
                    "lease": "session",
                    "timeout": 5.0,
                },
            )
            assert r_sess.status_code == 200
            sess_pgid = int(r_sess.json()["pgid"])
            assert _pgid_is_alive(sess_pgid)

            # 验证 --reuse 复用同名运行终端而不新建进程
            r_reuse = await client.post(
                "/internal/v1/workbench/terminal/run",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={
                    "cmd": "echo ignored",
                    "name": "sess-srv",
                    "reuse": True,
                    "lease": "session",
                },
            )
            assert r_reuse.status_code == 200
            assert r_reuse.json()["reused"] is True
            assert r_reuse.json()["terminal_id"] == r_sess.json()["terminal_id"]

            await runtime.modules.session_manager.patch_session(
                session.id,
                SessionPatchRequest(expected_revision=session.revision, archived=True),
            )
            assert not _pgid_is_alive(sess_pgid)

        # 3. 独立测试 2h TTL 超时自动回收 acceptance 租约（注入单调时钟）
        fake_now = [1000.0]
        ttl_mgr = WorkbenchLeaseManager(
            pty_manager=runtime.modules.pty_manager,
            acceptance_ttl_seconds=7200.0,
            monotonic=lambda: fake_now[0],
        )
        ws_dir = tmp_path / "ttl_ws"
        ws_dir.mkdir()
        ttl_shell = resolve_shell_sync(None, None)
        ttl_args = build_shell_command_args(ttl_shell, f"{sys.executable} -c 'import time; time.sleep(60)'")
        snap = await runtime.modules.pty_manager.create_terminal(
            "wt_ttl",
            worktree_path=ws_dir,
            shell=ttl_shell,
            args=ttl_args,
            title="ttl-srv",
        )
        lease = await ttl_mgr.create_or_reuse_lease(
            level="acceptance",
            bot_id=bot.id,
            session_id=session.id,
        )
        await ttl_mgr.attach_terminal(lease.lease_id, terminal_id=snap.id, pgid=snap.pgid, name="ttl-srv")
        assert _pgid_is_alive(snap.pgid)
        fake_now[0] += 3600.0
        assert (await ttl_mgr.reclaim_expired_acceptance()).stopped_count == 0
        assert _pgid_is_alive(snap.pgid)
        fake_now[0] += 3700.0
        ttl_report = await ttl_mgr.reclaim_expired_acceptance()
        assert ttl_report.stopped_count == 1
        assert not _pgid_is_alive(snap.pgid)
    finally:
        await runtime.stop()


def _init_git_repo_sync(project_dir: Path) -> None:
    """在测试临时目录初始化一个真实 Git 仓库（用于 Worktree 注册集成测试）。"""
    git_bin = shutil.which("git") or "/usr/bin/git"
    project_dir.mkdir(parents=True, exist_ok=True)
    for args in (
        ("init", "-q"),
        ("config", "user.email", "test@ello.local"),
        ("config", "user.name", "Ello Test"),
    ):
        subprocess.run([git_bin, *args], cwd=project_dir, check=True)  # noqa: S603 — 测试夹具仅执行常量 git 参数
    (project_dir / "README.md").write_text("# Bound Repo\n", encoding="utf-8")
    for args in (("add", "README.md"), ("commit", "-q", "-m", "init")):
        subprocess.run([git_bin, *args], cwd=project_dir, check=True)  # noqa: S603 — 测试夹具仅执行常量 git 参数


@pytest.mark.asyncio
async def test_cross_bot_scope_forbidden_and_local_html_browser_open(tmp_path: Path) -> None:
    paths, runtime = _make_runtime(tmp_path, "tok-scope")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        # 注册真实项目与 Worktree（位于 ELLO_HOME 之外），用于验证 file:// 放行与 ELLO_HOME/scratch 422 拦截
        project_dir = tmp_path / "bound-project"
        await asyncio.to_thread(_init_git_repo_sync, project_dir)

        project = await runtime.modules.git_service.register_project(root_path=str(project_dir), name="bound-project")
        worktrees, _cursor, _has_more = await runtime.modules.git_service.list_worktrees(project.id)
        bound_wt = worktrees[0]
        bound_html = project_dir / "proto.html"
        bound_html.write_text("<html><body>Bound Worktree Proto</body></html>", encoding="utf-8")

        bot_a = await runtime.modules.bot_registry.create(CreateBotInput(name="bot-alpha", project_ids=(project.id,)))
        bot_b = await runtime.modules.bot_registry.create(CreateBotInput(name="bot-beta"))
        sess_a = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(
                bot_id=bot_a.id,
                session_kind="project",
                project_id=project.id,
                worktree_id=bound_wt.id,
                title="A",
            )
        )
        sess_b = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot_b.id, session_kind="project", title="B")
        )
        tok_a = runtime.token_registry.issue(
            run_id="run_a",
            session_id=sess_a.id,
            bot_id=bot_a.id,
            worktree_id=bound_wt.id,
        )
        tok_b = runtime.token_registry.issue(run_id="run_b", session_id=sess_b.id, bot_id=bot_b.id)

        scratch_a = ensure_session_scratch_dir_sync(paths.home, sess_a.id)
        scratch_html = scratch_a / "scratch-card.html"
        scratch_html.write_text("<html><body>Scratch Card</body></html>", encoding="utf-8")

        # 未绑定项目 Worktree 的 Bot B 默认落于 <ELLO_HOME>/bots/<bot>/workspace
        bot_b_ws = paths.home / "bots" / bot_b.id / "workspace"
        bot_b_ws.mkdir(parents=True, exist_ok=True)
        home_ws_html = bot_b_ws / "home-page.html"
        home_ws_html.write_text("<html><body>Bot Home Workspace</body></html>", encoding="utf-8")

        outside_dir = tmp_path / "outside_evil_dir"
        outside_dir.mkdir()
        outside_html = outside_dir / "evil.html"
        outside_html.write_text("<html>evil</html>", encoding="utf-8")
        if try_create_file_symlink(project_dir / "escape.html", outside_html):
            escape_probe = project_dir / "escape.html"
        else:
            create_dir_link_or_junction(project_dir / "escape_dir", outside_dir)
            escape_probe = project_dir / "escape_dir" / "evil.html"

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=runtime.internal_bridge_app),
            base_url="http://ello-bridge.local",
        ) as client:
            # 1. Bot A 启动一个 manual 租约
            r_start = await client.post(
                "/internal/v1/workbench/terminal/run",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={
                    "cmd": f"{sys.executable} -c 'import time; time.sleep(60)'",
                    "name": "a-srv",
                    "lease": "manual",
                },
            )
            assert r_start.status_code == 200
            lease_a = r_start.json()["lease_id"]

            # 2. Bot B 试图清理 Bot A 的租约 -> 严格 403 Fail-Closed
            r_cross = await client.post(
                "/internal/v1/workbench/cleanup",
                headers={"Authorization": f"Bearer {tok_b.token}"},
                json={"lease_id": lease_a},
            )
            assert r_cross.status_code == 403
            assert r_cross.json()["error_code"] == "WORKBENCH_SCOPE_FORBIDDEN"

            # 3. Bot B 试图显式传入 bot_id=bot_a -> 403
            r_spoof = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_b.token}"},
                json={"url": "http://127.0.0.1:5173", "bot_id": bot_a.id},
            )
            assert r_spoof.status_code == 403

            # 4. 绑定项目 Worktree 内（且在 ELLO_HOME 外）的 .html 合法打开为 file:// URL（tab_kind='browser'）
            r_local = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"url": str(bound_html), "split": "right"},
            )
            assert r_local.status_code == 200
            assert r_local.json()["tab_kind"] == "browser"
            assert r_local.json()["url"].startswith("file://")

            # 4b. 回归 P1-4：ELLO_CHAT_SCRATCH_DIR 内 .html 走 browser/open 或 file/open 返回 422 自纠错提示
            r_scratch_browser = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"url": str(scratch_html), "split": "right"},
            )
            assert r_scratch_browser.status_code == 422
            assert r_scratch_browser.json()["error_code"] == "WORKBENCH_LOCAL_BROWSER_PATH_UNSUPPORTED"
            assert "::ello-visual" in r_scratch_browser.json()["message"]

            r_scratch_file = await client.post(
                "/internal/v1/workbench/file/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"path": str(scratch_html)},
            )
            assert r_scratch_file.status_code == 422
            assert r_scratch_file.json()["error_code"] == "WORKBENCH_LOCAL_BROWSER_PATH_UNSUPPORTED"

            # 4c. 回归 P1-4：未绑定项目 Worktree 的 Bot Home Workspace（ELLO_HOME 下）返回 422 并提示 stage
            r_home_ws = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_b.token}"},
                json={"url": str(home_ws_html), "split": "right"},
            )
            assert r_home_ws.status_code == 422
            assert r_home_ws.json()["error_code"] == "WORKBENCH_LOCAL_BROWSER_PATH_UNSUPPORTED"
            assert "ello space stage" in r_home_ws.json()["message"]

            # 5. Symlink/Junction 逃逸本地 .html 被硬阻断 403
            r_esc = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"url": str(escape_probe), "split": "right"},
            )
            assert r_esc.status_code == 403

            # 6. 已废弃的 ello-preview:// 协议硬拒绝 422
            r_legacy = await client.post(
                "/internal/v1/workbench/browser/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"url": "ello-preview://local/tok/index.html"},
            )
            assert r_legacy.status_code == 422

            # 7. file open --line 强制 source 模式，真实绑定 Worktree .html 无行号路由至 browser(file://)
            r_fhtml = await client.post(
                "/internal/v1/workbench/file/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"path": str(bound_html)},
            )
            assert r_fhtml.status_code == 200
            assert r_fhtml.json()["tab_kind"] == "browser"
            assert r_fhtml.json()["url"].startswith("file://")

            r_fline = await client.post(
                "/internal/v1/workbench/file/open",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"path": str(bound_html), "line": 1},
            )
            assert r_fline.status_code == 200
            assert r_fline.json()["tab_kind"] == "file"
            assert r_fline.json()["view_mode"] == "source"
            assert r_fline.json()["line"] == 1

            # 8. Bot A 自己清理 manual 租约成功
            r_clean = await client.post(
                "/internal/v1/workbench/cleanup",
                headers={"Authorization": f"Bearer {tok_a.token}"},
                json={"lease_id": lease_a},
            )
            assert r_clean.status_code == 200
            assert r_clean.json()["report"]["stopped_count"] == 1
    finally:
        await runtime.stop()


def test_space_cli_commands_via_bridge_transport(monkeypatch: pytest.MonkeyPatch) -> None:
    calls: list[tuple[str, str, dict[str, Any]]] = []

    def _handler(request: httpx.Request) -> httpx.Response:
        body: dict[str, Any] = json.loads(request.content.decode("utf-8")) if request.content else {}
        calls.append((request.method, request.url.path, body))
        if request.url.path.endswith("/list"):
            return httpx.Response(
                200,
                json={"ok": True, "bot_id": "bot_1", "session_id": "sess_1", "leases": []},
            )
        if request.url.path.endswith("/browser/open"):
            return httpx.Response(
                200,
                json={
                    "ok": True,
                    "command_id": "cmd_1",
                    "url": body["url"],
                    "pane": "secondary",
                    "tab_kind": "browser",
                    "reuse_origin": True,
                    "ack_status": "no_subscriber",
                },
            )
        if request.url.path.endswith("/cleanup"):
            return httpx.Response(
                200,
                json={
                    "ok": True,
                    "report": {
                        "lease_ids": ["lease_1"],
                        "reason": "cli_cleanup_lease",
                        "stopped_count": 1,
                        "failed_count": 0,
                        "released_ports": [8123],
                        "verdicts": [],
                        "receipt_text": "",
                    },
                },
            )
        return httpx.Response(404, json={"error_code": "NOT_FOUND", "message": "not found"})

    monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:19999")
    monkeypatch.setenv("ELLO_RUN_TOKEN", "run-tok-cli-test")
    runner = CliRunner()

    with bridge_transport_override(httpx.MockTransport(_handler)):
        res_list = runner.invoke(root_cli_app, ["space", "list", "--json"])
        assert res_list.exit_code == 0, res_list.output
        assert json.loads(res_list.output)["ok"] is True

        res_open = runner.invoke(
            root_cli_app,
            ["space", "browser", "open", "http://127.0.0.1:5173", "--split", "right", "--json"],
        )
        assert res_open.exit_code == 0, res_open.output
        assert json.loads(res_open.output)["pane"] == "secondary"

        res_clean = runner.invoke(root_cli_app, ["space", "cleanup", "--lease", "lease_1", "--json"])
        assert res_clean.exit_code == 0, res_clean.output
        assert json.loads(res_clean.output)["report"]["stopped_count"] == 1

    assert [path for _, path, _ in calls] == [
        "/internal/v1/workbench/list",
        "/internal/v1/workbench/browser/open",
        "/internal/v1/workbench/cleanup",
    ]
