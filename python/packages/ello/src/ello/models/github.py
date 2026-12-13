# pyright: strict
"""GitHub 对象实时状态快照 ORM 模型：`github_object_snapshots`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, Index, Integer, Text, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base


class GitHubObjectSnapshotRow(Base):
    """GitHub PR / Issue 实时状态快照表（记录状态、合并冲突、CI 汇总、ETag 与同步时间）。"""

    __tablename__ = "github_object_snapshots"
    __table_args__ = (
        CheckConstraint("kind IN ('pr', 'issue')", name="ck_github_object_snapshots_kind"),
        CheckConstraint(
            "state IN ('draft', 'open', 'merged', 'closed')",
            name="ck_github_object_snapshots_state",
        ),
        CheckConstraint(
            "mergeable IN ('mergeable', 'conflicted', 'unknown')",
            name="ck_github_object_snapshots_mergeable",
        ),
        CheckConstraint(
            "ci_status IN ('passed', 'failed', 'pending', 'neutral')",
            name="ck_github_object_snapshots_ci_status",
        ),
        CheckConstraint("number >= 1", name="ck_github_object_snapshots_number"),
        CheckConstraint("unresolved_threads >= 0", name="ck_github_object_snapshots_unresolved"),
        UniqueConstraint("host", "owner", "repo", "kind", "number", name="uq_github_object_snapshots_ref"),
        Index("idx_github_snapshots_repo_number", "owner", "repo", "number"),
        Index("idx_github_snapshots_synced_at", "synced_at"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    host: Mapped[str] = mapped_column(Text, nullable=False, default="github.com", server_default="github.com")
    owner: Mapped[str] = mapped_column(Text, nullable=False)
    repo: Mapped[str] = mapped_column(Text, nullable=False)
    kind: Mapped[str] = mapped_column(Text, nullable=False, default="pr", server_default="pr")
    number: Mapped[int] = mapped_column(Integer, nullable=False)
    title: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    url: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    state: Mapped[str] = mapped_column(Text, nullable=False, default="open", server_default="open")
    mergeable: Mapped[str] = mapped_column(Text, nullable=False, default="unknown", server_default="unknown")
    ci_status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    ci_summary: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    unresolved_threads: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    head_sha: Mapped[str | None] = mapped_column(Text, nullable=True)
    base_branch: Mapped[str | None] = mapped_column(Text, nullable=True)
    etag: Mapped[str | None] = mapped_column(Text, nullable=True)
    synced_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = ["GitHubObjectSnapshotRow"]
