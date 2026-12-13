"""`CodeCommentService` CRUD/同构 `anchor`/原子 `batch-send` 及工作区与批注 FastAPI ASGI 契约测试。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime
from pathlib import Path

import httpx
import pytest
from fastapi import FastAPI

from ello.api.errors import register_exception_handlers
from ello.api.v1.comments import router as default_comments_router
from ello.api.v1.workspace_files import router as default_workspace_files_router
from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.lifespan import LifespanCoordinator, ShutdownPhase
from ello.core.uris import ProjectFileUri, parse_ello_uri
from ello.services.bots import BotRepository
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from ello.services.sessions import SessionRepository
from ello.services.workspace.comments import (
    BatchSendCodeCommentsInput,
    CodeCommentService,
    CreateCodeCommentInput,
    InvalidCodeCommentError,
    UpdateCodeCommentInput,
)
from ello.services.workspace.files import FileService
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello.services.workspace.search import SearchService
from tests.runtime_helpers import mount_test_runtime
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)

_BEARER_VALUE = "test-bearer-value-w2"


class _FixedClock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 1, 12, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


async def _seed_entities(tmp_path: Path) -> tuple[Database, Path, str, str, str]:
    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "src").mkdir()
    (repo / "src" / "main.py").write_text("def greet():\n    return 'hi'\n", encoding="utf-8")

    db = Database(tmp_path / "home", _FixedClock())
    await db.init()

    bot = await BotRepository(db).create(name="reviewer")
    project = await ProjectRepository(db).create(name="ello-demo", root_path=str(repo), default_bot_id=bot.id)
    worktree = await WorktreeRepository(db).create(
        project_id=project.id,
        path=str(repo),
        branch="main",
        is_primary=True,
    )
    session = await SessionRepository(db).create(
        session_kind="project",
        bot_id=bot.id,
        project_id=project.id,
        worktree_id=worktree.id,
        harness_id="native",
        title="Code review",
    )
    return db, repo, project.id, worktree.id, session.id


async def test_code_comment_crud_isomorphic_anchor_and_concurrent_batch_send(tmp_path: Path) -> None:
    db, repo, project_id, worktree_id, session_id = await _seed_entities(tmp_path)
    hub = RealtimeHub()
    service = CodeCommentService(db, realtime_hub=hub)

    try:
        async with hub.subscribe_global() as sub:
            c1 = await service.create_comment(
                CreateCodeCommentInput(
                    session_id=session_id,
                    worktree_id=worktree_id,
                    file_path="src/main.py",
                    commit_sha="abc1234",
                    start_line=1,
                    end_line=2,
                    side="new",
                    body="Add return type annotation",
                )
            )
            assert c1.project_id == project_id
            assert c1.status == "open"
            assert c1.revision == 1
            assert c1.anchor.kind == "code_line"
            assert c1.anchor.uri == f"ello://projects/{project_id}/files/src/main.py#L1-L2"
            parsed = parse_ello_uri(c1.anchor.uri)
            assert isinstance(parsed, ProjectFileUri)
            assert parsed.project_id == project_id
            assert parsed.path == "src/main.py"
            assert parsed.start_line == 1
            assert parsed.end_line == 2

            c2 = await service.create_comment(
                CreateCodeCommentInput(
                    session_id=session_id,
                    worktree_id=worktree_id,
                    file_path="src/main.py",
                    start_line=2,
                    end_line=2,
                    side="file",
                    body="Return greeting constant",
                )
            )
            assert c2.anchor.uri == f"ello://projects/{project_id}/files/src/main.py#L2-L2"

            # 分页游标遍历
            page1 = await service.list_comments(session_id=session_id, limit=1)
            assert len(page1.items) == 1
            assert page1.has_more is True
            assert page1.next_cursor is not None
            page2 = await service.list_comments(session_id=session_id, cursor=page1.next_cursor, limit=1)
            assert len(page2.items) == 1
            assert page2.has_more is False
            assert {page1.items[0].id, page2.items[0].id} == {c1.id, c2.id}

            # 更新并校验 revision
            c1_updated = await service.update_comment(
                c1.id,
                UpdateCodeCommentInput(expected_revision=1, body="Add strict return type"),
            )
            assert c1_updated.revision == 2
            assert c1_updated.body == "Add strict return type"

            # 清空前三条 created/created/updated 事件，专注验证 batch-send 并发原子性与 SSE Delta
            for _ in range(3):
                ev = await asyncio.wait_for(sub.next_item(), timeout=1.0)
                assert isinstance(ev, GlobalDeltaEvent)

            # batch-send 全有或全无原子性：包含不存在 ID 时整个批次拒绝且原 open 批注保持 open
            with pytest.raises(ResourceNotFoundError):
                await service.batch_send_comments(BatchSendCodeCommentsInput(comment_ids=[c1.id, "cmt_missing"]))
            assert (await service.get_comment(c1.id)).status == "open"

            # 跨会话校验失败时同样拒绝且不修改状态
            with pytest.raises(InvalidCodeCommentError):
                await service.batch_send_comments(
                    BatchSendCodeCommentsInput(comment_ids=[c1.id], session_id="sess_other")
                )
            assert (await service.get_comment(c1.id)).status == "open"

            # 并发双发 batch-send：严格 1 次更新 2 条，另 1 次全部 skipped
            batch_results = await asyncio.gather(
                service.batch_send_comments(BatchSendCodeCommentsInput(comment_ids=[c1.id, c2.id])),
                service.batch_send_comments(BatchSendCodeCommentsInput(comment_ids=[c1.id, c2.id])),
            )
            updated_counts = sorted(res.updated_count for res in batch_results)
            assert updated_counts == [0, 2]
            winner = next(res for res in batch_results if res.updated_count == 2)
            assert winner.sent_ids == [c1.id, c2.id]
            assert winner.skipped_ids == []
            assert all(item.status == "sent" for item in winner.items)

            # Global SSE 仅收到 2 条 batch_sent Delta（无重复广播）
            sse_ev1 = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            sse_second = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            assert isinstance(sse_ev1, GlobalDeltaEvent)
            assert isinstance(sse_second, GlobalDeltaEvent)
            assert {sse_ev1.entity_id, sse_second.entity_id} == {c1.id, c2.id}
            assert sse_ev1.payload["status"] == "sent"
            assert sse_ev1.payload["batch_sent"] is True

            # 删除批注
            await service.delete_comment(c2.id)
            del_ev = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            assert isinstance(del_ev, GlobalDeltaEvent)
            assert del_ev.op == "deleted"
            assert del_ev.entity_id == c2.id

        # 逃逸软链路径不可创建批注（无文件软链权限的 Windows 回退为目录联接实测）
        outside_dir = tmp_path / "outside_dir"
        outside_dir.mkdir()
        outside = outside_dir / "outside.txt"
        outside.write_text("nope", encoding="utf-8")
        if try_create_file_symlink(repo / "escape.py", outside):
            escaped_rel = "escape.py"
        else:
            create_dir_link_or_junction(repo / "escape_dir", outside_dir)
            escaped_rel = "escape_dir/outside.txt"
        with pytest.raises(Exception) as exc_info:
            await service.create_comment(
                CreateCodeCommentInput(
                    session_id=session_id,
                    worktree_id=worktree_id,
                    file_path=escaped_rel,
                    start_line=1,
                    end_line=1,
                    body="Should fail",
                )
            )
        assert getattr(exc_info.value, "http_status", None) == 403
    finally:
        await hub.close()
        await db.close()


async def test_asgi_default_routers_auth_draining_422_and_workspace_comment_flows(tmp_path: Path) -> None:
    db, repo, project_id, worktree_id, session_id = await _seed_entities(tmp_path)
    (repo / "oversized.bin").write_bytes(b"x" * (2 * 1024 * 1024 + 64))
    hub = RealtimeHub()

    # 1. 测试默认模块导出 router 必须强制鉴权（fail-closed）
    app = FastAPI()
    register_exception_handlers(app)
    runtime = mount_test_runtime(
        app,
        token=_BEARER_VALUE.encode("utf-8"),
        database=db,
        realtime_hub=hub,
        file_service=FileService(db),
        search_service=SearchService(db),
        code_comment_service=CodeCommentService(db, realtime_hub=hub),
    )
    app.include_router(default_workspace_files_router, prefix="/v1")
    app.include_router(default_comments_router, prefix="/v1")

    headers = {"Authorization": f"Bearer {_BEARER_VALUE}"}

    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
            base_url="http://testserver",
        ) as client:
            # 无 Token 与错误 Token 均返回 401
            assert (await client.get(f"/v1/worktrees/{worktree_id}/tree")).status_code == 401
            assert (
                await client.get(
                    f"/v1/worktrees/{worktree_id}/tree",
                    headers={"Authorization": "Bearer wrong-token"},
                )
            ).status_code == 401
            assert (await client.get("/v1/code-comments")).status_code == 401

            # 正常读取目录树、文件内容、检索与强 ETag 写回
            tree_res = await client.get(f"/v1/worktrees/{worktree_id}/tree?depth=2", headers=headers)
            assert tree_res.status_code == 200
            assert tree_res.json()["worktree_id"] == worktree_id

            read_res = await client.get(
                f"/v1/worktrees/{worktree_id}/files/content",
                params={"path": "src/main.py"},
                headers=headers,
            )
            assert read_res.status_code == 200
            etag = read_res.json()["etag"]
            assert len(etag) == 16
            assert read_res.json()["language"] == "python"

            # PUT 缺少 expected_etag 或含 extra 字段返回 422（不返回 500）
            missing_etag = await client.put(
                f"/v1/worktrees/{worktree_id}/files/content",
                json={"path": "src/main.py", "content": "x"},
                headers=headers,
            )
            assert missing_etag.status_code == 422
            assert missing_etag.json()["error"]["code"] == "VALIDATION_ERROR"

            # 空白 path 触发 @field_validator ValueError，经 jsonable_encoder 干净返回 422 而非 500
            blank_path = await client.put(
                f"/v1/worktrees/{worktree_id}/files/content",
                json={"path": "   ", "content": "x", "expected_etag": etag},
                headers=headers,
            )
            assert blank_path.status_code == 422
            assert blank_path.json()["error"]["code"] == "VALIDATION_ERROR"

            # 路径逃逸返回 403 HARD_BLOCKED_L3
            escape_res = await client.get(
                f"/v1/worktrees/{worktree_id}/files/content",
                params={"path": "../outside.txt"},
                headers=headers,
            )
            assert escape_res.status_code == 403
            assert escape_res.json()["error"]["code"] == "HARD_BLOCKED_L3"

            # 错误 ETag 返回 409 ETAG_CONFLICT，正确 ETag 返回 200
            conflict_res = await client.put(
                f"/v1/worktrees/{worktree_id}/files/content",
                json={"path": "src/main.py", "content": "new\n", "expected_etag": "0000000000000000"},
                headers=headers,
            )
            assert conflict_res.status_code == 409
            assert conflict_res.json()["error"]["code"] == "ETAG_CONFLICT"

            # 超 2MB 文件读取返回 413 FILE_TOO_LARGE
            too_big_res = await client.get(
                f"/v1/worktrees/{worktree_id}/files/content",
                params={"path": "oversized.bin"},
                headers=headers,
            )
            assert too_big_res.status_code == 413
            assert too_big_res.json()["error"]["code"] == "FILE_TOO_LARGE"

            write_res = await client.put(
                f"/v1/worktrees/{worktree_id}/files/content",
                json={
                    "path": "src/main.py",
                    "content": "def greet() -> str:\n    return 'hello'\n",
                    "expected_etag": etag,
                },
                headers=headers,
            )
            assert write_res.status_code == 200
            assert write_res.json()["etag"] != etag

            # 搜索接口
            search_res = await client.get(
                f"/v1/worktrees/{worktree_id}/search",
                params={"mode": "contents", "q": "greet", "whole_word": "true"},
                headers=headers,
            )
            assert search_res.status_code == 200
            assert len(search_res.json()["items"]) == 1

            # 代码批注 422 校验（空白 body、end_line < start_line、LocalizedText dict、extra="forbid"）
            for bad_payload in (
                {
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 1,
                    "body": "   ",
                },
                {
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 5,
                    "end_line": 2,
                    "body": "inverted range",
                },
                {
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 1,
                    "body": {"zh": "禁止双语对象", "en": "no localized dict"},
                },
                {
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 1,
                    "body": "ok",
                    "unknown_extra": True,
                },
            ):
                bad_res = await client.post("/v1/code-comments", json=bad_payload, headers=headers)
                assert bad_res.status_code == 422
                assert bad_res.json()["error"]["code"] == "VALIDATION_ERROR"

            # 正常 CRUD + batch-send + 乐观锁 409
            create_res = await client.post(
                "/v1/code-comments",
                json={
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 2,
                    "side": "file",
                    "body": "Looks clean",
                },
                headers=headers,
            )
            assert create_res.status_code == 201
            created = create_res.json()
            assert created["anchor"]["kind"] == "code_line"
            assert created["anchor"]["uri"] == f"ello://projects/{project_id}/files/src/main.py#L1-L2"
            cid = created["id"]

            # PATCH 空变更 / 空白 body 与 batch-send 空标识符均返回 422 VALIDATION_ERROR（非 500）
            bad_patch = await client.patch(
                f"/v1/code-comments/{cid}",
                json={"expected_revision": 1},
                headers=headers,
            )
            assert bad_patch.status_code == 422
            assert bad_patch.json()["error"]["code"] == "VALIDATION_ERROR"

            bad_batch = await client.post(
                "/v1/code-comments/batch-send",
                json={"comment_ids": ["   "]},
                headers=headers,
            )
            assert bad_batch.status_code == 422
            assert bad_batch.json()["error"]["code"] == "VALIDATION_ERROR"

            patch_res = await client.patch(
                f"/v1/code-comments/{cid}",
                json={"expected_revision": 1, "body": "Looks very clean"},
                headers=headers,
            )
            assert patch_res.status_code == 200
            assert patch_res.json()["revision"] == 2

            stale_patch = await client.patch(
                f"/v1/code-comments/{cid}",
                json={"expected_revision": 1, "status": "resolved"},
                headers=headers,
            )
            assert stale_patch.status_code == 409
            assert stale_patch.json()["error"]["code"] == "REVISION_CONFLICT"

            batch_res = await client.post(
                "/v1/code-comments/batch-send",
                json={"comment_ids": [cid], "session_id": session_id},
                headers=headers,
            )
            assert batch_res.status_code == 200
            assert batch_res.json()["updated_count"] == 1
            assert batch_res.json()["sent_ids"] == [cid]

            # 排水门禁：draining=True 时 GET 放行，写操作返回 503 SERVER_DRAINING
            runtime.set_draining(True)
            assert (await client.get(f"/v1/code-comments/{cid}", headers=headers)).status_code == 200
            drain_del = await client.delete(f"/v1/code-comments/{cid}", headers=headers)
            assert drain_del.status_code == 503
            assert drain_del.json()["error"]["code"] == "SERVER_DRAINING"

            runtime.set_draining(False)
            assert (await client.delete(f"/v1/code-comments/{cid}", headers=headers)).status_code == 204
            assert (await client.get(f"/v1/code-comments/{cid}", headers=headers)).status_code == 404
    finally:
        await hub.close()
        await db.close()


async def test_router_factories_enforce_fail_closed_auth_by_default(tmp_path: Path) -> None:
    db, _, _, worktree_id, _ = await _seed_entities(tmp_path)
    app = FastAPI()
    register_exception_handlers(app)
    mount_test_runtime(
        app,
        file_service=FileService(db),
        search_service=SearchService(db),
        code_comment_service=CodeCommentService(db),
    )
    app.include_router(default_workspace_files_router, prefix="/v1")
    app.include_router(default_comments_router, prefix="/v1")

    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
            base_url="http://testserver",
        ) as client:
            # 未配置 app.state.token 时默认 fail-closed 返回 401
            assert (await client.get(f"/v1/worktrees/{worktree_id}/tree")).status_code == 401
            assert (await client.get("/v1/code-comments")).status_code == 401
    finally:
        await db.close()


async def test_asgi_real_lifespan_coordinator_draining_blocks_all_mutations(tmp_path: Path) -> None:
    db, _, _, worktree_id, session_id = await _seed_entities(tmp_path)
    coordinator = LifespanCoordinator(shutdown_grace_sec=5.0)
    entered_draining = asyncio.Event()
    release_shutdown = asyncio.Event()

    async def _hold_draining() -> None:
        entered_draining.set()
        await release_shutdown.wait()

    coordinator.register_ingress_stopper("hold", _hold_draining)

    app = FastAPI()
    register_exception_handlers(app)
    mount_test_runtime(
        app,
        token=_BEARER_VALUE.encode("utf-8"),
        database=db,
        lifespan=coordinator,
        file_service=FileService(db),
        search_service=SearchService(db),
        code_comment_service=CodeCommentService(db),
    )
    app.include_router(default_workspace_files_router, prefix="/v1")
    app.include_router(default_comments_router, prefix="/v1")

    headers = {"Authorization": f"Bearer {_BEARER_VALUE}"}
    shutdown_task: asyncio.Task[object] | None = None

    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
            base_url="http://testserver",
        ) as client:
            read_res = await client.get(
                f"/v1/worktrees/{worktree_id}/files/content",
                params={"path": "src/main.py"},
                headers=headers,
            )
            assert read_res.status_code == 200
            etag = read_res.json()["etag"]

            created_res = await client.post(
                "/v1/code-comments",
                json={
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 1,
                    "body": "Before drain",
                },
                headers=headers,
            )
            assert created_res.status_code == 201
            cid = created_res.json()["id"]

            # 真实 LifespanCoordinator 进入 ShutdownPhase.DRAINING
            shutdown_task = asyncio.create_task(coordinator.shutdown())
            await asyncio.wait_for(entered_draining.wait(), timeout=2.0)
            assert coordinator.phase == ShutdownPhase.DRAINING
            assert coordinator.is_draining is True

            # 只读 GET 保持放行
            assert (await client.get(f"/v1/worktrees/{worktree_id}/tree", headers=headers)).status_code == 200
            assert (await client.get("/v1/code-comments", headers=headers)).status_code == 200

            # 全部写路由均被拦截返回 503 SERVER_DRAINING
            put_file = await client.put(
                f"/v1/worktrees/{worktree_id}/files/content",
                json={"path": "src/main.py", "content": "blocked\n", "expected_etag": etag},
                headers=headers,
            )
            assert put_file.status_code == 503
            assert put_file.json()["error"]["code"] == "SERVER_DRAINING"

            post_cmt = await client.post(
                "/v1/code-comments",
                json={
                    "session_id": session_id,
                    "worktree_id": worktree_id,
                    "file_path": "src/main.py",
                    "start_line": 1,
                    "end_line": 1,
                    "body": "Blocked during drain",
                },
                headers=headers,
            )
            assert post_cmt.status_code == 503
            assert post_cmt.json()["error"]["code"] == "SERVER_DRAINING"

            patch_cmt = await client.patch(
                f"/v1/code-comments/{cid}",
                json={"expected_revision": 1, "status": "resolved"},
                headers=headers,
            )
            assert patch_cmt.status_code == 503
            assert patch_cmt.json()["error"]["code"] == "SERVER_DRAINING"

            batch_cmt = await client.post(
                "/v1/code-comments/batch-send",
                json={"comment_ids": [cid]},
                headers=headers,
            )
            assert batch_cmt.status_code == 503
            assert batch_cmt.json()["error"]["code"] == "SERVER_DRAINING"

            del_cmt = await client.delete(f"/v1/code-comments/{cid}", headers=headers)
            assert del_cmt.status_code == 503
            assert del_cmt.json()["error"]["code"] == "SERVER_DRAINING"
    finally:
        release_shutdown.set()
        if shutdown_task is not None:
            await shutdown_task
        await db.close()
