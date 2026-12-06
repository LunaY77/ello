# pyright: strict
"""BE-Wave 1 增量迁移：补齐 `idx_sessions_fork_origin` 索引与 `swarm_tasks.origin_bot_id`。

Revision ID: 0002_be_wave1_schema
Revises: 0001_initial
Create Date: 2026-12-06 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0002_be_wave1_schema"
down_revision: str | Sequence[str] | None = "0001_initial"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """添加分支聚合索引 `idx_sessions_fork_origin` 与 `swarm_tasks.origin_bot_id` 外键列。"""
    op.create_index(
        "idx_sessions_fork_origin",
        "sessions",
        ["forked_from_session_id", "forked_at_node_id"],
        unique=False,
    )
    if op.get_context().as_sql:
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL")
        return
    with op.batch_alter_table("swarm_tasks") as batch_op:
        batch_op.add_column(sa.Column("origin_bot_id", sa.Text(), nullable=True))
        batch_op.create_foreign_key(
            "fk_swarm_tasks_origin_bot_id",
            "bots",
            ["origin_bot_id"],
            ["id"],
            ondelete="SET NULL",
        )
    op.drop_index("idx_swarm_tasks_swarm_status", table_name="swarm_tasks")
    op.create_index(
        "idx_swarm_tasks_swarm_status",
        "swarm_tasks",
        ["swarm_id", "status", sa.text("updated_at DESC")],
        unique=False,
    )
    op.drop_index("idx_swarm_tasks_coordinator", table_name="swarm_tasks")
    op.create_index(
        "idx_swarm_tasks_coordinator",
        "swarm_tasks",
        ["coordinator_session_id", sa.text("created_at DESC")],
        unique=False,
    )


def downgrade() -> None:
    """回滚 `swarm_tasks.origin_bot_id` 列与 `idx_sessions_fork_origin` 索引。"""
    if op.get_context().as_sql:
        op.drop_column("swarm_tasks", "origin_bot_id")
    else:
        with op.batch_alter_table("swarm_tasks") as batch_op:
            batch_op.drop_constraint("fk_swarm_tasks_origin_bot_id", type_="foreignkey")
            batch_op.drop_column("origin_bot_id")
    op.drop_index("idx_sessions_fork_origin", table_name="sessions")
