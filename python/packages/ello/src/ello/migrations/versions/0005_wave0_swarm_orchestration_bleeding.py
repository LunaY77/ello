# pyright: strict
"""增量迁移：Wave 0 编排止血（队列上下文恢复、Run 超时/归属、Mailbox 防死循环与幂等投递表）。

Revision ID: 0005_wave0_swarm_orchestration_bleeding
Revises: 0004_be_wave3_bot_groups
Create Date: 2026-12-11 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0005_wave0_swarm_orchestration_bleeding"
down_revision: str | Sequence[str] | None = "0004_be_wave3_bot_groups"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """扩展 `runs` / `run_queue_items` / `bot_messages` 字段并创建 `mailbox_deliveries` 表。"""
    with op.batch_alter_table("runs") as batch_op:
        batch_op.add_column(sa.Column("swarm_id", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("dispatch_id", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("timeout_seconds", sa.Float(), nullable=True))
        batch_op.add_column(sa.Column("infra_retry_count", sa.Integer(), server_default="0", nullable=False))

    with op.batch_alter_table("run_queue_items") as batch_op:
        batch_op.add_column(sa.Column("trigger_kind", sa.Text(), server_default="user", nullable=False))
        batch_op.add_column(sa.Column("priority", sa.Integer(), server_default="100", nullable=False))
        batch_op.add_column(sa.Column("swarm_id", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("dispatch_id", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("traceparent", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("tracestate", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("not_before_at", sa.Text(), nullable=True))

    with op.batch_alter_table("bot_messages") as batch_op:
        batch_op.add_column(sa.Column("hop_count", sa.Integer(), server_default="0", nullable=False))
        batch_op.add_column(sa.Column("dedupe_key", sa.Text(), nullable=True))
        batch_op.add_column(sa.Column("awaits_answer", sa.Integer(), server_default="0", nullable=False))
        batch_op.add_column(sa.Column("expires_at", sa.Text(), nullable=True))

    op.create_table(
        "mailbox_deliveries",
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("message_id", sa.Text(), nullable=False),
        sa.Column("operation_id", sa.Text(), nullable=False),
        sa.Column("delivered_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["message_id"], ["bot_messages.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("session_id", "message_id"),
    )
    op.create_index("idx_mailbox_deliveries_message", "mailbox_deliveries", ["message_id"], unique=False)


def downgrade() -> None:
    """回滚 Wave 0 编排止血迁移。"""
    op.drop_index("idx_mailbox_deliveries_message", table_name="mailbox_deliveries")
    op.drop_table("mailbox_deliveries")

    with op.batch_alter_table("bot_messages") as batch_op:
        batch_op.drop_column("expires_at")
        batch_op.drop_column("awaits_answer")
        batch_op.drop_column("dedupe_key")
        batch_op.drop_column("hop_count")

    with op.batch_alter_table("run_queue_items") as batch_op:
        batch_op.drop_column("not_before_at")
        batch_op.drop_column("tracestate")
        batch_op.drop_column("traceparent")
        batch_op.drop_column("dispatch_id")
        batch_op.drop_column("swarm_id")
        batch_op.drop_column("priority")
        batch_op.drop_column("trigger_kind")

    with op.batch_alter_table("runs") as batch_op:
        batch_op.drop_column("infra_retry_count")
        batch_op.drop_column("timeout_seconds")
        batch_op.drop_column("dispatch_id")
        batch_op.drop_column("swarm_id")
