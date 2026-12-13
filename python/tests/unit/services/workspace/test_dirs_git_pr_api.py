# pyright: strict
"""FastAPI 路由 ASGI 测试：默认 Bearer 鉴权、JSON 安全 422、extra=forbid、乐观锁 409、幂等键、A9 与端到端流程。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
from fastapi import FastAPI
from starlette.routing import BaseRoute

from ello.api.errors import register_exception_handlers
from ello.api.v1 import fs as fs_api
from ello.api.v1 import projects as projects_api
from ello.api.v1 import worktrees as worktrees_api
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRepository
from ello.services.realtime import RealtimeHub
from ello.services.workspace._common import CommandResult, run_subprocess
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.git import GitService
from ello.services.workspace.pr import PrService
from tests.runtime_helpers import mount_test_runtime
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction


class _Clock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 1, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        current = self._now
        self._now = current + timedelta(seconds=1)
        return current


async def _git(cwd: Path, *args: str) -> None:
    env_extra = {
        "GIT_AUTHOR_NAME": "API Tester",
        "GIT_AUTHOR_EMAIL": "api@example.com",
        "GIT_COMMITTER_NAME": "API Tester",
        "GIT_COMMITTER_EMAIL": "api@example.com",
    }
    res = await run_subprocess(["git", *args], cwd=cwd, env_extra=env_extra)
    assert res.returncode == 0, f"git {args} failed: {res.stderr_text}"


_AUTH_BEARER = "test-bearer-value"


def _build_default_router_app(
    *,
    database: Database,
    browser: DirectoryBrowser,
    git_service: GitService,
    pr_service: PrService,
    bearer_value: str = _AUTH_BEARER,
    draining: bool = False,
) -> FastAPI:
    app = FastAPI()
    app.include_router(fs_api.router, prefix="/v1")
    app.include_router(projects_api.router, prefix="/v1")
    app.include_router(worktrees_api.router, prefix="/v1")
    register_exception_handlers(app)
    mount_test_runtime(
        app,
        token=bearer_value.encode("utf-8"),
        draining=draining,
        database=database,
        directory_browser=browser,
        git_service=git_service,
        pr_service=pr_service,
    )
    return app


def _route_paths(routes: Sequence[BaseRoute]) -> list[str]:
    paths: list[str] = []
    for route in routes:
        path = getattr(route, "path", None)
        if isinstance(path, str):
            paths.append(path)
    return paths


async def test_default_routers_enforce_bearer_auth_draining_and_a9_boundary(tmp_path: Path) -> None:
    db = Database(tmp_path / "home", clock=_Clock())
    await db.init()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path])
    git_svc = GitService(db, browser=browser, worktrees_base_dir=tmp_path / "wt")
    pr_svc = PrService(git_svc)
    app = _build_default_router_app(database=db, browser=browser, git_service=git_svc, pr_service=pr_svc)

    # A9 硬边界：绝不暴露 Open in Finder / VS Code 远程命令执行端点
    all_paths = _route_paths(app.routes)
    for forbidden in ("open-in", "open_in", "finder", "vscode"):
        assert all(forbidden not in p.lower() for p in all_paths)

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 无 Token -> 401
            assert (await client.get("/v1/fs/dirs", params={"path": str(tmp_path)})).status_code == 401
            assert (await client.get("/v1/projects")).status_code == 401
            assert (await client.get("/v1/worktrees/wt_missing")).status_code == 401

            # 错误 Token -> 401
            bad_hdr = {"Authorization": "Bearer wrong-token"}
            assert (await client.get("/v1/fs/dirs", params={"path": str(tmp_path)}, headers=bad_hdr)).status_code == 401

            # 正确 Token -> 200
            ok_hdr = {"Authorization": f"Bearer {_AUTH_BEARER}"}
            r_fs = await client.get("/v1/fs/dirs", params={"path": str(tmp_path)}, headers=ok_hdr)
            assert r_fs.status_code == 200
            assert (await client.get("/v1/projects", headers=ok_hdr)).status_code == 200

            # 停机排水模式（TestLifespan）：GET 放行 200，写请求返回 503 SERVER_DRAINING
            app.state.runtime.set_draining(True)
            assert (await client.get("/v1/projects", headers=ok_hdr)).status_code == 200
            r_post = await client.post("/v1/projects", json={"root_path": str(tmp_path)}, headers=ok_hdr)
            assert r_post.status_code == 503
            assert r_post.json()["error"]["code"] == "SERVER_DRAINING"

            # 停机排水模式（LifespanCoordinator.is_draining）：写请求返回 503 SERVER_DRAINING
            app.state.runtime.set_draining(False)
            lifespan = LifespanCoordinator(shutdown_grace_sec=1.0)
            await lifespan.shutdown()
            app.state.runtime.lifespan = lifespan
            assert (await client.get("/v1/projects", headers=ok_hdr)).status_code == 200
            r_drain = await client.post("/v1/projects", json={"root_path": str(tmp_path)}, headers=ok_hdr)
            assert r_drain.status_code == 503
            assert r_drain.json()["error"]["code"] == "SERVER_DRAINING"
    finally:
        await browser.aclose()
        await db.close()


async def test_asgi_validation_422_never_500_and_forbids_extra_fields(tmp_path: Path) -> None:
    db = Database(tmp_path / "home", clock=_Clock())
    await db.init()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path])
    git_svc = GitService(db, browser=browser, worktrees_base_dir=tmp_path / "wt")
    pr_svc = PrService(git_svc)
    app = _build_default_router_app(database=db, browser=browser, git_service=git_svc, pr_service=pr_svc)
    hdr = {"Authorization": f"Bearer {_AUTH_BEARER}"}

    try:
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 触发 @field_validator ValueError -> 必须是 JSON 安全的 422 VALIDATION_ERROR，绝不 500
            r1 = await client.post("/v1/projects", json={"root_path": "   "}, headers=hdr)
            assert r1.status_code == 422
            assert r1.json()["error"]["code"] == "VALIDATION_ERROR"

            r2 = await client.patch(
                "/v1/worktrees/wt_fake",
                json={"expected_revision": 1, "pr_url": "ftp://invalid.example.com/pr/1"},
                headers=hdr,
            )
            assert r2.status_code == 422
            assert r2.json()["error"]["code"] == "VALIDATION_ERROR"

            # 触发 @model_validator ValueError（notes 与 notes_md 冲突）-> 422
            r3 = await client.patch(
                "/v1/worktrees/wt_fake",
                json={"expected_revision": 1, "notes": "a", "notes_md": "b"},
                headers=hdr,
            )
            assert r3.status_code == 422
            assert r3.json()["error"]["code"] == "VALIDATION_ERROR"

            # extra="forbid" 拒绝只读字段
            r4 = await client.patch(
                "/v1/projects/proj_fake",
                json={"expected_revision": 1, "name": "ok", "created_at": "2026-01-01T00:00:00Z"},
                headers=hdr,
            )
            assert r4.status_code == 422

            r5 = await client.patch(
                "/v1/worktrees/wt_fake",
                json={"expected_revision": 1, "revision": 99},
                headers=hdr,
            )
            assert r5.status_code == 422
    finally:
        await browser.aclose()
        await db.close()


async def test_asgi_end_to_end_fs_projects_worktrees_git_and_prs(tmp_path: Path) -> None:
    db = Database(tmp_path / "home", clock=_Clock())
    await db.init()
    hub = RealtimeHub()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path], hub=hub)
    git_svc = GitService(db, browser=browser, hub=hub, worktrees_base_dir=tmp_path / "wt-pool")

    async def _gh_offline(
        argv: Sequence[str],
        *,
        cwd: str | Path | None = None,
        env_extra: Mapping[str, str] | None = None,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> CommandResult:
        _ = (argv, cwd, env_extra, stdin_data, timeout)
        return CommandResult(1, b"", b"not logged into any GitHub hosts")

    pr_svc = PrService(git_svc, runner=_gh_offline)
    app = _build_default_router_app(database=db, browser=browser, git_service=git_svc, pr_service=pr_svc)
    hdr = {"Authorization": f"Bearer {_AUTH_BEARER}"}

    try:
        bot = await BotRepository(db).create(name="api-bot")
        outside = tmp_path.parent / "outside-probe"
        outside.mkdir(parents=True, exist_ok=True)
        escape_link = tmp_path / "symlink-escape"
        create_dir_link_or_junction(escape_link, outside)

        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1. Symlink escape on GET /v1/fs/dirs -> 403
            r_esc = await client.get("/v1/fs/dirs", params={"path": str(escape_link)}, headers=hdr)
            assert r_esc.status_code == 403
            assert r_esc.json()["error"]["code"] == "PATH_ACCESS_DENIED"

            # 2. POST /v1/projects/init -> 201
            r_init = await client.post(
                "/v1/projects/init",
                json={
                    "parent_dir": str(tmp_path),
                    "name": "api-proj",
                    "default_branch": "main",
                    "create_gitignore": True,
                    "create_readme": True,
                },
                headers=hdr,
            )
            assert r_init.status_code == 201
            proj = r_init.json()["project"]
            pid = proj["id"]
            repo_dir = Path(proj["root_path"])
            await _git(repo_dir, "config", "user.name", "API Tester")
            await _git(repo_dir, "config", "user.email", "api@example.com")
            await _git(repo_dir, "add", ".")
            await _git(repo_dir, "commit", "-m", "chore: seed")

            # 3. PATCH /v1/projects/{pid} + 乐观锁 409
            r_patch = await client.patch(
                f"/v1/projects/{pid}",
                json={"expected_revision": 1, "name": "Renamed Project", "default_bot_id": bot.id},
                headers=hdr,
            )
            assert r_patch.status_code == 200
            assert r_patch.json()["revision"] == 2
            r_stale = await client.patch(
                f"/v1/projects/{pid}",
                json={"expected_revision": 1, "name": "Stale"},
                headers=hdr,
            )
            assert r_stale.status_code == 409
            assert r_stale.json()["error"]["code"] == "REVISION_CONFLICT"

            # 4. POST /v1/projects/{pid}/worktrees + Idempotency-Key 重放与冲突校验
            idem_hdr = {**hdr, "Idempotency-Key": "wt-idem-1"}
            r_wt1 = await client.post(
                f"/v1/projects/{pid}/worktrees",
                json={"branch": "feat/api-wt", "base_branch": "main", "display_name": "API WT"},
                headers=idem_hdr,
            )
            assert r_wt1.status_code == 201
            wid = r_wt1.json()["worktree"]["id"]

            r_wt_replay = await client.post(
                f"/v1/projects/{pid}/worktrees",
                json={"branch": "feat/api-wt", "base_branch": "main", "display_name": "API WT"},
                headers=idem_hdr,
            )
            assert r_wt_replay.status_code == 201
            assert r_wt_replay.json()["worktree"]["id"] == wid

            r_wt_conflict = await client.post(
                f"/v1/projects/{pid}/worktrees",
                json={"branch": "feat/other", "base_branch": "main"},
                headers=idem_hdr,
            )
            assert r_wt_conflict.status_code == 409
            assert r_wt_conflict.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"

            # 5. Git Status / Diff / Stage / Commit (AI Co-Author stripped) / Checkpoint / Restore
            wt_dir = Path(r_wt1.json()["worktree"]["path"])
            (wt_dir / "main.py").write_text("print('hello')\n", encoding="utf-8")
            (wt_dir / "test_main.py").write_text("assert True\n", encoding="utf-8")

            r_status = await client.get(f"/v1/worktrees/{wid}/git/status", headers=hdr)
            assert r_status.status_code == 200
            assert set(r_status.json()["untracked"]) == {"main.py", "test_main.py"}

            r_diff = await client.get(
                f"/v1/worktrees/{wid}/git/diff",
                params={"scope": "uncommitted", "exclude_tests": "true", "include_hunks": "true"},
                headers=hdr,
            )
            assert r_diff.status_code == 200
            assert [f["path"] for f in r_diff.json()["files"]] == ["main.py"]
            assert r_diff.json()["excluded_test_files"] == 1

            assert (
                await client.post(f"/v1/worktrees/{wid}/git/stage", json={"all_files": True}, headers=hdr)
            ).status_code == 200
            r_commit = await client.post(
                f"/v1/worktrees/{wid}/git/commit",
                json={"message": "feat: api commit\n\nCo-Authored-By: Claude <noreply@anthropic.com>"},
                headers=hdr,
            )
            assert r_commit.status_code == 200
            assert r_commit.json()["stripped_coauthors_count"] == 1
            assert "Claude" not in r_commit.json()["message"]

            (wt_dir / "main.py").write_text("print('before cp')\n", encoding="utf-8")
            r_cp = await client.post(f"/v1/worktrees/{wid}/git/checkpoints", headers=hdr)
            assert r_cp.status_code == 201
            cp_ref = r_cp.json()["checkpoint_ref"]

            (wt_dir / "main.py").write_text("print('mutated')\n", encoding="utf-8")
            r_restore = await client.post(
                f"/v1/worktrees/{wid}/git/restore",
                json={"checkpoint_ref": cp_ref},
                headers=hdr,
            )
            assert r_restore.status_code == 200
            assert (wt_dir / "main.py").read_text(encoding="utf-8") == "print('before cp')\n"

            # 6. GET /v1/worktrees/{wid}/prs 优雅降级（无远端 -> unsupported_provider，永不 500）
            r_prs = await client.get(f"/v1/worktrees/{wid}/prs", headers=hdr)
            assert r_prs.status_code == 200
            assert r_prs.json()["available"] is False
            assert r_prs.json()["reason"] == "unsupported_provider"
            assert r_prs.json()["items"] == []

            # 7. Handover + Sleep + Dirty Delete Guard + Force Delete
            r_ho = await client.post(
                f"/v1/worktrees/{wid}/handover",
                json={"target_bot_id": bot.id},
                headers=hdr,
            )
            assert r_ho.status_code == 200
            assert r_ho.json()["worktree"]["owner_bot_id"] == bot.id

            r_sleep = await client.post(f"/v1/worktrees/{wid}/sleep", headers=hdr)
            assert r_sleep.status_code == 200
            assert r_sleep.json()["sleep_state"] == "sleeping"

            r_del_dirty = await client.delete(f"/v1/worktrees/{wid}", headers=hdr)
            assert r_del_dirty.status_code == 409
            assert r_del_dirty.json()["error"]["code"] == "WORKTREE_DIRTY"

            r_del_force = await client.delete(f"/v1/worktrees/{wid}", params={"force": "true"}, headers=hdr)
            assert r_del_force.status_code == 204

            # 8. POST /v1/projects/clone (202 Accepted) -> wait & inspect GET /clone/{job_id}
            bare = tmp_path / "bare-origin.git"
            await _git(tmp_path, "clone", "--bare", str(repo_dir), str(bare))
            r_clone = await client.post(
                "/v1/projects/clone",
                json={"git_url": str(bare), "parent_dir": str(tmp_path), "name": "cloned-api-proj"},
                headers=hdr,
            )
            assert r_clone.status_code == 202
            job_id = r_clone.json()["job_id"]
            done_job = await browser.wait_clone_job(job_id, timeout=15.0)
            assert done_job.status == "completed"
            assert done_job.project_id is not None

            r_job = await client.get(f"/v1/projects/clone/{job_id}", headers=hdr)
            assert r_job.status_code == 200
            assert r_job.json()["status"] == "completed"

            # 9. GET /v1/projects 游标分页
            r_page1 = await client.get("/v1/projects", params={"limit": 1}, headers=hdr)
            assert r_page1.status_code == 200
            body1 = r_page1.json()
            assert len(body1["items"]) == 1
            assert body1["has_more"] is True
            assert body1["next_cursor"] is not None

            r_page2 = await client.get(
                "/v1/projects",
                params={"limit": 1, "cursor": body1["next_cursor"]},
                headers=hdr,
            )
            assert r_page2.status_code == 200
            assert len(r_page2.json()["items"]) == 1
            assert r_page2.json()["items"][0]["id"] != body1["items"][0]["id"]

            # 10. DELETE /v1/projects/{pid} -> 204（保留磁盘仓库）
            assert (await client.delete(f"/v1/projects/{pid}", headers=hdr)).status_code == 204
            assert (repo_dir / "README.md").is_file()
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()
