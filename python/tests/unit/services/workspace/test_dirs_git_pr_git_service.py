# pyright: strict
"""真实临时嵌套多仓 Git 集成测试：多仓发现、多仓 Worktree、5 维 Diff、AI 署名剥离与 D4 Checkpoint。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import RevisionConflictError
from ello.services.bots import BotRepository
from ello.services.realtime import RealtimeHub
from ello.services.sessions import SessionNodeRepository, SessionRepository
from ello.services.workspace._common import (
    GitCommandError,
    PathAccessDeniedError,
    WorkspaceConflictError,
    WorktreeDirtyError,
    run_subprocess,
)
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.git import MAX_DIFF_FILE_BYTES, GitService
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction


class _AdvancingClock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 1, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        current = self._now
        self._now = current + timedelta(seconds=1)
        return current


async def _git(cwd: Path, *args: str) -> str:
    env_extra = {
        "GIT_AUTHOR_NAME": "Ello Tester",
        "GIT_AUTHOR_EMAIL": "tester@example.com",
        "GIT_COMMITTER_NAME": "Ello Tester",
        "GIT_COMMITTER_EMAIL": "tester@example.com",
    }
    res = await run_subprocess(["git", *args], cwd=cwd, env_extra=env_extra)
    assert res.returncode == 0, f"git {args} failed in {cwd}: {res.stderr_text}"
    return res.stdout_text.strip()


def _mkdir_p(path: Path) -> None:
    path.mkdir(parents=True, exist_ok=True)


def _is_dir(path: Path) -> bool:
    return path.is_dir()


def _is_file(path: Path) -> bool:
    return path.is_file()


def _path_exists(path: Path) -> bool:
    return path.exists()


async def _init_repo(path: Path, branch: str = "main", initial_file: str = "README.md") -> str:
    await asyncio.to_thread(_mkdir_p, path)
    await _git(path, "init", "-b", branch)
    await _git(path, "config", "user.name", "Ello Tester")
    await _git(path, "config", "user.email", "tester@example.com")
    (path / initial_file).write_text("line1\nline2\n", encoding="utf-8")
    await _git(path, "add", initial_file)
    await _git(path, "commit", "-m", "chore: initial commit")
    return await _git(path, "rev-parse", "HEAD")


async def _make_env(tmp_path: Path) -> tuple[Database, DirectoryBrowser, GitService, RealtimeHub]:
    db = Database(tmp_path / "ello-home", clock=_AdvancingClock())
    await db.init()
    hub = RealtimeHub()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path], hub=hub)
    git_svc = GitService(
        db,
        browser=browser,
        hub=hub,
        worktrees_base_dir=tmp_path / "worktrees-pool",
    )
    return (db, browser, git_svc, hub)


async def test_nested_multi_repo_discovery_skips_noise_and_symlink_escapes(tmp_path: Path) -> None:
    db, browser, git_svc, hub = await _make_env(tmp_path)
    try:
        outside_repo = tmp_path / "outside-secret-repo"
        await _init_repo(outside_repo)

        workspace = tmp_path / "mono-workspace"
        await _init_repo(workspace)
        await _init_repo(workspace / "packages" / "api")
        await _init_repo(workspace / "services" / "web")

        # 全部噪声目录内的伪 .git 必须被跳过
        for noise in ("node_modules", ".venv", "target", "__pycache__", "dist", "build"):
            fake = workspace / noise / "nested-fake"
            (fake / ".git").mkdir(parents=True)

        # 指向外部仓库的符号链接（或 Windows NTFS 目录联接）必须被跳过
        create_dir_link_or_junction(workspace / "packages" / "escaped-link", outside_repo)

        project = await git_svc.register_project(root_path=str(workspace))
        assert project.is_git_repo is True
        assert project.nested_repos == ["packages/api", "services/web"]

        # 新增子仓后 rescan 持久化 nested_repos_json 并自增 revision
        await _init_repo(workspace / "packages" / "worker")
        rescanned, repos = await git_svc.rescan_project_repos(project.id)
        assert rescanned.revision == project.revision + 1
        assert rescanned.nested_repos == ["packages/api", "packages/worker", "services/web"]
        assert [r.rel_path for r in repos] == ["", "packages/api", "packages/worker", "services/web"]

        # delete_project 仅清理控制面记录，绝不删磁盘目录
        await git_svc.delete_project(project.id)
        assert (workspace / "README.md").is_file()
        assert (workspace / "packages" / "api" / "README.md").is_file()
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()


async def test_worktree_lifecycle_coordinated_multi_repo_dirty_guard_sleep_and_handover(tmp_path: Path) -> None:
    slept_ids: list[str] = []

    async def _on_sleep(wid: str) -> None:
        slept_ids.append(wid)

    db = Database(tmp_path / "ello-home", clock=_AdvancingClock())
    await db.init()
    hub = RealtimeHub()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path], hub=hub)
    git_svc = GitService(
        db,
        browser=browser,
        hub=hub,
        worktrees_base_dir=tmp_path / "wt-pool",
        on_worktree_sleep=_on_sleep,
    )
    try:
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        bot_a = await bot_repo.create(name="dev-a", default_harness_id="native")
        bot_b = await bot_repo.create(name="dev-b", default_harness_id="claude")

        workspace = tmp_path / "multi-proj"
        await _init_repo(workspace)
        await _init_repo(workspace / "sub-a")
        await _init_repo(workspace / "sub-b")

        project = await git_svc.register_project(root_path=str(workspace))
        primary_list, _, _ = await git_svc.list_worktrees(project.id)
        assert len(primary_list) == 1
        primary_wt = primary_list[0]
        assert primary_wt.is_primary is True

        # 主 Worktree 不可直接删除
        with pytest.raises(WorkspaceConflictError):
            await git_svc.delete_worktree(primary_wt.id)

        # 多仓协调创建同名分支 Worktree
        created_multi = await git_svc.create_worktree(
            project.id,
            branch="feat/coordinated",
            base_branch="main",
            create_branch=True,
            repo_rel_paths=["sub-a", "sub-b"],
            display_name="Sync Feature",
            emoji="wrench",
            owner_bot_id=bot_a.id,
        )
        assert len(created_multi) == 2
        assert {wt.repo_rel_path for wt in created_multi} == {"sub-a", "sub-b"}
        assert all(wt.owner_bot_id == bot_a.id for wt in created_multi)
        for wt in created_multi:
            assert await asyncio.to_thread(_is_file, Path(wt.path, ".git"))

        # hide_bot_workspaces=True 过滤归属 Bot 的 Worktree
        user_only, _, _ = await git_svc.list_worktrees(project.id, hide_bot_workspaces=True)
        assert [wt.id for wt in user_only] == [primary_wt.id]
        all_wts, _, _ = await git_svc.list_worktrees(project.id, hide_bot_workspaces=False)
        assert len(all_wts) == 3

        # 底层 git worktree list --porcelain 校验
        raw_wts = await git_svc.list_git_worktrees(project.id, repo_rel_path="sub-a")
        assert any(item.branch == "feat/coordinated" for item in raw_wts)

        # 元数据 PATCH 与乐观锁 409
        wt_a = created_multi[0]
        updated = await git_svc.update_worktree(
            wt_a.id,
            expected_revision=wt_a.revision,
            display_name="API Worktree",
            emoji="rocket",
            pr_url="https://github.com/LunaY77/ello/pull/24",
            notes_md="Track nested sync",
            kanban_status="in_review",
        )
        assert updated.display_name == "API Worktree"
        assert updated.pr_url == "https://github.com/LunaY77/ello/pull/24"
        assert updated.notes_md == "Track nested sync"
        assert updated.kanban_status == "in_review"
        with pytest.raises(RevisionConflictError):
            await git_svc.update_worktree(wt_a.id, expected_revision=wt_a.revision, display_name="Stale")

        # Sleep / Wake 钩子与状态切换
        slept = await git_svc.sleep_worktree(wt_a.id)
        assert slept.sleep_state == "sleeping"
        assert slept_ids == [wt_a.id]
        woken = await git_svc.wake_worktree(wt_a.id)
        assert woken.sleep_state == "active"

        # 零中断 Handover 同时原子更新 Worktree.owner_bot_id 与绑定会话
        proj_sess = await sess_repo.create(
            session_kind="project",
            bot_id=bot_a.id,
            harness_id="native",
            project_id=project.id,
            worktree_id=wt_a.id,
            title="Active task",
        )
        handover = await git_svc.handover_worktree(
            wt_a.id,
            target_bot_id=bot_b.id,
            instruction="finish before release",
            harness_policy="switch_on_next_turn",
        )
        assert handover.worktree.owner_bot_id == bot_b.id
        assert handover.transferred_session_ids == [proj_sess.id]
        sess_after = await sess_repo.get(proj_sess.id)
        assert sess_after is not None
        assert sess_after.bot_id == bot_b.id
        assert sess_after.pending_harness_switch == "claude"

        # 脏工作区拒绝删除，显式 force=True 允许删除并清理分支
        (Path(wt_a.path) / "dirty.txt").write_text("uncommitted\n", encoding="utf-8")
        with pytest.raises(WorktreeDirtyError):
            await git_svc.delete_worktree(wt_a.id, force=False)
        assert await asyncio.to_thread(_is_dir, Path(wt_a.path))

        await git_svc.delete_worktree(wt_a.id, force=True, delete_branch=True)
        assert not await asyncio.to_thread(_path_exists, Path(wt_a.path))
        assert await git_svc.prune_worktrees(project.id) == ["", "sub-a", "sub-b"]
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()


async def test_five_dimension_diff_exclude_tests_binary_and_2mb_truncation(tmp_path: Path) -> None:
    db, browser, git_svc, hub = await _make_env(tmp_path)
    try:
        bot = await BotRepository(db).create(name="diff-bot")
        repo = tmp_path / "diff-repo"
        init_sha = await _init_repo(repo, branch="main")
        (repo / "src").mkdir()
        (repo / "tests").mkdir()
        (repo / "src" / "app.py").write_text("def greet():\n    return 'v1'\n", encoding="utf-8")
        (repo / "tests" / "test_app.py").write_text("def test_greet():\n    assert True\n", encoding="utf-8")
        await _git(repo, "add", ".")
        await _git(repo, "commit", "-m", "feat: base files")

        project = await git_svc.register_project(root_path=str(repo))
        created = await git_svc.create_worktree(project.id, branch="feat/diff-test", base_branch="main")
        wt = created[0]
        wt_path = Path(wt.path)

        # 分支提交 1
        (wt_path / "src" / "app.py").write_text("def greet():\n    return 'r2'\n", encoding="utf-8")
        (wt_path / "tests" / "test_app.py").write_text(
            "def test_greet():\n    assert 'r2' == 'r2'\n",
            encoding="utf-8",
        )
        await _git(wt_path, "add", ".")
        commit_1 = await _git(wt_path, "commit", "-m", "feat: bump to r2")
        _ = commit_1
        commit_1_sha = await _git(wt_path, "rev-parse", "HEAD")

        # Turn 1 checkpoint -> 编辑 -> Turn 2 checkpoint -> 再次编辑
        cp_turn1 = await git_svc.create_checkpoint(wt.id, message="turn-1")
        (wt_path / "src" / "app.py").write_text("def greet():\n    return 'v3'\n", encoding="utf-8")
        cp_turn2 = await git_svc.create_checkpoint(wt.id, message="turn-2")
        (wt_path / "src" / "app.py").write_text("def greet():\n    return 'v4'\n", encoding="utf-8")
        (wt_path / "src" / "extra.py").write_text("x = 1\n", encoding="utf-8")
        (wt_path / "src" / "extra.test.ts").write_text("expect(1).toBe(1)\n", encoding="utf-8")
        (wt_path / "asset.bin").write_bytes(b"\x89PNG\r\n\x1a\n\x00\x00\x00\x01binary")
        (wt_path / "huge.log").write_bytes(b"a" * (MAX_DIFF_FILE_BYTES + 4096))

        sess = await SessionRepository(db).create(
            session_kind="project",
            bot_id=bot.id,
            harness_id="native",
            project_id=project.id,
            worktree_id=wt.id,
        )
        node_repo = SessionNodeRepository(db)
        n1 = await node_repo.append(
            session_id=sess.id,
            seq=1,
            kind="item",
            role="user",
            run_id="run_turn_1",
            git_checkpoint_ref=cp_turn1.checkpoint_ref,
            has_file_changes=True,
            byte_offset=0,
            byte_length=10,
        )
        n2 = await node_repo.append(
            session_id=sess.id,
            seq=2,
            kind="item",
            role="user",
            run_id="run_turn_2",
            git_checkpoint_ref=cp_turn2.checkpoint_ref,
            has_file_changes=True,
            byte_offset=10,
            byte_length=10,
        )
        assert n2.node_id != n1.node_id

        # 维度 1: uncommitted（含未跟踪、二进制、>2MB 截断与 exclude_tests）
        diff_uncomm = await git_svc.get_diff(wt.id, scope="uncommitted", exclude_tests=True, include_hunks=True)
        by_path = {f.path: f for f in diff_uncomm.files}
        assert "src/extra.test.ts" not in by_path
        assert diff_uncomm.excluded_test_files == 1
        assert by_path["asset.bin"].is_binary is True
        assert by_path["asset.bin"].hunks == []
        assert by_path["huge.log"].truncated is True
        assert by_path["huge.log"].hunks == []
        assert by_path["src/app.py"].hunks != []
        assert any(ln.kind == "add" and "v4" in ln.text for ln in by_path["src/app.py"].hunks[0].lines)
        assert by_path["src/extra.py"].status == "untracked"

        # 维度 2: branch（相对 main + exclude_tests=True 过滤 test_app.py 与 extra.test.ts）
        diff_branch = await git_svc.get_diff(wt.id, scope="branch", base_ref="main", exclude_tests=True)
        branch_paths = {f.path for f in diff_branch.files}
        assert "src/app.py" in branch_paths
        assert "tests/test_app.py" not in branch_paths
        assert diff_branch.excluded_test_files == 2
        # 默认不传 path 且 include_hunks=False 时懒加载不返 Hunk
        assert all(f.hunks == [] for f in diff_branch.files)

        # 维度 3: latest_turn（相对 cp_turn2，显示 v3 -> v4）
        diff_latest = await git_svc.get_diff(wt.id, scope="latest_turn", path="src/app.py")
        assert len(diff_latest.files) == 1
        latest_lines = diff_latest.files[0].hunks[0].lines
        assert any(ln.kind == "del" and "v3" in ln.text for ln in latest_lines)
        assert any(ln.kind == "add" and "v4" in ln.text for ln in latest_lines)

        # 维度 4: turn:{node_id} 与 turn:{run_id}（仅包含 turn 1 -> turn 2 区间：r2 -> v3）
        diff_turn1 = await git_svc.get_diff(wt.id, scope=f"turn:{n1.node_id}", path="src/app.py")
        turn1_lines = diff_turn1.files[0].hunks[0].lines
        assert any(ln.kind == "del" and "r2" in ln.text for ln in turn1_lines)
        assert any(ln.kind == "add" and "v3" in ln.text for ln in turn1_lines)

        diff_by_run = await git_svc.get_diff(wt.id, scope="turn:run_turn_1", path="src/app.py")
        assert diff_by_run.base_ref == cp_turn1.checkpoint_ref
        assert diff_by_run.target_ref == cp_turn2.checkpoint_ref

        # 维度 5: commit:{sha}（含常规提交与根提交）
        diff_commit = await git_svc.get_diff(wt.id, scope=f"commit:{commit_1_sha}", exclude_tests=True)
        assert [f.path for f in diff_commit.files] == ["src/app.py"]
        assert diff_commit.excluded_test_files == 1

        diff_root = await git_svc.get_diff(wt.id, scope=f"commit:{init_sha}")
        assert [f.path for f in diff_root.files] == ["README.md"]

        # 路径遍历逃逸拦截
        with pytest.raises(PathAccessDeniedError):
            await git_svc.get_diff(wt.id, scope="uncommitted", path="../outside")
        with pytest.raises(PathAccessDeniedError):
            await git_svc.get_status(wt.id, repo_path="../outside")
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()


async def test_commit_merge_coauthor_stripping_and_d4_checkpoint_restore(tmp_path: Path) -> None:
    db, browser, git_svc, hub = await _make_env(tmp_path)
    try:
        repo = tmp_path / "coauthor-repo"
        await _init_repo(repo, branch="main")
        (repo / "code.py").write_text("v = 1\n", encoding="utf-8")
        await _git(repo, "add", "code.py")
        await _git(repo, "commit", "-m", "feat: base code")

        project = await git_svc.register_project(root_path=str(repo))
        wts, _, _ = await git_svc.list_worktrees(project.id)
        primary = wts[0]

        # 1. Stage / Unstage / Commit 默认剥离 AI Co-Authored-By 并保留人类协作者
        (repo / "code.py").write_text("v = 2\n", encoding="utf-8")
        staged = await git_svc.stage_files(primary.id, paths=["code.py"])
        assert [e.path for e in staged.staged] == ["code.py"]

        unstaged = await git_svc.unstage_files(primary.id, paths=["code.py"])
        assert unstaged.staged == []
        assert [e.path for e in unstaged.unstaged] == ["code.py"]

        await git_svc.stage_files(primary.id, all_files=True)
        commit_res = await git_svc.commit(
            primary.id,
            message=(
                "feat: refine core logic\n\n"
                "Co-Authored-By: Claude Opus 4 <noreply@anthropic.com>\n"
                "Co-Authored-By: GitHub Copilot <copilot@github.com>\n"
                "Co-Authored-By: Alice Engineer <alice@example.com>\n"
            ),
        )
        assert commit_res.stripped_coauthors_count == 2
        actual_msg = await _git(repo, "log", "-1", "--format=%B")
        assert "Claude" not in actual_msg
        assert "Copilot" not in actual_msg
        assert "Co-Authored-By: Alice Engineer <alice@example.com>" in actual_msg

        # 2. Squash Merge 自动剥离来源分支提交中的 AI Co-Authored-By
        await _git(repo, "checkout", "-b", "feat/agent-branch")
        (repo / "feature.py").write_text("enabled = True\n", encoding="utf-8")
        await _git(repo, "add", "feature.py")
        await _git(
            repo,
            "commit",
            "-m",
            "feat: agent work\n\nCo-Authored-By: Antigravity Bot <noreply@ello.dev>\n"
            "Co-Authored-By: Bob Human <bob@example.com>",
        )
        await _git(repo, "checkout", "main")
        merge_res = await git_svc.merge(primary.id, source_branch="feat/agent-branch", strategy="squash")
        assert merge_res.stripped_coauthors_count >= 1
        squash_log = await _git(repo, "log", "-1", "--format=%B")
        assert "Antigravity" not in squash_log
        assert "Bob Human" in squash_log

        # 3. 冲突合并返回 409 GIT_MERGE_CONFLICT 与冲突文件列表
        await _git(repo, "checkout", "-b", "feat/conflict-branch")
        (repo / "code.py").write_text("v = 'branch'\n", encoding="utf-8")
        await _git(repo, "add", "code.py")
        await _git(repo, "commit", "-m", "feat: branch edit")
        await _git(repo, "checkout", "main")
        (repo / "code.py").write_text("v = 'main'\n", encoding="utf-8")
        await _git(repo, "add", "code.py")
        await _git(repo, "commit", "-m", "feat: main edit")

        with pytest.raises(GitCommandError) as exc_info:
            await git_svc.merge(primary.id, source_branch="feat/conflict-branch", strategy="merge", no_ff=True)
        assert exc_info.value.error_code == "GIT_MERGE_CONFLICT"
        assert exc_info.value.http_status == 409
        assert exc_info.value.details.get("conflicted_files") == ["code.py"]
        await _git(repo, "merge", "--abort")

        # 4. D4 轻量非侵入 git stash create Checkpoint 与可撤回 Restore
        head_before = await _git(repo, "rev-parse", "HEAD")
        (repo / "code.py").write_text("v = 'staged_pre_turn'\n", encoding="utf-8")
        await _git(repo, "add", "code.py")
        (repo / "README.md").write_text("unstaged pre-turn edit\n", encoding="utf-8")

        cp = await git_svc.create_checkpoint(primary.id, message="before-turn")
        assert cp.has_local_changes is True
        assert await _git(repo, "stash", "list") == ""
        assert await _git(repo, "rev-parse", "HEAD") == head_before

        # 模拟 Agent 在本轮修改并覆盖工作区
        (repo / "code.py").write_text("v = 'broken_by_agent'\n", encoding="utf-8")
        (repo / "README.md").write_text("corrupted\n", encoding="utf-8")

        restored = await git_svc.restore_checkpoint(primary.id, checkpoint_ref=cp.checkpoint_ref, create_backup=True)
        assert restored.backup_checkpoint_ref is not None
        assert (repo / "code.py").read_text(encoding="utf-8") == "v = 'staged_pre_turn'\n"
        assert (repo / "README.md").read_text(encoding="utf-8") == "unstaged pre-turn edit\n"
        assert await _git(repo, "rev-parse", "HEAD") == head_before
        assert await _git(repo, "stash", "list") == ""

        # 通过 backup_checkpoint_ref 撤销代码回滚（Restore）
        undone = await git_svc.restore_checkpoint(
            primary.id,
            checkpoint_ref=restored.backup_checkpoint_ref,
            create_backup=False,
        )
        assert undone.restored_ref == restored.backup_checkpoint_ref
        assert (repo / "code.py").read_text(encoding="utf-8") == "v = 'broken_by_agent'\n"

        # 5. 洁净的 2-parent 普通 Merge Commit Checkpoint 回滚不应误读第 2 父提交为 stash 索引
        await git_svc.stage_files(primary.id, all_files=True)
        await git_svc.commit(primary.id, message="chore: save state before merge")
        await _git(repo, "checkout", "-b", "feat/clean-side")
        (repo / "side.py").write_text("side = 1\n", encoding="utf-8")
        await _git(repo, "add", "side.py")
        await _git(repo, "commit", "-m", "feat: side file")
        await _git(repo, "checkout", "main")
        (repo / "main_only.py").write_text("main_only = 1\n", encoding="utf-8")
        await _git(repo, "add", "main_only.py")
        await _git(repo, "commit", "-m", "feat: main file")
        merge_clean = await git_svc.merge(primary.id, source_branch="feat/clean-side", strategy="merge", no_ff=True)
        assert merge_clean.fast_forward is False

        cp_merge = await git_svc.create_checkpoint(primary.id, message="clean-merge-head")
        assert cp_merge.has_local_changes is False
        assert cp_merge.checkpoint_ref == merge_clean.commit_sha

        (repo / "main_only.py").write_text("corrupted = 999\n", encoding="utf-8")
        await git_svc.restore_checkpoint(primary.id, checkpoint_ref=cp_merge.checkpoint_ref, create_backup=False)
        assert (repo / "main_only.py").read_text(encoding="utf-8") == "main_only = 1\n"
        status_after_merge_restore = await git_svc.get_status(primary.id)
        assert status_after_merge_restore.is_clean is True
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()


async def test_checkpoint_succeeds_without_git_user_identity(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """无全局/本地 user.name 与 user.email 时，create_checkpoint 与 restore_checkpoint 仍通过兜底身份成功执行。"""
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", "/dev/null")
    monkeypatch.setenv("GIT_CONFIG_SYSTEM", "/dev/null")
    monkeypatch.setenv("GIT_CONFIG_PARAMETERS", "'user.useConfigOnly=true'")
    monkeypatch.delenv("GIT_AUTHOR_NAME", raising=False)
    monkeypatch.delenv("GIT_AUTHOR_EMAIL", raising=False)
    monkeypatch.delenv("GIT_COMMITTER_NAME", raising=False)
    monkeypatch.delenv("GIT_COMMITTER_EMAIL", raising=False)

    db, browser, git_svc, hub = await _make_env(tmp_path)
    try:
        repo = tmp_path / "no-ident-repo"
        await asyncio.to_thread(_mkdir_p, repo)
        await _git(repo, "init", "-b", "main")
        (repo / "app.py").write_text("v = 1\n", encoding="utf-8")
        await _git(repo, "add", "app.py")
        # 仅初始提交通过环境变量显式提供作者，仓库本地 config 不写入 user.name / user.email
        await _git(repo, "commit", "-m", "chore: seed without local config")

        project = await git_svc.register_project(root_path=str(repo))
        wts, _, _ = await git_svc.list_worktrees(project.id)
        primary = wts[0]

        (repo / "app.py").write_text("v = 2\n", encoding="utf-8")
        cp = await git_svc.create_checkpoint(primary.id, message="ci-no-ident")
        assert cp.has_local_changes is True

        (repo / "app.py").write_text("v = 3\n", encoding="utf-8")
        restored = await git_svc.restore_checkpoint(primary.id, checkpoint_ref=cp.checkpoint_ref, create_backup=True)
        assert restored.backup_checkpoint_ref is not None
        assert (repo / "app.py").read_text(encoding="utf-8") == "v = 2\n"
    finally:
        await browser.aclose()
        await hub.close()
        await db.close()
