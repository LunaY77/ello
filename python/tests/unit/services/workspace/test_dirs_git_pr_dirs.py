# pyright: strict
"""DirectoryBrowser 安全目录浏览、symlink 逃逸拦截、500 项上限、并发 .git 识别、异步 clone 与 init 测试。"""

from __future__ import annotations

import asyncio
import os
from collections.abc import Mapping
from pathlib import Path
from typing import Any, cast

import pytest

from ello.services.realtime import RealtimeHub
from ello.services.workspace._common import (
    InvalidWorkspacePathError,
    PathAccessDeniedError,
    WorkspaceConflictError,
    run_subprocess,
)
from ello.services.workspace.dirs import DirectoryBrowser
from tests.unit.services.workspace._win_test_helpers import create_dir_link_or_junction


async def _git(cwd: Path, *args: str) -> str:
    env_extra = {
        "GIT_AUTHOR_NAME": "Tester",
        "GIT_AUTHOR_EMAIL": "tester@example.com",
        "GIT_COMMITTER_NAME": "Tester",
        "GIT_COMMITTER_EMAIL": "tester@example.com",
    }
    res = await run_subprocess(["git", *args], cwd=cwd, env_extra=env_extra)
    assert res.returncode == 0, f"git {args} failed: {res.stderr_text}"
    return res.stdout_text.strip()


def _mkdir_p(path: Path) -> None:
    path.mkdir(parents=True, exist_ok=True)


def _is_dir(path: Path) -> bool:
    return path.is_dir()


def _is_file(path: Path) -> bool:
    return path.is_file()


def _realpath_str(path: Path) -> str:
    return os.path.realpath(path)


async def _init_committed_repo(path: Path, branch: str = "main") -> None:
    await asyncio.to_thread(_mkdir_p, path)
    await _git(path, "init", "-b", branch)
    await _git(path, "config", "user.name", "Tester")
    await _git(path, "config", "user.email", "tester@example.com")
    (path / "README.md").write_text("# hello\n", encoding="utf-8")
    await _git(path, "add", "README.md")
    await _git(path, "commit", "-m", "chore: initial commit")


async def test_list_dirs_rejects_null_bytes_traversal_and_symlink_escapes(tmp_path: Path) -> None:
    allowed = tmp_path / "allowed"
    outside = tmp_path / "outside"
    allowed.mkdir()
    outside.mkdir()
    (allowed / "normal").mkdir()
    escape_link = allowed / "escape_link"
    create_dir_link_or_junction(escape_link, outside)

    browser = DirectoryBrowser(allowed_browse_roots=[allowed])

    with pytest.raises(InvalidWorkspacePathError):
        await browser.list_dirs(f"{allowed}\x00evil")

    with pytest.raises(InvalidWorkspacePathError):
        await browser.list_dirs("../outside")

    with pytest.raises(PathAccessDeniedError):
        await browser.list_dirs(f"{allowed}/../outside")

    with pytest.raises(PathAccessDeniedError):
        await browser.list_dirs(str(escape_link))

    listing = await browser.list_dirs(str(allowed))
    names = [entry.name for entry in listing.entries]
    assert names == ["normal"]
    assert listing.parent is None
    assert listing.roots == [await asyncio.to_thread(_realpath_str, allowed)]


async def test_list_dirs_exposes_top_level_navigable_roots_for_drive_switching(tmp_path: Path) -> None:
    """多根目录/Windows 多盘符场景下返回去重后的顶层可切换根目录，并将子目录根归并到上层盘符根。"""
    drive_c = tmp_path / "drive_c"
    user_home = drive_c / "Users" / "alice"
    drive_e = tmp_path / "drive_e"
    await asyncio.to_thread(_mkdir_p, user_home)
    await asyncio.to_thread(_mkdir_p, drive_e / "code")

    browser = DirectoryBrowser(allowed_browse_roots=[user_home, drive_c, drive_e])
    expected_roots = [
        await asyncio.to_thread(_realpath_str, drive_c),
        await asyncio.to_thread(_realpath_str, drive_e),
    ]
    listing_c = await browser.list_dirs(str(drive_c))
    assert listing_c.parent is None
    assert listing_c.roots == expected_roots

    listing_e = await browser.list_dirs(str(drive_e))
    assert listing_e.parent is None
    assert [e.name for e in listing_e.entries] == ["code"]
    assert listing_e.roots == expected_roots


async def test_list_dirs_caps_500_entries_and_detects_git_repos_and_worktrees(tmp_path: Path) -> None:
    root = tmp_path / "browse"
    root.mkdir()
    for i in range(505):
        (root / f"dir-{i:03d}").mkdir()

    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path])
    listing = await browser.list_dirs(str(root))
    assert len(listing.entries) == 500
    assert listing.truncated is True

    # 真实仓库 + 真实关联 Git Worktree（.git 文件）+ 普通目录并发检测
    detect_root = tmp_path / "detect"
    detect_root.mkdir()
    main_repo = detect_root / "alpha-repo"
    await _init_committed_repo(main_repo)
    wt_dir = detect_root / "beta-worktree"
    await _git(main_repo, "worktree", "add", "-b", "feat/wt", str(wt_dir))
    (detect_root / "gamma-plain").mkdir()

    detected = await browser.list_dirs(str(detect_root))
    by_name = {entry.name: entry for entry in detected.entries}
    assert by_name["alpha-repo"].is_git_repo is True
    assert by_name["alpha-repo"].is_git_worktree is False
    assert by_name["alpha-repo"].readable is True

    assert by_name["beta-worktree"].is_git_repo is True
    assert by_name["beta-worktree"].is_git_worktree is True

    assert by_name["gamma-plain"].is_git_repo is False
    assert by_name["gamma-plain"].is_git_worktree is False


async def test_init_repository_creates_real_git_repo_and_files(tmp_path: Path) -> None:
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path])
    res = await browser.init_repository(
        parent_dir=str(tmp_path),
        name="fresh-project",
        default_branch="main",
        create_gitignore=True,
        create_readme=True,
    )
    target = Path(res.path)
    assert await asyncio.to_thread(_is_dir, target)
    assert await asyncio.to_thread(_is_dir, target / ".git")
    assert await asyncio.to_thread(_is_file, target / ".gitignore")
    assert await asyncio.to_thread(_is_file, target / "README.md")
    assert res.created_files == [".gitignore", "README.md"]
    assert res.branch == "main"

    with pytest.raises(WorkspaceConflictError):
        await browser.init_repository(parent_dir=str(tmp_path), name="fresh-project")

    with pytest.raises(InvalidWorkspacePathError):
        await browser.init_repository(parent_dir=str(tmp_path), name="../escape")


async def test_async_clone_local_bare_repo_reports_sse_and_cleans_up(tmp_path: Path) -> None:
    src = tmp_path / "src-repo"
    await _init_committed_repo(src)
    bare = tmp_path / "remote.git"
    await _git(tmp_path, "clone", "--bare", str(src), str(bare))

    dest_parent = tmp_path / "clones"
    dest_parent.mkdir()
    hub = RealtimeHub()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path], hub=hub)

    registered_paths: list[str] = []

    async def _on_cloned(cloned_path: str, cloned_name: str, _bot_id: str | None) -> str:
        registered_paths.append(f"{cloned_name}:{cloned_path}")
        return "proj_cloned_1"

    try:
        sub = hub.subscribe_global()
        job = await browser.start_clone(
            git_url=str(bare),
            parent_dir=str(dest_parent),
            name="my-clone",
            on_cloned=_on_cloned,
        )
        assert job.status in ("queued", "running")
        done = await browser.wait_clone_job(job.job_id, timeout=15.0)
        assert done.status == "completed"
        assert done.progress_pct == 100
        assert done.project_id == "proj_cloned_1"
        assert await asyncio.to_thread(_is_file, Path(done.target_path, "README.md"))
        assert len(registered_paths) == 1
        assert browser.active_clone_count == 0

        events: list[str] = []
        while True:
            try:
                item = await asyncio.wait_for(sub.next_item(), timeout=0.05)
            except TimeoutError:
                break
            if item is None:
                break
            events.append(item.event)
        sub.close()
        assert "project.clone_completed" in events
    finally:
        await browser.aclose()
        await hub.close()


async def test_async_clone_classifies_auth_error_redacts_secret_and_disables_prompt(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    captured_env: dict[str, str] = {}
    captured_argv: list[str] = []

    class _FakeStderr:
        def __init__(self, payload: bytes) -> None:
            self._chunks = [
                b"Cloning into 'private'...\n",
                payload,
            ]

        async def read(self, _n: int) -> bytes:
            return self._chunks.pop(0) if self._chunks else b""

    class _FakeProc:
        def __init__(self, payload: bytes) -> None:
            self.stderr = _FakeStderr(payload)
            self.returncode: int | None = None

        async def wait(self) -> int:
            self.returncode = 128
            return 128

        def kill(self) -> None:
            self.returncode = -9

    async def _fake_exec(*argv: str, **kwargs: Any) -> _FakeProc:
        captured_argv.extend(argv)
        env = kwargs.get("env")
        if isinstance(env, Mapping):
            env_map = cast(Mapping[object, object], env)
            captured_env.update({k: v for k, v in env_map.items() if isinstance(k, str) and isinstance(v, str)})
        return _FakeProc(
            b"fatal: Authentication failed for 'https://alice:top-secret-token@github.com/org/private.git/'\n"
        )

    monkeypatch.setattr(asyncio, "create_subprocess_exec", _fake_exec)
    hub = RealtimeHub()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path], hub=hub)
    try:
        job = await browser.start_clone(
            git_url="https://alice:top-secret-token@github.com/org/private.git",
            parent_dir=str(tmp_path),
            name="private",
        )
        done = await browser.wait_clone_job(job.job_id, timeout=5.0)
        assert done.status == "failed"
        assert done.error_code == "auth_failed"
        assert done.error_message is not None
        assert "top-secret-token" not in done.git_url
        assert "top-secret-token" not in done.error_message
        assert captured_env.get("GIT_TERMINAL_PROMPT") == "0"
        assert Path(captured_argv[0]).stem.lower() == "git"
        assert captured_argv[1:4] == ["clone", "--progress", "--"]
    finally:
        await browser.aclose()
        await hub.close()


async def test_async_clone_rejects_unsafe_transport_and_option_injection(tmp_path: Path) -> None:
    outside = tmp_path / "outside-repo"
    outside.mkdir()
    allowed = tmp_path / "allowed"
    allowed.mkdir()
    browser = DirectoryBrowser(allowed_browse_roots=[allowed])

    with pytest.raises(PathAccessDeniedError):
        await browser.start_clone(git_url="ext::sh -c id", parent_dir=str(allowed))

    with pytest.raises(InvalidWorkspacePathError):
        await browser.start_clone(git_url="--upload-pack=sh", parent_dir=str(allowed))

    outside_real = await asyncio.to_thread(_realpath_str, outside)
    with pytest.raises(PathAccessDeniedError):
        await browser.start_clone(git_url=f"file://{outside_real}", parent_dir=str(allowed))
