# pyright: strict
"""增量迁移：Wave 1 编排内核（Worktree 排他租约、双层 Verifier 回执、OnceWait 与论文 telemetry.v1 聚合表）。

Revision ID: 0006_wave1_orchestration_verifier_telemetry
Revises: 0005_wave0_swarm_orchestration_bleeding
Create Date: 2026-12-11 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0006_wave1_orchestration_verifier_telemetry"
down_revision: str | Sequence[str] | None = "0005_wave0_swarm_orchestration_bleeding"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None

_OLD_SWARM_TASK_STATUS_CHECK = "status IN ('pending', 'running', 'blocked', 'completed', 'failed', 'cancelled')"
_NEW_SWARM_TASK_STATUS_CHECK = (
    "status IN ('pending', 'ready', 'running', 'awaiting_verification', 'blocked', 'completed', 'failed', 'cancelled')"
)
_OLD_SWARM_DISPATCH_STATUS_CHECK = "status IN ('running', 'completed', 'failed', 'stale', 'cancelled')"
_NEW_SWARM_DISPATCH_STATUS_CHECK = (
    "status IN ('running', 'completed', 'failed', 'stale', 'cancelled', 'circuit_broken')"
)


def _recreate_swarm_task_indexes() -> None:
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


def _recreate_swarm_dispatch_indexes() -> None:
    op.drop_index("idx_swarm_dispatches_task_status", table_name="swarm_dispatches")
    op.create_index(
        "idx_swarm_dispatches_task_status",
        "swarm_dispatches",
        ["task_id", "status", sa.text("started_at DESC")],
        unique=False,
    )
    op.drop_index("idx_swarm_dispatches_session", table_name="swarm_dispatches")
    op.create_index(
        "idx_swarm_dispatches_session",
        "swarm_dispatches",
        ["session_id", sa.text("started_at DESC")],
        unique=False,
    )


def upgrade() -> None:
    """升级 Wave 1 编排内核表结构与 5 张新表。"""
    op.create_table(
        "worktree_leases",
        sa.Column("worktree_id", sa.Text(), nullable=False),
        sa.Column("holder_key", sa.Text(), nullable=False),
        sa.Column("holder_dispatch_id", sa.Text(), nullable=True),
        sa.Column("holder_session_id", sa.Text(), nullable=True),
        sa.Column("mode", sa.Text(), server_default="exclusive", nullable=False),
        sa.Column("acquired_at", sa.Text(), nullable=False),
        sa.Column("expires_at", sa.Text(), nullable=True),
        sa.CheckConstraint("mode IN ('exclusive', 'shared_readonly')", name="ck_worktree_leases_mode"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["holder_dispatch_id"], ["swarm_dispatches.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["holder_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("worktree_id", "holder_key"),
    )
    op.create_index(
        "idx_worktree_leases_exclusive",
        "worktree_leases",
        ["worktree_id"],
        unique=True,
        sqlite_where=sa.text("mode = 'exclusive'"),
    )
    op.create_index(
        "idx_worktree_leases_dispatch",
        "worktree_leases",
        ["holder_dispatch_id"],
        unique=False,
        sqlite_where=sa.text("holder_dispatch_id IS NOT NULL"),
    )
    op.create_index(
        "idx_worktree_leases_session",
        "worktree_leases",
        ["holder_session_id"],
        unique=False,
        sqlite_where=sa.text("holder_session_id IS NOT NULL"),
    )

    op.create_table(
        "retired_worktree_names",
        sa.Column("project_id", sa.Text(), nullable=False),
        sa.Column("dir_basename", sa.Text(), nullable=False),
        sa.Column("retired_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("project_id", "dir_basename"),
    )

    if op.get_context().as_sql:
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN depends_on_task_ids_json TEXT DEFAULT '[]' NOT NULL")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN verification_policy_json TEXT")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN handoff_payload_json TEXT")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN failure_count INTEGER DEFAULT '0' NOT NULL")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN max_attempts INTEGER DEFAULT '3' NOT NULL")
        op.execute("ALTER TABLE swarm_tasks ADD COLUMN depth INTEGER DEFAULT '1' NOT NULL")
        op.execute("ALTER TABLE swarm_dispatches ADD COLUMN progress_note TEXT")
        op.execute("ALTER TABLE swarm_dispatches ADD COLUMN infra_retry_count INTEGER DEFAULT '0' NOT NULL")
        op.execute("ALTER TABLE work_items ADD COLUMN verification_policy_json TEXT")
        op.execute("ALTER TABLE work_items ADD COLUMN latest_receipt_id TEXT")
        op.execute("ALTER TABLE workflows ADD COLUMN event_filter_json TEXT")
        op.execute("ALTER TABLE workflows ADD COLUMN once INTEGER DEFAULT '0' NOT NULL")
        op.execute("ALTER TABLE workflows ADD COLUMN deadline_at TEXT")
        op.execute("ALTER TABLE workflows ADD COLUMN work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL")
    else:
        with op.batch_alter_table("swarm_tasks") as batch_op:
            batch_op.drop_constraint("ck_swarm_tasks_status", type_="check")
            batch_op.create_check_constraint("ck_swarm_tasks_status", _NEW_SWARM_TASK_STATUS_CHECK)
            batch_op.add_column(sa.Column("work_item_id", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("depends_on_task_ids_json", sa.Text(), server_default="[]", nullable=False))
            batch_op.add_column(sa.Column("verification_policy_json", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("handoff_payload_json", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("failure_count", sa.Integer(), server_default="0", nullable=False))
            batch_op.add_column(sa.Column("max_attempts", sa.Integer(), server_default="3", nullable=False))
            batch_op.add_column(sa.Column("depth", sa.Integer(), server_default="1", nullable=False))
            batch_op.create_foreign_key(
                "fk_swarm_tasks_work_item_id",
                "work_items",
                ["work_item_id"],
                ["id"],
                ondelete="SET NULL",
            )
        _recreate_swarm_task_indexes()

        with op.batch_alter_table("swarm_dispatches") as batch_op:
            batch_op.drop_constraint("ck_swarm_dispatches_status", type_="check")
            batch_op.create_check_constraint("ck_swarm_dispatches_status", _NEW_SWARM_DISPATCH_STATUS_CHECK)
            batch_op.add_column(sa.Column("progress_note", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("infra_retry_count", sa.Integer(), server_default="0", nullable=False))
        _recreate_swarm_dispatch_indexes()

        with op.batch_alter_table("work_items") as batch_op:
            batch_op.add_column(sa.Column("verification_policy_json", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("latest_receipt_id", sa.Text(), nullable=True))

        with op.batch_alter_table("workflows") as batch_op:
            batch_op.add_column(sa.Column("event_filter_json", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("once", sa.Integer(), server_default="0", nullable=False))
            batch_op.add_column(sa.Column("deadline_at", sa.Text(), nullable=True))
            batch_op.add_column(sa.Column("work_item_id", sa.Text(), nullable=True))
            batch_op.create_foreign_key(
                "fk_workflows_work_item_id",
                "work_items",
                ["work_item_id"],
                ["id"],
                ondelete="SET NULL",
            )

    op.create_table(
        "verification_receipts",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("task_id", sa.Text(), nullable=False),
        sa.Column("dispatch_id", sa.Text(), nullable=False),
        sa.Column("head_sha", sa.Text(), nullable=False),
        sa.Column("command", sa.Text(), nullable=False),
        sa.Column("exit_code", sa.Integer(), nullable=False),
        sa.Column("stdout_tail", sa.Text(), server_default="", nullable=False),
        sa.Column("reviewer_bot_id", sa.Text(), nullable=True),
        sa.Column("review_verdict", sa.Text(), nullable=True),
        sa.Column("review_notes", sa.Text(), nullable=True),
        sa.Column("verified_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "review_verdict IS NULL OR review_verdict IN ('approved', 'changes_requested')",
            name="ck_verification_receipts_verdict",
        ),
        sa.ForeignKeyConstraint(["task_id"], ["swarm_tasks.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["dispatch_id"], ["swarm_dispatches.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["reviewer_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_verification_receipts_task",
        "verification_receipts",
        ["task_id", sa.text("verified_at DESC")],
        unique=False,
    )
    op.create_index("idx_verification_receipts_dispatch", "verification_receipts", ["dispatch_id"], unique=False)

    op.create_table(
        "once_waits",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("owner_bot_id", sa.Text(), nullable=False),
        sa.Column("owner_session_id", sa.Text(), nullable=True),
        sa.Column("work_item_id", sa.Text(), nullable=True),
        sa.Column("event_type", sa.Text(), nullable=False),
        sa.Column("event_filter_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("prompt", sa.Text(), server_default="", nullable=False),
        sa.Column("deadline_at", sa.Text(), nullable=False),
        sa.Column("state", sa.Text(), server_default="armed", nullable=False),
        sa.Column("outcome_json", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("consumed_at", sa.Text(), nullable=True),
        sa.CheckConstraint("state IN ('armed', 'fired', 'expired', 'cancelled')", name="ck_once_waits_state"),
        sa.ForeignKeyConstraint(["owner_bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["owner_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["work_item_id"], ["work_items.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_once_waits_state_event", "once_waits", ["state", "event_type"], unique=False)
    op.create_index("idx_once_waits_state_deadline", "once_waits", ["state", "deadline_at"], unique=False)

    op.create_table(
        "swarm_telemetry_summaries",
        sa.Column("swarm_id", sa.Text(), nullable=False),
        sa.Column("schema_version", sa.Text(), server_default="telemetry.v1", nullable=False),
        sa.Column("server_version", sa.Text(), nullable=False),
        sa.Column("server_git_sha", sa.Text(), nullable=False),
        sa.Column("config_hash", sa.Text(), nullable=False),
        sa.Column("plan_hash", sa.Text(), nullable=False),
        sa.Column("summary_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("wall_clock_ms", sa.Integer(), server_default="0", nullable=False),
        sa.Column("sum_worker_active_ms", sa.Integer(), server_default="0", nullable=False),
        sa.Column("critical_path_ms", sa.Integer(), server_default="0", nullable=False),
        sa.Column("parallel_speedup", sa.Float(), server_default="0.0", nullable=False),
        sa.Column("total_tokens", sa.Integer(), server_default="0", nullable=False),
        sa.Column("coordination_overhead_ratio", sa.Float(), server_default="0.0", nullable=False),
        sa.Column("coordinator_peak_context_tokens", sa.Integer(), server_default="0", nullable=False),
        sa.Column("submit_count", sa.Integer(), server_default="0", nullable=False),
        sa.Column("verifier_reject_count", sa.Integer(), server_default="0", nullable=False),
        sa.Column("false_completion_rate", sa.Float(), server_default="0.0", nullable=False),
        sa.Column("ping_pong_blocked_count", sa.Integer(), server_default="0", nullable=False),
        sa.Column("final_pass", sa.Integer(), nullable=True),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("swarm_id"),
    )


def downgrade() -> None:
    """回滚 Wave 1 编排内核迁移。"""
    op.drop_table("swarm_telemetry_summaries")

    op.drop_index("idx_once_waits_state_deadline", table_name="once_waits")
    op.drop_index("idx_once_waits_state_event", table_name="once_waits")
    op.drop_table("once_waits")

    op.drop_index("idx_verification_receipts_dispatch", table_name="verification_receipts")
    op.drop_index("idx_verification_receipts_task", table_name="verification_receipts")
    op.drop_table("verification_receipts")

    with op.batch_alter_table("workflows") as batch_op:
        batch_op.drop_constraint("fk_workflows_work_item_id", type_="foreignkey")
        batch_op.drop_column("work_item_id")
        batch_op.drop_column("deadline_at")
        batch_op.drop_column("once")
        batch_op.drop_column("event_filter_json")

    with op.batch_alter_table("work_items") as batch_op:
        batch_op.drop_column("latest_receipt_id")
        batch_op.drop_column("verification_policy_json")

    with op.batch_alter_table("swarm_dispatches") as batch_op:
        batch_op.drop_column("infra_retry_count")
        batch_op.drop_column("progress_note")
        batch_op.drop_constraint("ck_swarm_dispatches_status", type_="check")
        batch_op.create_check_constraint("ck_swarm_dispatches_status", _OLD_SWARM_DISPATCH_STATUS_CHECK)
    _recreate_swarm_dispatch_indexes()

    with op.batch_alter_table("swarm_tasks") as batch_op:
        batch_op.drop_constraint("fk_swarm_tasks_work_item_id", type_="foreignkey")
        batch_op.drop_column("depth")
        batch_op.drop_column("max_attempts")
        batch_op.drop_column("failure_count")
        batch_op.drop_column("handoff_payload_json")
        batch_op.drop_column("verification_policy_json")
        batch_op.drop_column("depends_on_task_ids_json")
        batch_op.drop_column("work_item_id")
        batch_op.drop_constraint("ck_swarm_tasks_status", type_="check")
        batch_op.create_check_constraint("ck_swarm_tasks_status", _OLD_SWARM_TASK_STATUS_CHECK)
    _recreate_swarm_task_indexes()

    op.drop_table("retired_worktree_names")

    op.drop_index("idx_worktree_leases_session", table_name="worktree_leases")
    op.drop_index("idx_worktree_leases_dispatch", table_name="worktree_leases")
    op.drop_table("worktree_leases")
