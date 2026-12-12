# pyright: strict
"""Wave 2B 域内仓储、代码批注服务、Git porcelain v2 解析器与统一 DomainError 契约单元测试。"""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import DomainError, ResourceNotFoundError, RevisionConflictError
from ello.models.bot import BotRow
from ello.models.session import SessionRow
from ello.services.browser.errors import (
    BrowserDriverError,
    BrowserServiceError,
    InvalidProfileIdError,
    TabOwnershipError,
)
from ello.services.browser.repository import (
    BrowserProfileRepository,
    BrowserTabRepository,
    PageAnnotationRepository,
)
from ello.services.realtime import (
    GlobalDeltaEvent,
    JsonRpcCallError,
    RealtimeHub,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketDrainingError,
)
from ello.services.workspace.comments import (
    BatchSendCodeCommentsInput,
    CodeCommentService,
    CreateCodeCommentInput,
    InvalidCodeCommentError,
    UpdateCodeCommentInput,
)
from ello.services.workspace.errors import (
    FileTooLargeError,
    GitCommandError,
    InvalidSearchQueryError,
    InvalidWorkspacePathError,
    NotAGitRepositoryError,
    PathAccessDeniedError,
    SearchTimeoutError,
    WorkspaceConflictError,
    WorkspaceError,
    WorkspacePathKindError,
    WorkspaceServiceUnavailableError,
    WorktreeDirtyError,
)
from ello.services.workspace.git import (
    GitStatusEntry,
    _handle_porcelain_v2_entry,
    _parse_porcelain_v2_z,
)
from ello.services.workspace.pty import (
    PtyError,
    PtyExitedError,
    PtyInvalidCwdError,
    PtyInvalidShellError,
    PtyInvalidSignalError,
    PtyLimitReachedError,
)
from ello.services.workspace.repository import (
    CodeCommentRepository,
    ProjectRepository,
    WorktreeRepository,
)


class _SteppingClock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 3, 9, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        current = self._now
        self._now = current + timedelta(seconds=1)
        return current


async def _seed_bot_and_session(
    db: Database, *, bot_id: str, session_id: str, project_id: str, worktree_id: str
) -> None:
    now = db.now()
    async with db.uow() as uow:
        uow.session.add(
            BotRow(
                id=bot_id,
                name="review-bot",
                name_key=("review-bot").casefold(),
                default_harness_id="native",
                revision=1,
                created_at=now,
                updated_at=now,
            )
        )
        uow.session.add(
            SessionRow(
                id=session_id,
                session_kind="project",
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                harness_id="native",
                revision=1,
                created_at=now,
                updated_at=now,
            )
        )
        await uow.session.flush()


async def test_workspace_repositories_and_code_comment_service_lifecycle(tmp_path: Path) -> None:
    """验证内聚于 `services/workspace` 的三大仓储与 `CodeCommentService` 全生命周期及乐观锁。"""
    clock = _SteppingClock()
    db = Database(tmp_path, clock)
    await db.init()
    try:
        repo_dir = tmp_path / "demo-repo"
        repo_dir.mkdir()
        (repo_dir / "main.py").write_text("print('hello')\nprint('world')\n", encoding="utf-8")

        project_repo = ProjectRepository(db)
        worktree_repo = WorktreeRepository(db)
        comment_repo = CodeCommentRepository(db)

        project = await project_repo.create(name="Demo", root_path=str(repo_dir), is_git_repo=True)
        assert (await project_repo.get_by_root_path(str(repo_dir))) is not None
        updated_project = await project_repo.update(project.id, expected_revision=1, name="Demo Renamed")
        assert updated_project.revision == 2
        with pytest.raises(RevisionConflictError):
            await project_repo.update(project.id, expected_revision=1, name="Stale")

        wt = await worktree_repo.create(project_id=project.id, path=str(repo_dir), branch="main", is_primary=True)
        assert len(await worktree_repo.list_by_project(project.id, hide_bot_workspaces=True)) == 1
        await _seed_bot_and_session(
            db,
            bot_id="bot_review1",
            session_id="sess_review1",
            project_id=project.id,
            worktree_id=wt.id,
        )

        hub = RealtimeHub()
        sub = hub.global_bus.subscribe()
        service = CodeCommentService(
            db,
            realtime_hub=hub,
            comment_repo=comment_repo,
            worktree_repo=worktree_repo,
        )

        c1 = await service.create_comment(
            CreateCodeCommentInput(
                session_id="sess_review1",
                worktree_id=wt.id,
                file_path="main.py",
                start_line=1,
                end_line=2,
                body="Extract helper function.",
            )
        )
        c2 = await service.create_comment(
            CreateCodeCommentInput(
                session_id="sess_review1",
                worktree_id=wt.id,
                file_path="main.py",
                start_line=2,
                end_line=2,
                side="new",
                body="Add docstring.",
            )
        )
        assert c1.anchor.kind == "code_line"
        assert c1.anchor.uri.endswith("main.py#L1-L2")

        c1_updated = await service.update_comment(
            c1.id,
            UpdateCodeCommentInput(expected_revision=1, body="Extract helper cleanly."),
        )
        assert c1_updated.revision == 2

        page1 = await service.list_comments(session_id="sess_review1", limit=1)
        assert len(page1.items) == 1
        assert page1.has_more is True
        assert page1.next_cursor is not None
        page2 = await service.list_comments(session_id="sess_review1", cursor=page1.next_cursor, limit=5)
        assert [item.id for item in page2.items] == [c2.id]
        assert page2.has_more is False

        batch_res = await service.batch_send_comments(
            BatchSendCodeCommentsInput(comment_ids=[c1.id, c2.id, c1.id], session_id="sess_review1")
        )
        assert batch_res.updated_count == 2
        assert batch_res.sent_ids == [c1.id, c2.id]
        assert batch_res.skipped_ids == []

        # 重复批量发送全部跳过
        batch_again = await service.batch_send_comments(
            BatchSendCodeCommentsInput(comment_ids=[c1.id], session_id="sess_review1")
        )
        assert batch_again.updated_count == 0
        assert batch_again.skipped_ids == [c1.id]

        await service.delete_comment(c2.id)
        with pytest.raises(ResourceNotFoundError):
            await service.get_comment(c2.id)

        sub.close()
        await hub.close()

        # 通过新订阅重放 GlobalEventBus 历史缓冲验证 code_comment 广播
        hub2 = RealtimeHub()
        service2 = CodeCommentService(
            db,
            realtime_hub=hub2,
            comment_repo=comment_repo,
            worktree_repo=worktree_repo,
        )
        c3 = await service2.create_comment(
            CreateCodeCommentInput(
                session_id="sess_review1",
                worktree_id=wt.id,
                file_path="main.py",
                start_line=1,
                end_line=1,
                body="Check global bus replay.",
            )
        )
        await service2.delete_comment(c3.id)
        async with hub2.global_bus.subscribe(last_event_id="0") as replay_sub:
            ev1 = await replay_sub.next_item()
            second_ev = await replay_sub.next_item()
        assert isinstance(ev1, GlobalDeltaEvent) and ev1.entity == "code_comment" and ev1.op == "created"
        assert (
            isinstance(second_ev, GlobalDeltaEvent) and second_ev.entity == "code_comment" and second_ev.op == "deleted"
        )
        await hub2.close()
    finally:
        await db.close()


async def test_browser_repositories_crud_and_revision_conflict(tmp_path: Path) -> None:
    """验证内聚于 `services/browser/repository.py` 的三大浏览器仓储读写与乐观锁。"""
    clock = _SteppingClock()
    db = Database(tmp_path, clock)
    await db.init()
    try:
        project_repo = ProjectRepository(db)
        worktree_repo = WorktreeRepository(db)
        project = await project_repo.create(name="WebApp", root_path=str(tmp_path), is_git_repo=False)
        wt = await worktree_repo.create(project_id=project.id, path=str(tmp_path), is_primary=True)
        await _seed_bot_and_session(
            db,
            bot_id="bot_browser1",
            session_id="sess_browser1",
            project_id=project.id,
            worktree_id=wt.id,
        )

        profile_repo = BrowserProfileRepository(db)
        tab_repo = BrowserTabRepository(db)
        ann_repo = PageAnnotationRepository(db)

        profile = await profile_repo.create(name="Default", scope_kind="project", partition_key="project:default")
        assert (await profile_repo.get_by_partition_key("project:default")) is not None

        tab = await tab_repo.create(
            profile_id=profile.id,
            session_id="sess_browser1",
            project_id=project.id,
            host_kind="headless",
            url="https://example.com",
            title="Example",
        )
        tab_updated = await tab_repo.update(tab.id, title="Example Updated", is_pinned=True)
        assert tab_updated.title == "Example Updated"
        assert tab_updated.is_pinned == 1

        ann = await ann_repo.create(
            session_id="sess_browser1",
            browser_tab_id=tab.id,
            intent="change",
            priority="normal",
            payload={
                "body": "Fix header alignment",
                "anchor": {"kind": "dom_element", "uri": "https://example.com", "selector": "header"},
            },
        )
        ann_updated = await ann_repo.update(ann.id, expected_revision=1, priority="high")
        assert ann_updated.revision == 2
        with pytest.raises(RevisionConflictError):
            await ann_repo.update(ann.id, expected_revision=1, priority="low")

        sent_count = await ann_repo.mark_sent_batch([ann.id])
        assert sent_count == 1
        refreshed = await ann_repo.get(ann.id)
        assert refreshed is not None and refreshed.status == "sent"

        await ann_repo.delete(ann.id)
        await tab_repo.delete(tab.id)
        await profile_repo.delete(profile.id)
    finally:
        await db.close()


def test_porcelain_v2_parser_preserves_protocol_and_handles_all_entry_types() -> None:
    """直接验证保留原名的 `_handle_porcelain_v2_entry` 与 `_parse_porcelain_v2_z` 契约。"""
    raw_z = b"\x00".join(
        [
            b"# branch.oid 1234567890abcdef",
            b"# branch.head feat/split",
            b"# branch.upstream origin/feat/split",
            b"# branch.ab +3 -1",
            b"1 MM N... 100644 100644 100644 aaa bbb src/app.py",
            b"2 R. N... 100644 100644 100644 ccc ddd R100 src/new_name.py",
            b"src/old_name.py",
            b"u UU N... 100644 100644 100644 100644 eee fff ggg conflict.py",
            b"? untracked.txt",
            b"",
        ]
    )
    status = _parse_porcelain_v2_z(raw_z, worktree_id="wt_1", repo_path="")
    assert status.branch == "feat/split"
    assert status.head_oid == "1234567890abcdef"
    assert status.upstream == "origin/feat/split"
    assert status.ahead == 3
    assert status.behind == 1
    assert status.is_clean is False
    assert [e.path for e in status.staged] == ["src/app.py", "src/new_name.py"]
    assert status.staged[1].orig_path == "src/old_name.py"
    assert [e.path for e in status.unstaged] == ["src/app.py"]
    assert [e.path for e in status.conflicted] == ["conflict.py"]
    assert status.untracked == ["untracked.txt"]

    # 直接调用 _handle_porcelain_v2_entry 验证单条解析与游标推进
    staged: list[GitStatusEntry] = []
    unstaged: list[GitStatusEntry] = []
    untracked: list[str] = []
    conflicted: list[GitStatusEntry] = []
    next_idx = _handle_porcelain_v2_entry("? extra.md", [], 0, staged, unstaged, untracked, conflicted)
    assert next_idx == 0
    assert untracked == ["extra.md"]


def test_all_wave2b_domain_errors_inherit_unified_domain_error() -> None:
    """验证 4 大领域所有自定义异常均统一继承 `DomainError` 并生成规范错误信封。"""
    errors: tuple[DomainError, ...] = (
        WorkspaceError("ws"),
        InvalidWorkspacePathError("bad path"),
        InvalidWorkspacePathError(path="a\\b", reason="backslash"),
        PathAccessDeniedError("denied"),
        WorkspaceConflictError("conflict"),
        WorktreeDirtyError("dirty"),
        NotAGitRepositoryError("not git"),
        GitCommandError("git err"),
        WorkspaceServiceUnavailableError("unavail"),
        WorkspacePathKindError(path="dir", expected="file", actual="dir"),
        FileTooLargeError(path="big.bin", size_bytes=10, max_bytes=5),
        SearchTimeoutError(timeout_seconds=1.5),
        InvalidSearchQueryError(reason="bad query"),
        InvalidCodeCommentError(reason="bad comment"),
        PtyError("pty"),
        PtyInvalidCwdError("cwd"),
        PtyInvalidShellError("shell"),
        PtyInvalidSignalError("sig"),
        PtyLimitReachedError("limit"),
        PtyExitedError("exited"),
        BrowserServiceError("browser"),
        InvalidProfileIdError("profile"),
        BrowserDriverError("driver"),
        TabOwnershipError("owner"),
        WebSocketAuthError("auth"),
        WebSocketDrainingError("draining"),
        WebSocketCapacityError("capacity"),
        JsonRpcCallError(rpc_code=-32000, message="rpc failed"),
    )
    for err in errors:
        assert isinstance(err, DomainError)
        envelope = err.to_envelope()
        assert isinstance(envelope["error"]["code"], str)
        assert envelope["error"]["code"] != ""
        assert isinstance(err.http_status, int)
        assert isinstance(err.retryable, bool)
        assert isinstance(err.details, dict)
