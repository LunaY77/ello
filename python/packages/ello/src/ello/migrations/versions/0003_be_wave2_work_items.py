# pyright: strict
"""BE-Wave 2 增量迁移：创建 `work_items`、`work_item_comments`、`work_item_links` 与 `item_dependencies`。

Revision ID: 0003_be_wave2_work_items
Revises: 0002_be_wave1_schema
Create Date: 2026-12-06 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0003_be_wave2_work_items"
down_revision: str | Sequence[str] | None = "0002_be_wave1_schema"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """创建跨 Bot 工作项域 4 张规范化表及必要索引。"""
    op.create_table(
        "work_items",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("parent_item_id", sa.Text(), nullable=True),
        sa.Column("depth", sa.Integer(), server_default="1", nullable=False),
        sa.Column("owner_bot_id", sa.Text(), nullable=False),
        sa.Column("origin_bot_id", sa.Text(), nullable=True),
        sa.Column("project_id", sa.Text(), nullable=True),
        sa.Column("worktree_id", sa.Text(), nullable=True),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("swarm_task_id", sa.Text(), nullable=True),
        sa.Column("title", sa.Text(), nullable=False),
        sa.Column("description", sa.Text(), server_default="", nullable=False),
        sa.Column("done_means", sa.Text(), server_default="", nullable=False),
        sa.Column("status", sa.Text(), server_default="planned", nullable=False),
        sa.Column("waiting_note", sa.Text(), nullable=True),
        sa.Column("priority", sa.Text(), server_default="p2", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.Column("closed_at", sa.Text(), nullable=True),
        sa.CheckConstraint("depth >= 1 AND depth <= 3", name="ck_work_items_depth"),
        sa.CheckConstraint(
            "status IN ('planned', 'in_progress', 'needs_you', 'waiting', 'done', 'cancelled')",
            name="ck_work_items_status",
        ),
        sa.CheckConstraint("priority IN ('p0', 'p1', 'p2', 'p3')", name="ck_work_items_priority"),
        sa.ForeignKeyConstraint(["parent_item_id"], ["work_items.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["owner_bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["origin_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["swarm_task_id"], ["swarm_tasks.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_work_items_keyset",
        "work_items",
        [sa.text("updated_at DESC"), sa.text("id DESC")],
        unique=False,
    )
    op.create_index(
        "idx_work_items_owner_status",
        "work_items",
        ["owner_bot_id", "status", sa.text("updated_at DESC")],
        unique=False,
    )
    op.create_index(
        "idx_work_items_parent",
        "work_items",
        ["parent_item_id", sa.text("created_at ASC")],
        unique=False,
    )
    op.create_index(
        "idx_work_items_swarm_task",
        "work_items",
        ["swarm_task_id"],
        unique=False,
        sqlite_where=sa.text("swarm_task_id IS NOT NULL"),
    )

    op.create_table(
        "work_item_comments",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("item_id", sa.Text(), nullable=False),
        sa.Column("author_kind", sa.Text(), nullable=False),
        sa.Column("author_bot_id", sa.Text(), nullable=True),
        sa.Column("body", sa.Text(), nullable=False),
        sa.Column("attachments_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "author_kind IN ('user', 'bot', 'system')",
            name="ck_work_item_comments_author_kind",
        ),
        sa.ForeignKeyConstraint(["item_id"], ["work_items.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["author_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_work_item_comments_item_created",
        "work_item_comments",
        ["item_id", sa.text("created_at ASC"), sa.text("id ASC")],
        unique=False,
    )

    op.create_table(
        "work_item_links",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("item_id", sa.Text(), nullable=False),
        sa.Column("link_kind", sa.Text(), nullable=False),
        sa.Column("target_ref", sa.Text(), nullable=False),
        sa.Column("inbox_item_id", sa.Text(), nullable=True),
        sa.Column("label", sa.Text(), server_default="", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "link_kind IN ('session', 'inbox_item', 'swarm_task', 'swarm_dispatch', "
            "'github_pr', 'github_issue', 'browser_tab', 'url')",
            name="ck_work_item_links_kind",
        ),
        sa.ForeignKeyConstraint(["item_id"], ["work_items.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["inbox_item_id"], ["inbox_items.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_work_item_links_item_created",
        "work_item_links",
        ["item_id", sa.text("created_at ASC")],
        unique=False,
    )
    op.create_index(
        "idx_work_item_links_inbox_item",
        "work_item_links",
        ["inbox_item_id"],
        unique=False,
        sqlite_where=sa.text("inbox_item_id IS NOT NULL"),
    )

    op.create_table(
        "item_dependencies",
        sa.Column("item_id", sa.Text(), nullable=False),
        sa.Column("depends_on_item_id", sa.Text(), nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("item_id <> depends_on_item_id", name="ck_item_dependencies_no_self"),
        sa.ForeignKeyConstraint(["item_id"], ["work_items.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["depends_on_item_id"], ["work_items.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("item_id", "depends_on_item_id"),
    )
    op.create_index(
        "idx_item_dependencies_depends_on",
        "item_dependencies",
        ["depends_on_item_id"],
        unique=False,
    )


def downgrade() -> None:
    """回滚工作项域 4 张表与索引。"""
    op.drop_index("idx_item_dependencies_depends_on", table_name="item_dependencies")
    op.drop_table("item_dependencies")
    op.drop_index("idx_work_item_links_inbox_item", table_name="work_item_links")
    op.drop_index("idx_work_item_links_item_created", table_name="work_item_links")
    op.drop_table("work_item_links")
    op.drop_index("idx_work_item_comments_item_created", table_name="work_item_comments")
    op.drop_table("work_item_comments")
    op.drop_index("idx_work_items_swarm_task", table_name="work_items")
    op.drop_index("idx_work_items_parent", table_name="work_items")
    op.drop_index("idx_work_items_owner_status", table_name="work_items")
    op.drop_index("idx_work_items_keyset", table_name="work_items")
    op.drop_table("work_items")
