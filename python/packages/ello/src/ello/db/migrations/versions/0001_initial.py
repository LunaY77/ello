"""初始化控制面全部 9 张表与索引。

Revision ID: 0001_initial
Revises:
Create Date: 2026-11-26 00:00:00.000000
"""

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0001_initial"
down_revision: str | Sequence[str] | None = None
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.create_table(
        "sessions",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("agent", sa.Text(), nullable=False),
        sa.Column("harness", sa.Text(), nullable=False),
        sa.Column("parent_id", sa.Text(), nullable=True),
        sa.Column("parent_call_id", sa.Text(), nullable=True),
        sa.Column("timer_id", sa.Integer(), nullable=True),
        sa.Column("title", sa.Text(), nullable=True),
        sa.Column("cwd", sa.Text(), nullable=False),
        sa.Column("harness_ref", sa.Text(), nullable=True),
        sa.Column("raw_format", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("harness IN ('native', 'claude-code')", name="ck_sessions_harness"),
        sa.CheckConstraint("(parent_id IS NULL) = (parent_call_id IS NULL)", name="ck_sessions_parent_pair"),
        sa.ForeignKeyConstraint(["parent_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("sessions_updated", "sessions", [sa.text("updated_at DESC")])
    op.create_index("sessions_parent", "sessions", ["parent_id"])
    op.create_index("sessions_timer", "sessions", ["timer_id"])

    op.create_table(
        "routes",
        sa.Column("channel", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("channel"),
    )

    op.create_table(
        "runs",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("agent", sa.Text(), nullable=False),
        sa.Column("harness", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="running", nullable=False),
        sa.Column("attempt", sa.Integer(), server_default="0", nullable=False),
        sa.Column("resumed_from", sa.Text(), nullable=True),
        sa.Column("harness_pid", sa.Integer(), nullable=True),
        sa.Column("attended", sa.Integer(), server_default="0", nullable=False),
        sa.Column("error_code", sa.Text(), nullable=True),
        sa.Column("error_message", sa.Text(), nullable=True),
        sa.Column("usage", sa.Text(), nullable=True),
        sa.Column("started_at", sa.Text(), nullable=False),
        sa.Column("ended_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')",
            name="ck_runs_status",
        ),
        sa.ForeignKeyConstraint(["resumed_from"], ["runs.id"]),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("runs_status", "runs", ["status"])
    op.create_index("runs_session", "runs", ["session_id", sa.text("started_at DESC")])

    op.create_table(
        "events",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("source", sa.Text(), nullable=False),
        sa.Column("external_id", sa.Text(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("payload", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("attempts", sa.Integer(), server_default="0", nullable=False),
        sa.Column("error", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("status IN ('pending', 'claimed', 'done', 'failed')", name="ck_events_status"),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"]),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("source", "external_id", name="uq_events_source_external_id"),
    )
    op.create_index("events_pending", "events", ["status", "session_id", "id"])

    op.create_table(
        "timers",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=True),
        sa.Column("prompt", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("cron", sa.Text(), nullable=True),
        sa.Column("timezone", sa.Text(), nullable=True),
        sa.Column("next_fire_at", sa.Text(), nullable=True),
        sa.Column("status", sa.Text(), server_default="active", nullable=False),
        sa.Column("created_by", sa.Text(), nullable=False),
        sa.Column("last_fired_at", sa.Text(), nullable=True),
        sa.Column("last_event_id", sa.Integer(), nullable=True),
        sa.Column("skipped", sa.Integer(), server_default="0", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("kind IN ('followup', 'schedule')", name="ck_timers_kind"),
        sa.CheckConstraint("status IN ('active', 'paused', 'done', 'cancelled')", name="ck_timers_status"),
        sa.CheckConstraint("created_by IN ('agent', 'system')", name="ck_timers_created_by"),
        sa.CheckConstraint("(kind = 'schedule') = (cron IS NOT NULL)", name="ck_timers_schedule_cron"),
        sa.ForeignKeyConstraint(["last_event_id"], ["events.id"]),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("timers_due", "timers", ["status", "next_fire_at"])

    op.create_table(
        "outbox",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("idem_key", sa.Text(), nullable=False),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("channel", sa.Text(), nullable=False),
        sa.Column("text", sa.Text(), nullable=False),
        sa.Column("reply_to", sa.Text(), nullable=True),
        sa.Column("not_before", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("attempts", sa.Integer(), server_default="0", nullable=False),
        sa.Column("next_attempt_at", sa.Text(), nullable=False),
        sa.Column("error", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("sent_at", sa.Text(), nullable=True),
        sa.Column("carried_to", sa.Text(), nullable=True),
        sa.CheckConstraint("kind IN ('reply', 'message', 'proactive', 'notice', 'approval')", name="ck_outbox_kind"),
        sa.CheckConstraint(
            "status IN ('pending', 'sent', 'uncertain', 'dead', 'cancelled')",
            name="ck_outbox_status",
        ),
        sa.ForeignKeyConstraint(["carried_to"], ["sessions.id"]),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"]),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("idem_key"),
    )
    op.create_index("outbox_due", "outbox", ["status", "next_attempt_at"])

    op.create_table(
        "outbox_parts",
        sa.Column("outbox_id", sa.Integer(), nullable=False),
        sa.Column("part", sa.Integer(), nullable=False),
        sa.Column("text", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("sending_at", sa.Text(), nullable=True),
        sa.Column("external_id", sa.Text(), nullable=True),
        sa.Column("sent_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "status IN ('pending', 'sending', 'sent', 'uncertain', 'failed')",
            name="ck_outbox_parts_status",
        ),
        sa.ForeignKeyConstraint(["outbox_id"], ["outbox.id"]),
        sa.PrimaryKeyConstraint("outbox_id", "part"),
    )
    op.create_index("outbox_parts_external", "outbox_parts", ["external_id"])

    op.create_table(
        "approvals",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("run_id", sa.Text(), nullable=False),
        sa.Column("call_id", sa.Text(), nullable=False),
        sa.Column("tool", sa.Text(), nullable=False),
        sa.Column("arguments", sa.Text(), nullable=False),
        sa.Column("answer_mid", sa.Text(), nullable=True),
        sa.Column("read_version", sa.Text(), nullable=True),
        sa.Column("args_hash", sa.Text(), nullable=False),
        sa.Column("summary", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("decided_via", sa.Text(), nullable=True),
        sa.Column("result", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "status IN ('pending', 'allowed', 'denied', 'executing', 'executed', 'failed', 'uncertain')",
            name="ck_approvals_status",
        ),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"]),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("session_id", "call_id", name="uq_approvals_session_call"),
    )
    op.create_index(
        "approvals_answer_mid",
        "approvals",
        ["answer_mid"],
        unique=True,
        sqlite_where=sa.text("answer_mid IS NOT NULL"),
    )
    op.create_index("approvals_status", "approvals", ["status"])

    op.create_table(
        "changes",
        sa.Column("seq", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("entity", sa.Text(), nullable=False),
        sa.Column("entity_id", sa.Text(), nullable=False),
        sa.Column("at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "entity IN ('session', 'run', 'timer', 'outbox', 'approval', 'memory', 'models')",
            name="ck_changes_entity",
        ),
        sa.PrimaryKeyConstraint("seq"),
        sqlite_autoincrement=True,
    )


def downgrade() -> None:
    op.drop_table("changes")
    op.drop_index("approvals_status", table_name="approvals")
    op.drop_index("approvals_answer_mid", table_name="approvals", sqlite_where=sa.text("answer_mid IS NOT NULL"))
    op.drop_table("approvals")
    op.drop_index("outbox_parts_external", table_name="outbox_parts")
    op.drop_table("outbox_parts")
    op.drop_index("outbox_due", table_name="outbox")
    op.drop_table("outbox")
    op.drop_index("timers_due", table_name="timers")
    op.drop_table("timers")
    op.drop_index("events_pending", table_name="events")
    op.drop_table("events")
    op.drop_index("runs_session", table_name="runs")
    op.drop_index("runs_status", table_name="runs")
    op.drop_table("runs")
    op.drop_table("routes")
    op.drop_index("sessions_timer", table_name="sessions")
    op.drop_index("sessions_parent", table_name="sessions")
    op.drop_index("sessions_updated", table_name="sessions")
    op.drop_table("sessions")
