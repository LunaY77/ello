"""新增 Swarm 3 表并扩展 `runs` 支持 `waiting_for_peer` 与 `mailbox_wake`。

Revision ID: 0003_swarm_mailbox
Revises: 0002_session_harness_threads
Create Date: 2026-12-02 04:00:00.000000
"""

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0003_swarm_mailbox"
down_revision: str | Sequence[str] | None = "0002_session_harness_threads"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def _rebuild_runs_constraints(*, include_swarm_states: bool) -> None:
    if include_swarm_states:
        status_check = (
            "status IN ('queued', 'running', 'waiting_for_user', 'waiting_for_peer', "
            "'completed', 'failed', 'cancelled', 'interrupted')"
        )
        trigger_check = (
            "trigger_kind IN ('user', 'workflow', 'delegation', 'connector', "
            "'approval_resume', 'mailbox_wake', 'memory_tidy')"
        )
        active_where = "status IN ('running', 'waiting_for_user', 'waiting_for_peer')"
    else:
        status_check = (
            "status IN ('queued', 'running', 'waiting_for_user', 'completed', 'failed', 'cancelled', 'interrupted')"
        )
        trigger_check = (
            "trigger_kind IN ('user', 'workflow', 'delegation', 'connector', 'approval_resume', 'memory_tidy')"
        )
        active_where = "status IN ('running', 'waiting_for_user')"

    with op.batch_alter_table("runs", recreate="always") as batch_op:
        batch_op.drop_index("uq_runs_one_active_per_session")
        batch_op.drop_index("idx_runs_scheduler")
        batch_op.drop_index("idx_runs_session_created")
        batch_op.drop_index("idx_runs_usage_agg")
        batch_op.drop_constraint("ck_runs_status", type_="check")
        batch_op.drop_constraint("ck_runs_trigger_kind", type_="check")
        batch_op.create_check_constraint("ck_runs_status", status_check)
        batch_op.create_check_constraint("ck_runs_trigger_kind", trigger_check)

    op.create_index(
        "uq_runs_one_active_per_session",
        "runs",
        ["session_id"],
        unique=True,
        sqlite_where=sa.text(active_where),
    )
    op.create_index("idx_runs_scheduler", "runs", ["status", sa.text("priority DESC"), sa.text("created_at ASC")])
    op.create_index("idx_runs_session_created", "runs", ["session_id", sa.text("created_at DESC")])
    op.create_index("idx_runs_usage_agg", "runs", [sa.text("created_at DESC"), "harness_id", "bot_id"])


def upgrade() -> None:
    """扩展 `runs` 枚举与部分唯一索引，并创建 `swarm_tasks`、`swarm_dispatches` 与 `bot_messages` 表。"""
    op.execute("PRAGMA defer_foreign_keys = ON")
    _rebuild_runs_constraints(include_swarm_states=True)

    op.create_table(
        "swarm_tasks",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("swarm_id", sa.Text(), nullable=False),
        sa.Column("coordinator_session_id", sa.Text(), nullable=False),
        sa.Column("title", sa.Text(), nullable=False),
        sa.Column("spec_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("active_dispatch_id", sa.Text(), nullable=True),
        sa.Column("assigned_bot_id", sa.Text(), nullable=True),
        sa.Column("assigned_session_id", sa.Text(), nullable=True),
        sa.Column("worktree_id", sa.Text(), nullable=True),
        sa.Column("result_json", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "status IN ('pending', 'running', 'blocked', 'completed', 'failed', 'cancelled')",
            name="ck_swarm_tasks_status",
        ),
        sa.ForeignKeyConstraint(["assigned_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["assigned_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["coordinator_session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_swarm_tasks_swarm_status",
        "swarm_tasks",
        ["swarm_id", "status", sa.text("updated_at DESC")],
    )
    op.create_index(
        "idx_swarm_tasks_coordinator",
        "swarm_tasks",
        ["coordinator_session_id", sa.text("created_at DESC")],
    )
    op.create_index(
        "idx_swarm_tasks_assigned_session",
        "swarm_tasks",
        ["assigned_session_id"],
        sqlite_where=sa.text("assigned_session_id IS NOT NULL"),
    )

    op.create_table(
        "swarm_dispatches",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("task_id", sa.Text(), nullable=False),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("attempt", sa.Integer(), server_default="1", nullable=False),
        sa.Column("status", sa.Text(), server_default="running", nullable=False),
        sa.Column("traceparent", sa.Text(), nullable=True),
        sa.Column("tracestate", sa.Text(), nullable=True),
        sa.Column("started_at", sa.Text(), nullable=False),
        sa.Column("ended_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'stale', 'cancelled')",
            name="ck_swarm_dispatches_status",
        ),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["task_id"], ["swarm_tasks.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("task_id", "attempt", name="uq_swarm_dispatches_task_attempt"),
    )
    op.create_index(
        "idx_swarm_dispatches_task_status",
        "swarm_dispatches",
        ["task_id", "status", sa.text("started_at DESC")],
    )
    op.create_index(
        "idx_swarm_dispatches_session",
        "swarm_dispatches",
        ["session_id", sa.text("started_at DESC")],
    )

    op.create_table(
        "bot_messages",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("swarm_id", sa.Text(), nullable=False),
        sa.Column("from_session_id", sa.Text(), nullable=True),
        sa.Column("from_bot_id", sa.Text(), nullable=False),
        sa.Column("to_session_id", sa.Text(), nullable=True),
        sa.Column("to_bot_id", sa.Text(), nullable=False),
        sa.Column("thread_id", sa.Text(), nullable=True),
        sa.Column("reply_to_msg_id", sa.Text(), nullable=True),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("payload_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("dispatch_id", sa.Text(), nullable=True),
        sa.Column("traceparent", sa.Text(), nullable=True),
        sa.Column("tracestate", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("delivered_at", sa.Text(), nullable=True),
        sa.Column("consumed_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "kind IN ('task', 'question', 'reply', 'broadcast', 'handoff', 'status')",
            name="ck_bot_messages_kind",
        ),
        sa.CheckConstraint(
            "status IN ('pending', 'delivered', 'consumed', 'expired')",
            name="ck_bot_messages_status",
        ),
        sa.ForeignKeyConstraint(["dispatch_id"], ["swarm_dispatches.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["from_bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["from_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["reply_to_msg_id"], ["bot_messages.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["to_bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["to_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_messages_to_session_status",
        "bot_messages",
        ["to_session_id", "status", sa.text("created_at ASC")],
        sqlite_where=sa.text("to_session_id IS NOT NULL"),
    )
    op.create_index(
        "idx_bot_messages_to_bot_status",
        "bot_messages",
        ["to_bot_id", "status", sa.text("created_at ASC")],
    )
    op.create_index(
        "idx_bot_messages_swarm_created",
        "bot_messages",
        ["swarm_id", sa.text("created_at DESC")],
    )
    op.create_index(
        "idx_bot_messages_thread",
        "bot_messages",
        ["thread_id", sa.text("created_at ASC")],
        sqlite_where=sa.text("thread_id IS NOT NULL"),
    )
    op.create_index(
        "idx_bot_messages_reply_to",
        "bot_messages",
        ["reply_to_msg_id"],
        sqlite_where=sa.text("reply_to_msg_id IS NOT NULL"),
    )


def downgrade() -> None:
    """回滚 Swarm 3 张表并还原 `runs` 约束与部分唯一索引。"""
    op.execute("PRAGMA defer_foreign_keys = ON")

    op.drop_index("idx_bot_messages_reply_to", table_name="bot_messages")
    op.drop_index("idx_bot_messages_thread", table_name="bot_messages")
    op.drop_index("idx_bot_messages_swarm_created", table_name="bot_messages")
    op.drop_index("idx_bot_messages_to_bot_status", table_name="bot_messages")
    op.drop_index("idx_bot_messages_to_session_status", table_name="bot_messages")
    op.drop_table("bot_messages")

    op.drop_index("idx_swarm_dispatches_session", table_name="swarm_dispatches")
    op.drop_index("idx_swarm_dispatches_task_status", table_name="swarm_dispatches")
    op.drop_table("swarm_dispatches")

    op.drop_index("idx_swarm_tasks_assigned_session", table_name="swarm_tasks")
    op.drop_index("idx_swarm_tasks_coordinator", table_name="swarm_tasks")
    op.drop_index("idx_swarm_tasks_swarm_status", table_name="swarm_tasks")
    op.drop_table("swarm_tasks")

    op.execute("UPDATE runs SET status = 'interrupted' WHERE status = 'waiting_for_peer'")
    op.execute("UPDATE runs SET trigger_kind = 'delegation' WHERE trigger_kind = 'mailbox_wake'")
    _rebuild_runs_constraints(include_swarm_states=False)
