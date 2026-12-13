# pyright: strict
"""`github_object_snapshots` SQLite 持久化仓储、状态差分引擎与 Work Item 实时投影联动。"""

from __future__ import annotations

import hashlib
from collections.abc import Collection, Sequence
from dataclasses import dataclass
from typing import Literal, cast

from sqlalchemy import select

from ello.core.database import Database
from ello.core.logging import log
from ello.models import (
    ID_PREFIX_GITHUB_SNAPSHOT,
    GitHubCiStatus,
    GitHubMergeableState,
    GitHubObjectKind,
    GitHubObjectSnapshotRow,
    GitHubObjectState,
    WorkItemLinkRow,
    WorkItemRow,
    generate_id,
)
from ello.services.realtime.hub import RealtimeHub

from .guards import classify_github_actor_level
from .identity import parse_github_ref
from .models import GitHubLinkSnapshotView, GitHubNormalizedEvent

_ACTIVE_WORK_ITEM_STATUSES: tuple[str, ...] = ("planned", "in_progress", "waiting", "needs_you")


@dataclass(frozen=True, slots=True)
class SnapshotUpsertInput:
    """写入或局部刷新 `github_object_snapshots` 的强类型入参（`None` 字段更新时保留既有值）。"""

    host: str
    owner: str
    repo: str
    kind: GitHubObjectKind
    number: int
    title: str | None = None
    url: str | None = None
    state: GitHubObjectState | None = None
    mergeable: GitHubMergeableState | None = None
    ci_status: GitHubCiStatus | None = None
    ci_summary: str | None = None
    unresolved_threads: int | None = None
    head_sha: str | None = None
    base_branch: str | None = None
    etag: str | None = None


@dataclass(frozen=True, slots=True)
class TrackedGitHubTarget:
    """从活跃 Work Item 链接中发现的需要 L2 追踪的 GitHub 对象坐标。"""

    host: str
    owner: str
    repo: str
    kind: GitHubObjectKind
    number: int
    work_item_ids: tuple[str, ...]

    @property
    def subject(self) -> str:
        """返回规范 `owner/repo#number` 主体标识。"""
        return f"{self.owner}/{self.repo}#{self.number}"


def row_to_snapshot_view(row: GitHubObjectSnapshotRow) -> GitHubLinkSnapshotView:
    """将 ORM `GitHubObjectSnapshotRow` 转换为只读领域视图。"""
    return GitHubLinkSnapshotView(
        host=row.host,
        owner=row.owner,
        repo=row.repo,
        kind=cast(GitHubObjectKind, row.kind),
        number=row.number,
        title=row.title,
        url=row.url,
        state=cast(GitHubObjectState, row.state),
        mergeable=cast(GitHubMergeableState, row.mergeable),
        ci_status=cast(GitHubCiStatus, row.ci_status),
        ci_summary=row.ci_summary,
        unresolved_threads=row.unresolved_threads,
        head_sha=row.head_sha,
        base_branch=row.base_branch,
        synced_at=row.synced_at,
    )


def _make_state_key(*parts: str) -> str:
    raw = "|".join(parts)
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()[:20]


def diff_snapshot_to_events(
    previous: GitHubLinkSnapshotView | None,
    current: GitHubLinkSnapshotView,
    *,
    source: Literal["poller", "webhook"] = "poller",
    actor_id: str | None = None,
    actor_login: str | None = None,
    owner_github_id: str | None = None,
    whitelist_peer_ids: Collection[str] = (),
) -> list[GitHubNormalizedEvent]:
    """字段级状态差分：将快照跃迁合成为与 Webhook 完全同构的标准 GitHub 事件列表。"""
    if previous is None:
        return []

    events: list[GitHubNormalizedEvent] = []
    subject = f"{current.owner}/{current.repo}#{current.number}"
    sha_token = current.head_sha or "no-sha"

    def _append(event_type: str, state_suffix: str) -> None:
        state_key = _make_state_key(current.host, subject, event_type, state_suffix)
        actor_level = classify_github_actor_level(
            event_type=event_type,
            actor_id=actor_id,
            owner_github_id=owner_github_id,
            whitelist_peer_ids=whitelist_peer_ids,
        )
        events.append(
            GitHubNormalizedEvent(
                event_type=event_type,
                host=current.host,
                owner=current.owner,
                repo=current.repo,
                number=current.number,
                subject=subject,
                delivery_id=f"{source}:{state_key}",
                state_key=state_key,
                actor_id=actor_id,
                actor_login=actor_login,
                actor_level=actor_level,
                title=current.title,
                body=current.ci_summary,
                url=current.url,
                base_branch=current.base_branch,
                head_sha=current.head_sha,
                occurred_at=current.synced_at,
                source=source,
            )
        )

    # 1. PR 合入 / 关闭状态跃迁
    if previous.state != "merged" and current.state == "merged":
        _append("github.pr_merged", f"merged:{sha_token}")
    elif previous.state != "closed" and current.state == "closed":
        _append("github.pr_closed", f"closed:{sha_token}")

    # 2. 合并冲突状态跃迁
    if previous.mergeable != "conflicted" and current.mergeable == "conflicted":
        _append("github.pr_conflicted", f"conflicted:{sha_token}")

    # 3. CI 收敛终态跃迁（同一 head_sha 或新 head_sha 从 pending/不同态收敛至 passed/failed）
    ci_changed = previous.ci_status != current.ci_status or previous.head_sha != current.head_sha
    if ci_changed and current.ci_status == "passed":
        _append("github.ci_passed", f"ci_passed:{sha_token}")
        _append("github.ci_finished", f"ci_finished:passed:{sha_token}")
    elif ci_changed and current.ci_status == "failed":
        _append("github.ci_failed", f"ci_failed:{sha_token}")
        _append("github.ci_finished", f"ci_finished:failed:{sha_token}")

    return events


class GitHubSnapshotRepository:
    """`github_object_snapshots` 读写仓储，负责快照落库、关联 Work Item 发现与 RealtimeHub 广播。"""

    def __init__(self, db: Database, *, realtime: RealtimeHub | None = None) -> None:
        self._db = db
        self._realtime = realtime

    async def get_snapshot(
        self,
        *,
        host: str = "github.com",
        owner: str,
        repo: str,
        kind: GitHubObjectKind = "pr",
        number: int,
    ) -> GitHubLinkSnapshotView | None:
        """查询单个 GitHub 对象的最新快照。"""
        async with self._db.read_session() as session:
            stmt = select(GitHubObjectSnapshotRow).where(
                GitHubObjectSnapshotRow.host == host.strip().lower(),
                GitHubObjectSnapshotRow.owner == owner,
                GitHubObjectSnapshotRow.repo == repo,
                GitHubObjectSnapshotRow.kind == kind,
                GitHubObjectSnapshotRow.number == number,
            )
            row = (await session.execute(stmt)).scalar_one_or_none()
            return row_to_snapshot_view(row) if row is not None else None

    @staticmethod
    def _apply_partial_update(existing: GitHubObjectSnapshotRow, payload: SnapshotUpsertInput, now: str) -> None:
        """按局部刷新语义更新既有快照行（`None` 字段保持原值不被覆写）。"""
        if payload.title:
            existing.title = payload.title
        if payload.url:
            existing.url = payload.url
        for attr in ("state", "mergeable", "ci_status", "ci_summary", "head_sha", "base_branch", "etag"):
            val = getattr(payload, attr)
            if val is not None:
                setattr(existing, attr, val)
        if payload.unresolved_threads is not None:
            existing.unresolved_threads = max(0, payload.unresolved_threads)
        existing.synced_at = now
        existing.updated_at = now

    async def upsert_snapshot(
        self,
        payload: SnapshotUpsertInput,
        *,
        broadcast_work_items: bool = True,
    ) -> tuple[GitHubLinkSnapshotView | None, GitHubLinkSnapshotView]:
        """写入或更新快照并返回 `(previous_view, current_view)`；状态变化时广播 `work_item.updated`。"""
        now = self._db.now()
        norm_host = payload.host.strip().lower() or "github.com"
        previous: GitHubLinkSnapshotView | None = None

        async with self._db.uow() as uow:
            stmt = select(GitHubObjectSnapshotRow).where(
                GitHubObjectSnapshotRow.host == norm_host,
                GitHubObjectSnapshotRow.owner == payload.owner,
                GitHubObjectSnapshotRow.repo == payload.repo,
                GitHubObjectSnapshotRow.kind == payload.kind,
                GitHubObjectSnapshotRow.number == payload.number,
            )
            existing = (await uow.session.execute(stmt)).scalar_one_or_none()
            if existing is not None:
                previous = row_to_snapshot_view(existing)
                self._apply_partial_update(existing, payload, now)
                await uow.session.flush()
                current = row_to_snapshot_view(existing)
            else:
                row = GitHubObjectSnapshotRow(
                    id=generate_id(ID_PREFIX_GITHUB_SNAPSHOT),
                    host=norm_host,
                    owner=payload.owner,
                    repo=payload.repo,
                    kind=payload.kind,
                    number=payload.number,
                    title=payload.title or "",
                    url=payload.url or "",
                    state=payload.state or "open",
                    mergeable=payload.mergeable or "unknown",
                    ci_status=payload.ci_status or "pending",
                    ci_summary=payload.ci_summary or "",
                    unresolved_threads=max(0, payload.unresolved_threads or 0),
                    head_sha=payload.head_sha,
                    base_branch=payload.base_branch,
                    etag=payload.etag,
                    synced_at=now,
                    updated_at=now,
                )
                uow.session.add(row)
                await uow.session.flush()
                current = row_to_snapshot_view(row)

        if broadcast_work_items and self._has_meaningful_change(previous, current):
            await self._broadcast_linked_work_items(current)

        return previous, current

    @staticmethod
    def _has_meaningful_change(
        previous: GitHubLinkSnapshotView | None,
        current: GitHubLinkSnapshotView,
    ) -> bool:
        if previous is None:
            return True
        return (
            previous.state != current.state
            or previous.mergeable != current.mergeable
            or previous.ci_status != current.ci_status
            or previous.ci_summary != current.ci_summary
            or previous.unresolved_threads != current.unresolved_threads
            or previous.head_sha != current.head_sha
        )

    async def _broadcast_linked_work_items(self, snapshot: GitHubLinkSnapshotView) -> None:
        if self._realtime is None:
            return
        linked_items = await self.find_linked_work_items(
            host=snapshot.host,
            owner=snapshot.owner,
            repo=snapshot.repo,
            kind=snapshot.kind,
            number=snapshot.number,
        )
        for item_row in linked_items:
            scope = {"bot_id": item_row.owner_bot_id, "item_id": item_row.id}
            self._realtime.publish_global(
                "work_item",
                item_row.id,
                "updated",
                revision=item_row.revision,
                event="work_item.updated",
                scope=scope,
                payload={
                    "item_id": item_row.id,
                    "github_snapshot": snapshot.model_dump(mode="json"),
                },
            )
            log.debug(
                "已向关联 Work Item 广播 GitHub 快照变更",
                event_name="github_snapshot_work_item_broadcast",
                item_id=item_row.id,
                repo=f"{snapshot.owner}/{snapshot.repo}",
                number=snapshot.number,
                state=snapshot.state,
                ci_status=snapshot.ci_status,
            )

    async def find_linked_work_items(
        self,
        *,
        host: str,
        owner: str,
        repo: str,
        kind: GitHubObjectKind,
        number: int,
    ) -> list[WorkItemRow]:
        """查找通过 `work_item_links` 关联到目标 PR/Issue 的全部 Work Item。"""
        link_kind = "github_pr" if kind == "pr" else "github_issue"
        async with self._db.read_session() as session:
            rows = (
                await session.execute(
                    select(WorkItemRow, WorkItemLinkRow.target_ref)
                    .join(WorkItemLinkRow, WorkItemLinkRow.item_id == WorkItemRow.id)
                    .where(WorkItemLinkRow.link_kind == link_kind)
                )
            ).all()
        matched: list[WorkItemRow] = []
        seen_ids: set[str] = set()
        for item_row, target_ref in rows:
            parsed = parse_github_ref(target_ref, default_kind=kind)
            if parsed is None:
                continue
            ref_host, ref_owner, ref_repo, _ref_kind, ref_num = parsed
            if (
                ref_host.lower() == host.lower()
                and ref_owner.lower() == owner.lower()
                and ref_repo.lower() == repo.lower()
                and ref_num == number
                and item_row.id not in seen_ids
            ):
                seen_ids.add(item_row.id)
                matched.append(item_row)
        return matched

    async def list_active_work_item_targets(self) -> list[TrackedGitHubTarget]:
        """列出处于活跃状态（`planned/in_progress/waiting/needs_you`）的 Work Item 关联的全部 GitHub PR/Issue。"""
        async with self._db.read_session() as session:
            rows = (
                await session.execute(
                    select(WorkItemLinkRow.item_id, WorkItemLinkRow.link_kind, WorkItemLinkRow.target_ref)
                    .join(WorkItemRow, WorkItemRow.id == WorkItemLinkRow.item_id)
                    .where(
                        WorkItemRow.status.in_(_ACTIVE_WORK_ITEM_STATUSES),
                        WorkItemLinkRow.link_kind.in_(("github_pr", "github_issue")),
                    )
                )
            ).all()

        grouped: dict[tuple[str, str, str, GitHubObjectKind, int], list[str]] = {}
        for item_id, link_kind, target_ref in rows:
            default_kind: GitHubObjectKind = "pr" if link_kind == "github_pr" else "issue"
            parsed = parse_github_ref(target_ref, default_kind=default_kind)
            if parsed is None:
                continue
            key = (parsed[0].lower(), parsed[1], parsed[2], parsed[3], parsed[4])
            grouped.setdefault(key, [])
            if item_id not in grouped[key]:
                grouped[key].append(item_id)

        return [
            TrackedGitHubTarget(
                host=host,
                owner=owner,
                repo=repo,
                kind=kind,
                number=number,
                work_item_ids=tuple(item_ids),
            )
            for (host, owner, repo, kind, number), item_ids in grouped.items()
        ]

    async def load_snapshots_for_refs(
        self,
        refs: Sequence[tuple[str, str, str, GitHubObjectKind, int]],
    ) -> dict[tuple[str, str, str, GitHubObjectKind, int], GitHubLinkSnapshotView]:
        """按规范坐标批量加载快照映射（供 `WorkItemRepository` 零 N+1 水合）。"""
        if not refs:
            return {}
        numbers = sorted({ref[4] for ref in refs})
        async with self._db.read_session() as session:
            rows = list(
                (
                    await session.execute(
                        select(GitHubObjectSnapshotRow).where(GitHubObjectSnapshotRow.number.in_(numbers))
                    )
                )
                .scalars()
                .all()
            )
        wanted = {(h.lower(), o.lower(), r.lower(), k, n) for h, o, r, k, n in refs}
        result: dict[tuple[str, str, str, GitHubObjectKind, int], GitHubLinkSnapshotView] = {}
        for row in rows:
            lookup_key = (
                row.host.lower(),
                row.owner.lower(),
                row.repo.lower(),
                cast(GitHubObjectKind, row.kind),
                row.number,
            )
            if lookup_key in wanted:
                result[lookup_key] = row_to_snapshot_view(row)
        return result


__all__ = [
    "GitHubSnapshotRepository",
    "SnapshotUpsertInput",
    "TrackedGitHubTarget",
    "diff_snapshot_to_events",
    "row_to_snapshot_view",
]
