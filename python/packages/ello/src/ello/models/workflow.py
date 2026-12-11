# pyright: strict
"""工作流域 ORM 模型：`workflows` 与 `workflow_runs`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class WorkflowRow(RevisionMixin, TimestampMixin, Base):
    """定时、巡检与事件触发工作流定义表（支持零 Token precheck_cmd）。"""

    __tablename__ = "workflows"
    __table_args__ = (
        CheckConstraint("trigger_kind IN ('cron', 'interval', 'event', 'manual')", name="ck_workflows_trigger_kind"),
        CheckConstraint("overlap_policy IN ('skip', 'queue', 'parallel')", name="ck_workflows_overlap_policy"),
        CheckConstraint(
            "delivery_policy IN ('always', 'on_non_empty', 'on_alert', 'never')",
            name="ck_workflows_delivery_policy",
        ),
        CheckConstraint(
            "last_status IN ('idle', 'running', 'completed', 'failed', 'skipped_precheck')",
            name="ck_workflows_last_status",
        ),
        Index("idx_workflows_next_fire", "enabled", "next_fire_at", sqlite_where=text("enabled = 1")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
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
    trigger_kind: Mapped[str] = mapped_column(Text, nullable=False)
    schedule_expr: Mapped[str | None] = mapped_column(Text, nullable=True)
    timezone: Mapped[str] = mapped_column(Text, nullable=False, default="UTC", server_default="UTC")
    overlap_policy: Mapped[str] = mapped_column(Text, nullable=False, default="skip", server_default="skip")
    precheck_cmd: Mapped[str | None] = mapped_column(Text, nullable=True)
    precheck_timeout_s: Mapped[int] = mapped_column(Integer, nullable=False, default=15, server_default="15")
    prompt: Mapped[str] = mapped_column(Text, nullable=False)
    delivery_policy: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="on_non_empty",
        server_default="on_non_empty",
    )
    target_connector_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("connectors.id", ondelete="SET NULL"),
        nullable=True,
    )
    target_peer_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    enabled: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    next_fire_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_run_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_status: Mapped[str] = mapped_column(Text, nullable=False, default="idle", server_default="idle")
    event_filter_json: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=102)
    once: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0", sort_order=103)
    deadline_at: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=104)
    work_item_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="SET NULL"),
        nullable=True,
        sort_order=105,
    )


class WorkflowRunRow(Base):
    """工作流单次执行与前置检查追踪表。"""

    __tablename__ = "workflow_runs"
    __table_args__ = (
        CheckConstraint("trigger_source IN ('schedule', 'manual', 'event')", name="ck_workflow_runs_trigger_source"),
        CheckConstraint(
            "status IN ('queued', 'prechecking', 'skipped_precheck', 'running', 'completed', 'failed')",
            name="ck_workflow_runs_status",
        ),
        CheckConstraint(
            "delivery_status IS NULL OR delivery_status IN ('pending', 'sent', 'failed', 'skipped')",
            name="ck_workflow_runs_delivery_status",
        ),
        Index("idx_wf_runs_wf_started", "workflow_id", text("started_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    workflow_id: Mapped[str] = mapped_column(Text, ForeignKey("workflows.id", ondelete="CASCADE"), nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    trigger_source: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False)
    precheck_exit: Mapped[int | None] = mapped_column(Integer, nullable=True)
    precheck_output: Mapped[str | None] = mapped_column(Text, nullable=True)
    delivery_status: Mapped[str | None] = mapped_column(Text, nullable=True)
    duration_ms: Mapped[int | None] = mapped_column(Integer, nullable=True)
    error_message: Mapped[str | None] = mapped_column(Text, nullable=True)
    started_at: Mapped[str] = mapped_column(Text, nullable=False)
    ended_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class OnceWaitRow(Base):
    """一次性异步事件挂起原语表（事件与截止时间单行事务竞争消费）。"""

    __tablename__ = "once_waits"
    __table_args__ = (
        CheckConstraint("state IN ('armed', 'fired', 'expired', 'cancelled')", name="ck_once_waits_state"),
        Index("idx_once_waits_state_event", "state", "event_type"),
        Index("idx_once_waits_state_deadline", "state", "deadline_at"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    owner_bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
    owner_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    work_item_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="SET NULL"),
        nullable=True,
    )
    event_type: Mapped[str] = mapped_column(Text, nullable=False)
    event_filter_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    prompt: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    deadline_at: Mapped[str] = mapped_column(Text, nullable=False)
    state: Mapped[str] = mapped_column(Text, nullable=False, default="armed", server_default="armed")
    outcome_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    consumed_at: Mapped[str | None] = mapped_column(Text, nullable=True)


__all__ = ["OnceWaitRow", "WorkflowRow", "WorkflowRunRow"]
