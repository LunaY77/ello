"""新增 `session_harness_threads` 表以支撑同会话多 Harness 原生线程复用与增量 Delta Sync。

Revision ID: 0002_session_harness_threads
Revises: 0001_v2_initial
Create Date: 2026-12-02 00:00:00.000000
"""

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0002_session_harness_threads"
down_revision: str | Sequence[str] | None = "0001_v2_initial"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """创建 `session_harness_threads` 表及按会话更新时间索引。"""
    op.create_table(
        "session_harness_threads",
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("harness_id", sa.Text(), nullable=False),
        sa.Column("native_ref", sa.Text(), nullable=False),
        sa.Column("synced_up_to_node_id", sa.Text(), nullable=True),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("session_id", "harness_id"),
    )
    op.create_index(
        "idx_session_harness_threads_updated",
        "session_harness_threads",
        ["session_id", sa.text("updated_at DESC")],
    )


def downgrade() -> None:
    """删除 `session_harness_threads` 索引与表。"""
    op.drop_index("idx_session_harness_threads_updated", table_name="session_harness_threads")
    op.drop_table("session_harness_threads")
