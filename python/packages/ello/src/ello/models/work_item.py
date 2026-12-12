# pyright: strict
"""工作项域 ORM 模型：`work_items`、`work_item_comments`、`work_item_links` 与 `item_dependencies`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base


class WorkItemRow(Base):
    """跨 Bot 工作项主表（支持最多 3 层父子树与外键投影联动 `inbox_items`/`swarm_tasks`）。"""

    __tablename__ = "work_items"
    __table_args__ = (
        CheckConstraint("depth >= 1 AND depth <= 3", name="ck_work_items_depth"),
        CheckConstraint(
            "status IN ('planned', 'in_progress', 'needs_you', 'waiting', 'done', 'cancelled')",
            name="ck_work_items_status",
        ),
        CheckConstraint("priority IN ('p0', 'p1', 'p2', 'p3')", name="ck_work_items_priority"),
        Index("idx_work_items_keyset", text("updated_at DESC"), text("id DESC")),
        Index("idx_work_items_owner_status", "owner_bot_id", "status", text("updated_at DESC")),
        Index("idx_work_items_parent", "parent_item_id", text("created_at ASC")),
        Index(
            "idx_work_items_swarm_task",
            "swarm_task_id",
            sqlite_where=text("swarm_task_id IS NOT NULL"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    parent_item_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="RESTRICT"),
        nullable=True,
    )
    depth: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    owner_bot_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="RESTRICT"),
        nullable=False,
    )
    origin_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    project_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("projects.id", ondelete="SET NULL"),
        nullable=True,
    )
    worktree_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("worktrees.id", ondelete="SET NULL"),
        nullable=True,
    )
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    swarm_task_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("swarm_tasks.id", ondelete="SET NULL"),
        nullable=True,
    )
    title: Mapped[str] = mapped_column(Text, nullable=False)
    description: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    done_means: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="planned", server_default="planned")
    waiting_note: Mapped[str | None] = mapped_column(Text, nullable=True)
    priority: Mapped[str] = mapped_column(Text, nullable=False, default="p2", server_default="p2")
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)
    closed_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    verification_policy_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    latest_receipt_id: Mapped[str | None] = mapped_column(Text, nullable=True)


class WorkItemCommentRow(Base):
    """工作项进展与决策评论表。"""

    __tablename__ = "work_item_comments"
    __table_args__ = (
        CheckConstraint("author_kind IN ('user', 'bot', 'system')", name="ck_work_item_comments_author_kind"),
        Index("idx_work_item_comments_item_created", "item_id", text("created_at ASC"), text("id ASC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    item_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="CASCADE"),
        nullable=False,
    )
    author_kind: Mapped[str] = mapped_column(Text, nullable=False)
    author_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    body: Mapped[str] = mapped_column(Text, nullable=False)
    attachments_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class WorkItemLinkRow(Base):
    """工作项外部资源、审批项与会话关联表。"""

    __tablename__ = "work_item_links"
    __table_args__ = (
        CheckConstraint(
            "link_kind IN ('session', 'inbox_item', 'swarm_task', 'swarm_dispatch', "
            "'github_pr', 'github_issue', 'browser_tab', 'url')",
            name="ck_work_item_links_kind",
        ),
        Index("idx_work_item_links_item_created", "item_id", text("created_at ASC")),
        Index(
            "idx_work_item_links_inbox_item",
            "inbox_item_id",
            sqlite_where=text("inbox_item_id IS NOT NULL"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    item_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="CASCADE"),
        nullable=False,
    )
    link_kind: Mapped[str] = mapped_column(Text, nullable=False)
    target_ref: Mapped[str] = mapped_column(Text, nullable=False)
    inbox_item_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("inbox_items.id", ondelete="SET NULL"),
        nullable=True,
    )
    label: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class ItemDependencyRow(Base):
    """工作项 DAG 依赖边表（禁止自环 `item_id <> depends_on_item_id`）。"""

    __tablename__ = "item_dependencies"
    __table_args__ = (
        CheckConstraint("item_id <> depends_on_item_id", name="ck_item_dependencies_no_self"),
        Index("idx_item_dependencies_depends_on", "depends_on_item_id"),
    )

    item_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="CASCADE"),
        primary_key=True,
    )
    depends_on_item_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="CASCADE"),
        primary_key=True,
    )
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = [
    "ItemDependencyRow",
    "WorkItemCommentRow",
    "WorkItemLinkRow",
    "WorkItemRow",
]
