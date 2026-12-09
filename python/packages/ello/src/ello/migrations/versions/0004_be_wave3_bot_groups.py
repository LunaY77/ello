# pyright: strict
"""BE-Wave 3 增量迁移：创建 `bot_groups`、`bot_group_members` 与 `bot_group_messages`。

Revision ID: 0004_be_wave3_bot_groups
Revises: 0003_be_wave2_work_items
Create Date: 2026-12-09 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0004_be_wave3_bot_groups"
down_revision: str | Sequence[str] | None = "0003_be_wave2_work_items"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """创建多 Bot 群聊域 3 张规范化表及索引。"""
    op.create_table(
        "bot_groups",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("reply_policy_kind", sa.Text(), server_default="bot", nullable=False),
        sa.Column("reply_policy_bot_id", sa.Text(), nullable=True),
        sa.Column("muted", sa.Integer(), server_default="0", nullable=False),
        sa.Column("unread", sa.Integer(), server_default="0", nullable=False),
        sa.Column("last_message_at", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "reply_policy_kind IN ('bot', 'all', 'mentioned_only')",
            name="ck_bot_groups_reply_policy_kind",
        ),
        sa.CheckConstraint("muted IN (0, 1)", name="ck_bot_groups_muted"),
        sa.CheckConstraint("unread IN (0, 1)", name="ck_bot_groups_unread"),
        sa.ForeignKeyConstraint(["reply_policy_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_groups_activity",
        "bot_groups",
        [sa.text("last_message_at DESC"), sa.text("updated_at DESC"), sa.text("id DESC")],
        unique=False,
    )

    op.create_table(
        "bot_group_members",
        sa.Column("group_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("position", sa.Integer(), server_default="0", nullable=False),
        sa.Column("joined_at", sa.Text(), nullable=False),
        sa.CheckConstraint("position >= 0", name="ck_bot_group_members_position"),
        sa.ForeignKeyConstraint(["group_id"], ["bot_groups.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("group_id", "bot_id"),
    )
    op.create_index(
        "idx_bot_group_members_group_pos",
        "bot_group_members",
        ["group_id", sa.text("position ASC"), sa.text("joined_at ASC")],
        unique=False,
    )
    op.create_index(
        "idx_bot_group_members_bot",
        "bot_group_members",
        ["bot_id"],
        unique=False,
    )

    op.create_table(
        "bot_group_messages",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("group_id", sa.Text(), nullable=False),
        sa.Column("sender_kind", sa.Text(), nullable=False),
        sa.Column("sender_bot_id", sa.Text(), nullable=True),
        sa.Column("sender_name", sa.Text(), nullable=False),
        sa.Column("content", sa.Text(), nullable=False),
        sa.Column("reply_policy_json", sa.Text(), nullable=True),
        sa.Column("mentioned_bot_ids_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("status", sa.Text(), server_default="completed", nullable=False),
        sa.Column("error_message", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("sender_kind IN ('user', 'bot')", name="ck_bot_group_messages_sender_kind"),
        sa.CheckConstraint(
            "status IN ('pending', 'streaming', 'completed', 'failed')",
            name="ck_bot_group_messages_status",
        ),
        sa.ForeignKeyConstraint(["group_id"], ["bot_groups.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["sender_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_group_messages_group_created",
        "bot_group_messages",
        ["group_id", sa.text("created_at ASC"), sa.text("id ASC")],
        unique=False,
    )


def downgrade() -> None:
    """回滚多 Bot 群聊域 3 张表与索引。"""
    op.drop_index("idx_bot_group_messages_group_created", table_name="bot_group_messages")
    op.drop_table("bot_group_messages")
    op.drop_index("idx_bot_group_members_bot", table_name="bot_group_members")
    op.drop_index("idx_bot_group_members_group_pos", table_name="bot_group_members")
    op.drop_table("bot_group_members")
    op.drop_index("idx_bot_groups_activity", table_name="bot_groups")
    op.drop_table("bot_groups")
