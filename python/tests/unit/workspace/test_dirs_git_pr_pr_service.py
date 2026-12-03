# pyright: strict
"""PrService 异步 gh 封装、60s TTL 缓存、全量 PR 状态/CI Check 解析与优雅降级测试。"""

from __future__ import annotations

import asyncio
import json
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path

from ello.core.database import Database as V2Database
from ello.services.workspace._common import CommandResult, run_subprocess
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.git import GitService
from ello.services.workspace.pr import PrService


class _FakeClock:
    def __init__(self, start: float = 1000.0) -> None:
        self.now = start

    def __call__(self) -> float:
        return self.now

    def advance(self, seconds: float) -> None:
        self.now += seconds


async def _git(cwd: Path, *args: str) -> None:
    env_extra = {
        "GIT_AUTHOR_NAME": "Tester",
        "GIT_AUTHOR_EMAIL": "tester@example.com",
        "GIT_COMMITTER_NAME": "Tester",
        "GIT_COMMITTER_EMAIL": "tester@example.com",
    }
    res = await run_subprocess(["git", *args], cwd=cwd, env_extra=env_extra)
    assert res.returncode == 0, f"git {args} failed: {res.stderr_text}"


def _mkdir_p(path: Path) -> None:
    path.mkdir(parents=True, exist_ok=True)


async def _setup_repo_with_remote(tmp_path: Path, remote_url: str | None) -> tuple[V2Database, GitService, str]:
    repo_dir = tmp_path / "repo"
    await asyncio.to_thread(_mkdir_p, repo_dir)
    await _git(repo_dir, "init", "-b", "feat/pr-panel")
    await _git(repo_dir, "config", "user.name", "Tester")
    await _git(repo_dir, "config", "user.email", "tester@example.com")
    (repo_dir / "app.py").write_text("print('hi')\n", encoding="utf-8")
    await _git(repo_dir, "add", "app.py")
    await _git(repo_dir, "commit", "-m", "feat: init")
    if remote_url is not None:
        await _git(repo_dir, "remote", "add", "origin", remote_url)

    db = V2Database(tmp_path / "home", clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    browser = DirectoryBrowser(allowed_browse_roots=[tmp_path])
    git_svc = GitService(db, browser=browser)
    proj = await git_svc.register_project(root_path=str(repo_dir))
    wts, _, _ = await git_svc.list_worktrees(proj.id)
    assert len(wts) == 1
    return (db, git_svc, wts[0].id)


async def test_pr_service_parses_all_statuses_checks_and_enforces_60s_ttl_cache(tmp_path: Path) -> None:
    db, git_svc, wid = await _setup_repo_with_remote(tmp_path, "git@github.com:LunaY77/ello.git")
    clock = _FakeClock()
    calls: list[list[str]] = []

    sample_prs: list[dict[str, object]] = [
        {
            "number": 101,
            "title": "Draft workspace PR",
            "state": "OPEN",
            "isDraft": True,
            "url": "https://github.com/LunaY77/ello/pull/101",
            "headRefName": "feat/pr-panel",
            "baseRefName": "dev",
            "updatedAt": "2026-12-01T08:15:30Z",
            "statusCheckRollup": [
                {"name": "python-check", "conclusion": "SUCCESS", "detailsUrl": "https://ci/1"},
                {"name": "lint", "status": "IN_PROGRESS", "detailsUrl": "https://ci/2"},
                {"context": "legacy/status", "state": "FAILURE", "targetUrl": "https://ci/3"},
                {"name": "optional", "conclusion": "SKIPPED"},
            ],
        },
        {
            "number": 102,
            "title": "Open PR",
            "state": "OPEN",
            "isDraft": False,
            "url": "https://github.com/LunaY77/ello/pull/102",
            "headRefName": "feat/pr-panel",
            "baseRefName": "dev",
            "updatedAt": "2026-12-01T09:00:00Z",
            "statusCheckRollup": [{"name": "cancel-job", "conclusion": "CANCELLED"}],
        },
        {
            "number": 103,
            "title": "Merged PR",
            "state": "MERGED",
            "isDraft": False,
            "url": "https://github.com/LunaY77/ello/pull/103",
            "headRefName": "feat/pr-panel",
            "baseRefName": "dev",
            "updatedAt": "2026-11-30T12:00:00Z",
            "statusCheckRollup": [{"name": "neutral-job", "conclusion": "NEUTRAL"}],
        },
        {
            "number": 104,
            "title": "Closed PR",
            "state": "CLOSED",
            "isDraft": False,
            "url": "https://github.com/LunaY77/ello/pull/104",
            "headRefName": "feat/pr-panel",
            "baseRefName": "dev",
            "updatedAt": "2026-11-29T12:00:00Z",
            "statusCheckRollup": [],
        },
    ]

    async def _fake_runner(
        argv: Sequence[str],
        *,
        cwd: str | Path | None = None,
        env_extra: Mapping[str, str] | None = None,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> CommandResult:
        _ = (cwd, env_extra, stdin_data, timeout)
        calls.append(list(argv))
        return CommandResult(returncode=0, stdout=json.dumps(sample_prs).encode("utf-8"), stderr=b"")

    pr_svc = PrService(git_svc, cache_ttl_sec=60.0, runner=_fake_runner, clock=clock)
    try:
        first = await pr_svc.list_prs(wid)
        assert first.available is True
        assert first.reason is None
        assert first.cached is False
        assert len(calls) == 1
        assert calls[0][:3] == ["gh", "pr", "list"]
        assert "--head" in calls[0]
        assert [item.status for item in first.items] == ["draft", "open", "merged", "closed"]
        assert first.items[0].updated_at == "2026-12-01T08:15:30.000Z"
        assert [(c.name, c.status, c.url) for c in first.items[0].checks] == [
            ("python-check", "passed", "https://ci/1"),
            ("lint", "pending", "https://ci/2"),
            ("legacy/status", "failed", "https://ci/3"),
            ("optional", "skipped", None),
        ]
        assert first.items[1].checks[0].status == "cancelled"
        assert first.items[2].checks[0].status == "neutral"

        # TTL 60s 内命中缓存，不重复调用 gh
        clock.advance(30.0)
        second = await pr_svc.list_prs(wid)
        assert second.cached is True
        assert len(calls) == 1

        # refresh=True 强制穿透缓存
        refreshed = await pr_svc.list_prs(wid, refresh=True)
        assert refreshed.cached is False
        assert len(calls) == 2

        # 超过 60s 后 TTL 过期重新拉取
        clock.advance(61.0)
        expired = await pr_svc.list_prs(wid)
        assert expired.cached is False
        assert len(calls) == 3

        # invalidate 立即失效缓存
        pr_svc.invalidate(wid)
        after_inv = await pr_svc.list_prs(wid)
        assert after_inv.cached is False
        assert len(calls) == 4
    finally:
        await db.close()


async def test_pr_service_graceful_degradation_across_all_failure_modes(tmp_path: Path) -> None:
    # 1. 非 GitHub 仓库（GitLab）-> unsupported_provider（不调用 gh）
    db1, git1, wid1 = await _setup_repo_with_remote(tmp_path / "gl", "https://gitlab.com/org/repo.git")
    gh_invoked = False

    async def _should_not_run(
        argv: Sequence[str],
        *,
        cwd: str | Path | None = None,
        env_extra: Mapping[str, str] | None = None,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> CommandResult:
        nonlocal gh_invoked
        _ = (argv, cwd, env_extra, stdin_data, timeout)
        gh_invoked = True
        return CommandResult(0, b"[]", b"")

    try:
        res_gitlab = await PrService(git1, runner=_should_not_run).list_prs(wid1)
        assert res_gitlab.available is False
        assert res_gitlab.reason == "unsupported_provider"
        assert res_gitlab.items == []
        assert gh_invoked is False
    finally:
        await db1.close()

    # 2. GitHub 仓库但 gh 缺失 / 未登录 / 离线超时的全量优雅降级
    db2, git2, wid2 = await _setup_repo_with_remote(tmp_path / "gh", "https://github.com/LunaY77/ello.git")
    try:

        async def _missing_gh(
            argv: Sequence[str],
            *,
            cwd: str | Path | None = None,
            env_extra: Mapping[str, str] | None = None,
            stdin_data: bytes | None = None,
            timeout: float = 30.0,
        ) -> CommandResult:
            _ = (argv, cwd, env_extra, stdin_data, timeout)
            raise FileNotFoundError("gh not found")

        res_missing = await PrService(git2, runner=_missing_gh).list_prs(wid2)
        assert res_missing.available is False
        assert res_missing.reason == "gh_not_authenticated"
        assert res_missing.items == []

        async def _unauth_gh(
            argv: Sequence[str],
            *,
            cwd: str | Path | None = None,
            env_extra: Mapping[str, str] | None = None,
            stdin_data: bytes | None = None,
            timeout: float = 30.0,
        ) -> CommandResult:
            _ = (argv, cwd, env_extra, stdin_data, timeout)
            return CommandResult(1, b"", b"To get started with GitHub CLI, please run: gh auth login")

        res_unauth = await PrService(git2, runner=_unauth_gh).list_prs(wid2)
        assert res_unauth.available is False
        assert res_unauth.reason == "gh_not_authenticated"
        assert res_unauth.items == []

        async def _offline_gh(
            argv: Sequence[str],
            *,
            cwd: str | Path | None = None,
            env_extra: Mapping[str, str] | None = None,
            stdin_data: bytes | None = None,
            timeout: float = 30.0,
        ) -> CommandResult:
            _ = (argv, cwd, env_extra, stdin_data, timeout)
            raise TimeoutError("network timeout")

        res_offline = await PrService(git2, runner=_offline_gh).list_prs(wid2)
        assert res_offline.available is False
        assert res_offline.reason == "offline"
        assert res_offline.items == []

        async def _view_pr_runner(
            argv: Sequence[str],
            *,
            cwd: str | Path | None = None,
            env_extra: Mapping[str, str] | None = None,
            stdin_data: bytes | None = None,
            timeout: float = 30.0,
        ) -> CommandResult:
            _ = (cwd, env_extra, stdin_data, timeout)
            assert argv[:4] == ["gh", "pr", "view", "42"]
            payload: dict[str, object] = {
                "number": 42,
                "title": "Single PR",
                "state": "OPEN",
                "isDraft": False,
                "url": "https://github.com/LunaY77/ello/pull/42",
                "headRefName": "feat/pr-panel",
                "baseRefName": "dev",
                "updatedAt": "2026-12-01T10:00:00Z",
                "statusCheckRollup": [],
            }
            return CommandResult(0, json.dumps(payload).encode("utf-8"), b"")

        viewed = await PrService(git2, runner=_view_pr_runner).view_pr(wid2, 42)
        assert viewed.available is True
        assert len(viewed.items) == 1
        assert viewed.items[0].number == 42
    finally:
        await db2.close()
