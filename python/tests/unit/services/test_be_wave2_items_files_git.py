# pyright: strict
"""BE-Wave 2（Issue #72）综合离线测试：/v1/items、C22 VCS 安全与 CRUD、C25 Hunk/Discard/AI Commit 与 Wave1 微优化。"""

from __future__ import annotations

import asyncio
import os
import shutil
from pathlib import Path

import pytest
from httpx import ASGITransport, AsyncClient
from pydantic import ValidationError

from ello.api.internal import (
    InternalBridgeDependencies,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.core.database import Database
from ello.core.errors import (
    ConflictError,
    EtagConflictError,
    HardBlockedL3Error,
    IdempotencyConflictError,
    InvalidRequestError,
    RevisionConflictError,
    RunActiveError,
)
from ello.models import (
    ID_PREFIX_BOT,
    ID_PREFIX_INBOX,
    ID_PREFIX_RUN,
    ID_PREFIX_SESSION,
    ID_PREFIX_SWARM,
    ID_PREFIX_SWARM_TASK,
    BotRow,
    InboxItemRow,
    RunRow,
    SessionRow,
    SwarmTaskRow,
    generate_id,
)
from ello.services.items import (
    CreateWorkItemDependencyInput,
    CreateWorkItemInput,
    CreateWorkItemLinkInput,
    ItemDependencyCycleError,
    ItemHierarchyCycleError,
    ItemTreeDepthExceededError,
    UpdateWorkItemInput,
    WorkItemScopeForbiddenError,
    WorkItemService,
)
from ello.services.workspace.errors import InvalidSearchQueryError, SearchTimeoutError, WorkspacePathKindError
from ello.services.workspace.files import FileService
from ello.services.workspace.git import (
    MAX_AI_COMMIT_DIFF_BYTES,
    DiffStaleError,
    GitService,
)
from ello.services.workspace.search import SearchService, SearchServiceConfig
from ello.services.workspace.search_helpers import filter_contained_paths_sync
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


async def _seed_bot(db: Database, handle: str) -> str:
    bot_id = generate_id(ID_PREFIX_BOT)
    now = db.now()
    async with db.uow() as uow:
        uow.session.add(
            BotRow(
                id=bot_id,
                name=handle,
                name_key=(handle).casefold(),
                created_at=now,
                updated_at=now,
            )
        )
    return bot_id


async def _seed_session(
    db: Database,
    bot_id: str,
    *,
    worktree_id: str | None = None,
    forked_from: str | None = None,
    forked_at: str | None = None,
) -> str:
    sid = generate_id(ID_PREFIX_SESSION)
    now = db.now()
    async with db.uow() as uow:
        uow.session.add(
            SessionRow(
                id=sid,
                bot_id=bot_id,
                session_kind="project",
                harness_id="ello",
                title=f"Session {sid[-4:]}",
                worktree_id=worktree_id,
                forked_from_session_id=forked_from,
                forked_at_node_id=forked_at,
                created_at=now,
                updated_at=now,
            )
        )
    return sid


def _git_bin() -> str:
    return shutil.which("git") or "/usr/bin/git"


async def _run_git(repo_dir: Path, *args: str) -> str:
    proc = await asyncio.create_subprocess_exec(
        _git_bin(),
        *args,
        cwd=str(repo_dir),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    stdout, stderr = await proc.communicate()
    assert proc.returncode == 0, stderr.decode("utf-8", errors="replace")
    return stdout.decode("utf-8").strip()


def _prepare_repo_files(repo_dir: Path) -> None:
    repo_dir.mkdir(parents=True, exist_ok=True)
    (repo_dir / "app.txt").write_text(
        "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n",
        encoding="utf-8",
        newline="\n",
    )


async def _init_git_repo(repo_dir: Path) -> None:
    await asyncio.to_thread(_prepare_repo_files, repo_dir)
    await _run_git(repo_dir, "init", "-b", "main")
    await _run_git(repo_dir, "config", "user.name", "Test User")
    await _run_git(repo_dir, "config", "user.email", "test@example.com")
    await _run_git(repo_dir, "add", "app.txt")
    await _run_git(repo_dir, "commit", "-m", "feat: initial")


async def _git_head(repo_dir: Path) -> str:
    return await _run_git(repo_dir, "rev-parse", "HEAD")


# ---------------------------------------------------------------------------
# 1. C26 / C27: /v1/items & /internal/v1/items/*
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_work_items_tree_depth_cycles_pagination_and_inbox_projection(tmp_path: Path) -> None:
    db = Database(tmp_path / "db_items")
    await db.init()
    try:
        bot_a = await _seed_bot(db, "alpha")
        bot_b = await _seed_bot(db, "beta")
        sess_a = await _seed_session(db, bot_a)
        svc = WorkItemService(db)

        root = await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, session_id=sess_a, title="Root item"),
            idempotency_key="idem-root-1",
        )
        # 幂等重放返回同 ID，同 key 不同请求体报 409
        replayed = await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, session_id=sess_a, title="Root item"),
            idempotency_key="idem-root-1",
        )
        assert replayed.id == root.id
        with pytest.raises(IdempotencyConflictError):
            await svc.create_item(
                CreateWorkItemInput(owner_bot_id=bot_a, session_id=sess_a, title="Different title"),
                idempotency_key="idem-root-1",
            )

        child = await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, parent_item_id=root.id, title="Child L2", status="done")
        )
        grandchild = await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, parent_item_id=child.id, title="Grandchild L3")
        )
        assert (root.depth, child.depth, grandchild.depth) == (1, 2, 3)

        # 第 4 层必须拒绝
        with pytest.raises(ItemTreeDepthExceededError):
            await svc.create_item(
                CreateWorkItemInput(owner_bot_id=bot_a, parent_item_id=grandchild.id, title="Too deep L4")
            )

        # 父子成环必须拒绝
        with pytest.raises(ItemHierarchyCycleError):
            await svc.update_item(
                root.id,
                UpdateWorkItemInput(expected_revision=root.revision, parent_item_id=grandchild.id),
            )

        # 进度环口径：新增一个 cancelled 子项与 waiting 子项
        await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, parent_item_id=root.id, title="Child cancelled", status="cancelled")
        )
        await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, parent_item_id=root.id, title="Child waiting", status="waiting")
        )
        detail = await svc.get_item(root.id)
        assert detail.progress.total == 3
        assert detail.progress.done == 1
        assert detail.progress.waiting == 1
        assert detail.progress.cancelled == 1
        # 分母为 total - cancelled = 2
        assert detail.progress.total - detail.progress.cancelled == 2

        # DAG 依赖自环与 3 节点环检测
        n1 = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_b, title="Node 1"))
        n2 = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_b, title="Node 2"))
        n3 = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_b, title="Node 3"))
        with pytest.raises(ItemDependencyCycleError):
            await svc.add_dependency(n1.id, CreateWorkItemDependencyInput(depends_on_item_id=n1.id))
        await svc.add_dependency(n1.id, CreateWorkItemDependencyInput(depends_on_item_id=n2.id))
        await svc.add_dependency(n2.id, CreateWorkItemDependencyInput(depends_on_item_id=n3.id))
        with pytest.raises(ItemDependencyCycleError) as exc_info:
            await svc.add_dependency(n3.id, CreateWorkItemDependencyInput(depends_on_item_id=n1.id))
        cycle_path = exc_info.value.details.get("cycle_path")
        assert isinstance(cycle_path, list)
        assert cycle_path[0] == n3.id and cycle_path[-1] == n3.id

        # 零双轨 inbox_items 投影联动
        inbox_id = generate_id(ID_PREFIX_INBOX)
        async with db.uow() as uow:
            uow.session.add(
                InboxItemRow(
                    id=inbox_id,
                    kind="cmd",
                    state="pending",
                    bot_id=bot_a,
                    session_id=sess_a,
                    title="Approve command",
                    payload_json="{}",
                    created_at=db.now(),
                )
            )
        await svc.add_link(root.id, CreateWorkItemLinkInput(link_kind="inbox_item", target_ref=inbox_id))
        detail_with_inbox = await svc.get_item(root.id)
        assert detail_with_inbox.pending_inbox_count == 1
        assert detail_with_inbox.pending_inbox_ids == (inbox_id,)

        # 乐观锁冲突
        with pytest.raises(RevisionConflictError):
            await svc.update_item(root.id, UpdateWorkItemInput(expected_revision=1, title="Stale"))

        # 键集游标分页遍历全部工作项无重复无遗漏
        seen_ids: list[str] = []
        cursor: str | None = None
        while True:
            page = await svc.list_items(limit=2, cursor=cursor)
            seen_ids.extend(item.id for item in page.items)
            if not page.has_more:
                break
            cursor = page.next_cursor
            assert cursor is not None
        assert len(seen_ids) == len(set(seen_ids)) == 8
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_internal_work_items_scope_guard_forbids_cross_bot(tmp_path: Path) -> None:
    db = Database(tmp_path / "db_internal")
    await db.init()
    try:
        bot_a = await _seed_bot(db, "bot-a")
        bot_b = await _seed_bot(db, "bot-b")
        sess_a = await _seed_session(db, bot_a)
        sess_b = await _seed_session(db, bot_b)
        svc = WorkItemService(db)

        item_a = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_a, title="Bot A private item"))

        # 跨 Bot 越权读写必须返回 403 WORK_ITEM_SCOPE_FORBIDDEN
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_get_item(
                item_a.id,
                caller_bot_id=bot_b,
                caller_session_id=sess_b,
                token_swarm_id=None,
            )
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_update_item(
                item_a.id,
                UpdateWorkItemInput(expected_revision=item_a.revision, status="done"),
                caller_bot_id=bot_b,
                caller_session_id=sess_b,
                token_swarm_id=None,
            )

        # 通过 HTTP /internal/v1/items 路由验证 RunTokenRegistry + 403 错误码
        registry = RunTokenRegistry()
        token_b = registry.issue(run_id="run_b", session_id=sess_b, bot_id=bot_b)
        token_a = registry.issue(run_id="run_a", session_id=sess_a, bot_id=bot_a)
        app = create_internal_bridge_app(InternalBridgeDependencies(token_registry=registry, work_item_service=svc))
        transport = ASGITransport(app=app)
        async with AsyncClient(transport=transport, base_url="http://internal.local") as client:
            resp_forbidden = await client.get(
                f"/internal/v1/items/{item_a.id}",
                headers={"Authorization": f"Bearer {token_b.token}"},
            )
            assert resp_forbidden.status_code == 403
            assert resp_forbidden.json()["error_code"] == "WORK_ITEM_SCOPE_FORBIDDEN"

            resp_ok = await client.post(
                f"/internal/v1/items/{item_a.id}/comments",
                headers={"Authorization": f"Bearer {token_a.token}"},
                json={"body": "Progress update from bot A"},
            )
            assert resp_ok.status_code == 201
            assert resp_ok.json()["author_bot_id"] == bot_a

        # 同 Swarm 内授权放行
        swarm_id = generate_id(ID_PREFIX_SWARM)
        task_id = generate_id(ID_PREFIX_SWARM_TASK)
        now = db.now()
        async with db.uow() as uow:
            uow.session.add(
                SwarmTaskRow(
                    id=task_id,
                    swarm_id=swarm_id,
                    coordinator_session_id=sess_b,
                    title="Shared swarm task",
                    spec_json="{}",
                    status="running",
                    created_at=now,
                    updated_at=now,
                )
            )
        shared_item = await svc.create_item(
            CreateWorkItemInput(owner_bot_id=bot_a, swarm_task_id=task_id, title="Shared swarm item")
        )
        detail = await svc.internal_get_item(
            shared_item.id,
            caller_bot_id=bot_b,
            caller_session_id=sess_b,
            token_swarm_id=swarm_id,
        )
        assert detail.id == shared_item.id
    finally:
        await db.close()


# ---------------------------------------------------------------------------
# 2. C22: VCS-RCE P0 Hard Block, File/Dir CRUD, Symlink Safe Delete, Search DoS
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_c22_vcs_rce_blocked_and_safe_file_crud(tmp_path: Path) -> None:
    repo = tmp_path / "ws"
    await _init_git_repo(repo)
    file_svc = FileService()

    # 1. VCS 目录硬阻断（.git / .hg / .svn / .jj 以及指向 .git 的软链）
    for vcs_path in (".git/hooks/pre-commit", ".git/config", ".hg/hgrc", ".svn/entries", ".jj/config"):
        with pytest.raises(HardBlockedL3Error):
            await file_svc.create_file_at(repo, vcs_path, "#!/bin/sh\necho pwned\n")
        with pytest.raises(HardBlockedL3Error):
            await file_svc.write_file_at(repo, vcs_path, "evil", expected_etag="")
    with pytest.raises(HardBlockedL3Error):
        await file_svc.read_file_at(repo, ".git/config")

    # 软链 / Windows NTFS Junction 指向 .git/hooks 同样硬阻断
    sneaky_link = repo / "sneaky_hooks"
    create_dir_link_or_junction(sneaky_link, repo / ".git" / "hooks")
    with pytest.raises(HardBlockedL3Error):
        await file_svc.create_file_at(repo, "sneaky_hooks/post-checkout", "evil")

    # 2. 正常文件/目录 CRUD
    created_dir = await file_svc.create_dir_at(repo, "src/utils")
    assert created_dir.path == "src/utils"
    created_file = await file_svc.create_file_at(repo, "src/utils/a.py", "x = 1\n")
    assert created_file.etag

    renamed = await file_svc.rename_path_at(repo, "src/utils/a.py", "src/utils/b.py")
    assert renamed.dst_path == "src/utils/b.py"
    assert not (repo / "src/utils/a.py").exists()

    # 禁删 Worktree 根目录
    with pytest.raises((HardBlockedL3Error, InvalidRequestError, Exception)):
        await file_svc.delete_path_at(repo, "")

    # 3. 软链 / NTFS Junction 安全删：指向非空目录的链接只摘除自身，绝不跟随删除目标目录内容
    target_dir = repo / "important_dir"
    target_dir.mkdir()
    precious = target_dir / "keep.txt"
    precious.write_text("precious data", encoding="utf-8")
    dir_symlink = repo / "link_to_important"
    create_dir_link_or_junction(dir_symlink, target_dir)

    await file_svc.delete_path_at(repo, "link_to_important", recursive=True)
    assert not dir_symlink.is_symlink()
    assert not dir_symlink.exists()
    assert precious.exists() and precious.read_text(encoding="utf-8") == "precious data"

    # 4. 单文件删强验 expected_etag
    with pytest.raises(InvalidRequestError):
        await file_svc.delete_path_at(repo, "src/utils/b.py")
    with pytest.raises(EtagConflictError):
        await file_svc.delete_path_at(repo, "src/utils/b.py", expected_etag="wrong-etag")
    await file_svc.delete_path_at(repo, "src/utils/b.py", expected_etag=created_file.etag)
    assert not (repo / "src/utils/b.py").exists()

    # 5. 非空目录需 recursive=true + 节点上限保护
    (repo / "src/utils/c.py").write_text("y = 2\n", encoding="utf-8")
    with pytest.raises(ConflictError):
        await file_svc.delete_path_at(repo, "src", recursive=False)
    with pytest.raises(InvalidRequestError):
        await file_svc.delete_path_at(repo, "src", recursive=True, max_delete_nodes=2)
    assert (repo / "src/utils/c.py").exists()
    await file_svc.delete_path_at(repo, "src", recursive=True)
    assert not (repo / "src").exists()


@pytest.mark.asyncio
async def test_c22_search_query_limit_and_python_timeout(tmp_path: Path) -> None:
    repo = tmp_path / "search_ws"
    repo.mkdir()
    (repo / "hello.py").write_text("print('hello')\n", encoding="utf-8")

    svc = SearchService(config=SearchServiceConfig(rg_executable=""))
    with pytest.raises(InvalidSearchQueryError):
        await svc.search_at(repo, mode="contents", query="a" * 257)

    # 极短超时触发纯 Python 降级路径硬超时
    slow_svc = SearchService(config=SearchServiceConfig(rg_executable="", timeout_seconds=1e-9))
    with pytest.raises(SearchTimeoutError):
        await slow_svc.search_at(repo, mode="contents", query="hello")


# ---------------------------------------------------------------------------
# 3. C25: Git Hunk Stage/Unstage/Discard, Active Run Guard, Patch Validation, AI Commit Draft
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_c25_hunk_ops_discard_checkpoint_active_run_and_commit_draft(tmp_path: Path) -> None:
    db = Database(tmp_path / "db_c25")
    await db.init()
    try:
        repo = tmp_path / "repo_c25"
        await _init_git_repo(repo)
        git_svc = GitService(db)
        project = await git_svc.register_project(root_path=str(repo))
        worktrees, _, _ = await git_svc.list_worktrees(project.id)
        wid = worktrees[0].id

        # 修改两处以产生 2 个独立 hunk
        app_file = repo / "app.txt"
        app_file.write_text(
            "LINE1_MOD\nline2\nline3\nline4\nline5\nline6\nline7\nLINE8_MOD\n",
            encoding="utf-8",
            newline="\n",
        )

        hunk1_patch = (
            "diff --git a/app.txt b/app.txt\n"
            "--- a/app.txt\n"
            "+++ b/app.txt\n"
            "@@ -1,3 +1,3 @@\n"
            "-line1\n"
            "+LINE1_MOD\n"
            " line2\n"
            " line3\n"
        )
        # Hunk stage & unstage
        st_staged = await git_svc.stage_hunk(wid, patch=hunk1_patch)
        assert any(e.path == "app.txt" for e in st_staged.staged)

        # AI Commit 草稿仅出草稿且剥离 Co-Authored-By，不执行提交
        head_before = await _git_head(repo)

        async def _fake_model_draft(prompt: str, hint: str | None) -> str:
            assert "<untrusted_staged_diff>" in prompt
            return "feat: update first line\n\nCo-Authored-By: Claude <noreply@anthropic.com>"

        git_svc_ai = GitService(db, draft_generator=_fake_model_draft)
        draft = await git_svc_ai.draft_commit_message(wid, hint="first line")
        assert draft.source == "model"
        assert "Co-Authored-By" not in draft.message
        assert draft.stripped_coauthors_count == 1
        head_after = await _git_head(repo)
        assert head_before == head_after

        # Unstage hunk
        await git_svc.unstage_hunk(wid, patch=hunk1_patch)

        # 恶意软链 mode 120000 补丁必须被拦截
        symlink_patch = (
            "diff --git a/evil_link b/evil_link\n"
            "new file mode 120000\n"
            "--- /dev/null\n"
            "+++ b/evil_link\n"
            "@@ -0,0 +1 @@\n"
            "+/etc/passwd\n"
        )
        with pytest.raises(HardBlockedL3Error):
            await git_svc.stage_hunk(wid, patch=symlink_patch)

        # 过期补丁返 409 DIFF_STALE
        stale_patch = (
            "diff --git a/app.txt b/app.txt\n"
            "--- a/app.txt\n"
            "+++ b/app.txt\n"
            "@@ -1,3 +1,3 @@\n"
            "-NON_EXISTENT_LINE\n"
            "+REPLACED\n"
            " line2\n"
            " line3\n"
        )
        with pytest.raises(DiffStaleError):
            await git_svc.stage_hunk(wid, patch=stale_patch)

        # 活跃 Run 阻塞 discard（409 RUN_ACTIVE）
        bot_id = await _seed_bot(db, "coder")
        sess_id = await _seed_session(db, bot_id, worktree_id=wid)
        run_id = generate_id(ID_PREFIX_RUN)
        async with db.uow() as uow:
            uow.session.add(
                RunRow(
                    id=run_id,
                    session_id=sess_id,
                    bot_id=bot_id,
                    harness_id="ello",
                    status="running",
                    trigger_kind="user",
                    created_at=db.now(),
                )
            )
        with pytest.raises(RunActiveError):
            await git_svc.discard_hunk(wid, patch=hunk1_patch)
        with pytest.raises(RunActiveError):
            await git_svc.discard_files(wid, paths=["app.txt"])

        # 结束 Run 后，Hunk discard 必须先建 Checkpoint 返回 backup_checkpoint_ref 且可恢复
        async with db.uow() as uow:
            row = await uow.session.get(RunRow, run_id)
            assert row is not None
            row.status = "completed"
        discarded = await git_svc.discard_hunk(wid, patch=hunk1_patch)
        assert discarded.backup_checkpoint_ref
        assert app_file.read_text(encoding="utf-8").startswith("line1\n")
        assert "LINE8_MOD" in app_file.read_text(encoding="utf-8")

        # 从备份 Checkpoint 恢复可找回被丢弃的 LINE1_MOD
        await git_svc.restore_checkpoint(wid, checkpoint_ref=discarded.backup_checkpoint_ref, create_backup=False)
        assert app_file.read_text(encoding="utf-8").startswith("LINE1_MOD\n")

        # 超过 64KB staged diff 截断校验
        big_file = repo / "big.txt"
        big_file.write_text("A" * (MAX_AI_COMMIT_DIFF_BYTES + 10_000) + "\n", encoding="utf-8")
        await git_svc.stage_files(wid, paths=["big.txt"])
        big_draft = await git_svc.draft_commit_message(wid)
        assert big_draft.diff_truncated is True
        assert big_draft.diff_bytes == MAX_AI_COMMIT_DIFF_BYTES
    finally:
        await db.close()


# ---------------------------------------------------------------------------
# 4. 二轮安全审计 6 项阻断缺陷回归测试（P0-1 ~ P1-6）
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_p0_1_internal_items_blocks_cross_swarm_and_mutation_escalation(tmp_path: Path) -> None:
    db = Database(tmp_path / "db_p0_1")
    await db.init()
    try:
        bot_a = await _seed_bot(db, "sec-a")
        bot_b = await _seed_bot(db, "sec-b")
        sess_a = await _seed_session(db, bot_a)
        sess_b = await _seed_session(db, bot_b)
        svc = WorkItemService(db)

        foreign_swarm = generate_id(ID_PREFIX_SWARM)
        foreign_task = generate_id(ID_PREFIX_SWARM_TASK)
        now = db.now()
        async with db.uow() as uow:
            uow.session.add(
                SwarmTaskRow(
                    id=foreign_task,
                    swarm_id=foreign_swarm,
                    coordinator_session_id=sess_b,
                    title="Foreign swarm task",
                    spec_json="{}",
                    status="running",
                    created_at=now,
                    updated_at=now,
                )
            )
        foreign_item = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_b, title="Bot B item"))
        own_item = await svc.create_item(CreateWorkItemInput(owner_bot_id=bot_a, title="Bot A own item"))

        # 1. 创建自己名下工作项但挂载他人 swarm_task_id -> 403
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_create_item(
                CreateWorkItemInput(owner_bot_id=bot_a, swarm_task_id=foreign_task, title="Hijack swarm"),
                caller_bot_id=bot_a,
                caller_session_id=sess_a,
                token_swarm_id=None,
            )

        # 2. 创建时在 depends_on_item_ids 引用他人工作项 -> 403
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_create_item(
                CreateWorkItemInput(
                    owner_bot_id=bot_a,
                    depends_on_item_ids=(foreign_item.id,),
                    title="Sneaky dep",
                ),
                caller_bot_id=bot_a,
                caller_session_id=sess_a,
                token_swarm_id=None,
            )

        # 3. 更新自身工作项把 parent_item_id 挂到他人工作项 -> 403
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_update_item(
                own_item.id,
                UpdateWorkItemInput(expected_revision=own_item.revision, parent_item_id=foreign_item.id),
                caller_bot_id=bot_a,
                caller_session_id=sess_a,
                token_swarm_id=None,
            )

        # 4. 越权抢夺他人工作项（非本人负责/发起且无共同 Swarm）的 owner_bot_id -> 403
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_update_item(
                foreign_item.id,
                UpdateWorkItemInput(expected_revision=foreign_item.revision, owner_bot_id=bot_a),
                caller_bot_id=bot_a,
                caller_session_id=sess_a,
                token_swarm_id=None,
            )

        # 5. 更新自身工作项改绑他人 swarm_task_id -> 403
        with pytest.raises(WorkItemScopeForbiddenError):
            await svc.internal_update_item(
                own_item.id,
                UpdateWorkItemInput(expected_revision=own_item.revision, swarm_task_id=foreign_task),
                caller_bot_id=bot_a,
                caller_session_id=sess_a,
                token_swarm_id=None,
            )
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_p0_2_tree_and_search_block_vcs_symlinks(tmp_path: Path) -> None:
    repo = tmp_path / "ws_vcs_leak"
    await _init_git_repo(repo)
    create_dir_link_or_junction(repo / "leak_git_dir", repo / ".git")
    has_file_symlink = try_create_file_symlink(repo / "leak_git_cfg", repo / ".git" / "config")

    file_svc = FileService()
    tree = await file_svc.get_tree_at(repo, include_ignored=True)
    names = {entry.name for entry in tree.entries}
    assert "leak_git_dir" not in names
    assert "leak_git_cfg" not in names
    assert ".git" not in names

    # 纯 Python 检索路径与 filter_contained_paths_sync 均不得泄露 .git/config
    search_svc = SearchService(config=SearchServiceConfig(rg_executable=""))
    name_res = await search_svc.search_at(repo, mode="names", query="leak")
    assert name_res.items == []
    content_res = await search_svc.search_at(repo, mode="contents", query="repositoryformatversion")
    assert content_res.items == []

    root_real = await asyncio.to_thread(os.path.realpath, str(repo))
    candidates = ["app.txt", "leak_git_dir/config", ".GIT/config"]
    if has_file_symlink:
        candidates.append("leak_git_cfg")
    filtered = await asyncio.to_thread(filter_contained_paths_sync, root_real, candidates)
    assert filtered == {"app.txt"}


@pytest.mark.asyncio
async def test_p0_3_hunk_patch_blocks_existing_symlink_and_c_quoted_paths(tmp_path: Path) -> None:
    db = Database(tmp_path / "db_p0_3")
    await db.init()
    try:
        repo = tmp_path / "repo_p0_3"
        await _init_git_repo(repo)
        has_file_symlink = try_create_file_symlink(repo / "tracked_link", Path("app.txt"))
        if has_file_symlink:
            await _run_git(repo, "add", "tracked_link")
            await _run_git(repo, "commit", "-m", "chore: add symlink")

        git_svc = GitService(db)
        project = await git_svc.register_project(root_path=str(repo))
        worktrees, _, _ = await git_svc.list_worktrees(project.id)
        wid = worktrees[0].id

        # 1. index ... 120000 篡改已有软链补丁必须拦截
        index_symlink_patch = (
            "diff --git a/tracked_link b/tracked_link\n"
            "index 1111111..2222222 120000\n"
            "--- a/tracked_link\n"
            "+++ b/tracked_link\n"
            "@@ -1 +1 @@\n"
            "-app.txt\n"
            "+/etc/passwd\n"
        )
        with pytest.raises(HardBlockedL3Error):
            await git_svc.stage_hunk(wid, patch=index_symlink_patch)

        # 2. 不带 mode 行但目标路径本身已是软链的补丁也必须拦截
        no_mode_symlink_patch = (
            "diff --git a/tracked_link b/tracked_link\n"
            "--- a/tracked_link\n"
            "+++ b/tracked_link\n"
            "@@ -1 +1 @@\n"
            "-app.txt\n"
            "+/etc/passwd\n"
        )
        if has_file_symlink:
            with pytest.raises(HardBlockedL3Error):
                await git_svc.stage_hunk(wid, patch=no_mode_symlink_patch)

        # 3. Git C-quoting 双引号路径绕过（+++ "b/.git/hooks/pre-commit"）必须拦截
        quoted_vcs_patch = (
            'diff --git "a/.git/hooks/pre-commit" "b/.git/hooks/pre-commit"\n'
            "--- /dev/null\n"
            '+++ "b/.git/hooks/pre-commit"\n'
            "@@ -0,0 +1 @@\n"
            "+#!/bin/sh\n"
        )
        with pytest.raises(HardBlockedL3Error):
            await git_svc.stage_hunk(wid, patch=quoted_vcs_patch)
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_p0_4_and_p1_5_unified_lock_keys_rename_symlink_and_dir_error(tmp_path: Path) -> None:
    repo = tmp_path / "ws_locks"
    await _init_git_repo(repo)
    file_svc = FileService()

    # P0-4: 统一规范化锁键空间（不同写法与软链/Junction root 解析到同一锁键）
    root_alias = tmp_path / "ws_locks_alias"
    create_dir_link_or_junction(root_alias, repo)
    k1 = await asyncio.to_thread(file_svc.canonical_lock_key, repo, "sub/a.txt")
    k2 = await asyncio.to_thread(file_svc.canonical_lock_key, root_alias, "./sub/a.txt")
    assert k1 == k2

    # P1-5: rename(overwrite=True) 目标是软链时只替换软链自身，绝不覆写目标真实文件
    await file_svc.create_file_at(repo, "src.txt", "NEW_SRC_CONTENT\n")
    await file_svc.create_file_at(repo, "precious_target.txt", "ORIGINAL_PRECIOUS\n")
    dst_link = repo / "dst_link.txt"
    if try_create_file_symlink(dst_link, repo / "precious_target.txt"):
        renamed = await file_svc.rename_path_at(repo, "src.txt", "dst_link.txt", overwrite=True)
        assert renamed.dst_path == "dst_link.txt"
        assert not dst_link.is_symlink()
        assert dst_link.read_text(encoding="utf-8") == "NEW_SRC_CONTENT\n"
        assert (repo / "precious_target.txt").read_text(encoding="utf-8") == "ORIGINAL_PRECIOUS\n"

    # P1-6 bonus: create_dir_at 父路径为普通文件时返回 WorkspacePathKindError 而非 500
    with pytest.raises(WorkspacePathKindError):
        await file_svc.create_dir_at(repo, "precious_target.txt/nested_dir")


def test_p1_6_blank_title_rejected_with_validation_error() -> None:
    with pytest.raises(ValidationError):
        CreateWorkItemInput(owner_bot_id="bot_1", title="   \t\n  ")
    with pytest.raises(ValidationError):
        UpdateWorkItemInput(expected_revision=1, title="   ")
