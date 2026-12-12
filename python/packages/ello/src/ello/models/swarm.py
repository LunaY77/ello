# pyright: strict
"""协作域 ORM 模型：`swarm_tasks`、`swarm_dispatches` 与 `bot_messages`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, Float, ForeignKey, Index, Integer, Text, UniqueConstraint, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class SwarmTaskRow(RevisionMixin, TimestampMixin, Base):
    """Swarm 任务表（持有权威 `active_dispatch_id` Fencing Token）。"""

    __tablename__ = "swarm_tasks"
    __table_args__ = (
        CheckConstraint(
            "status IN ('pending', 'ready', 'running', 'awaiting_verification', "
            "'blocked', 'completed', 'failed', 'cancelled')",
            name="ck_swarm_tasks_status",
        ),
        Index("idx_swarm_tasks_swarm_status", "swarm_id", "status", text("updated_at DESC")),
        Index("idx_swarm_tasks_coordinator", "coordinator_session_id", text("created_at DESC")),
        Index(
            "idx_swarm_tasks_assigned_session",
            "assigned_session_id",
            sqlite_where=text("assigned_session_id IS NOT NULL"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    swarm_id: Mapped[str] = mapped_column(Text, nullable=False)
    coordinator_session_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=False,
    )
    origin_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
        sort_order=102,
    )
    title: Mapped[str] = mapped_column(Text, nullable=False)
    spec_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    active_dispatch_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    assigned_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    assigned_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    worktree_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("worktrees.id", ondelete="SET NULL"),
        nullable=True,
    )
    result_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    work_item_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("work_items.id", ondelete="SET NULL", use_alter=True, name="fk_swarm_tasks_work_item_id"),
        nullable=True,
        sort_order=103,
    )
    depends_on_task_ids_json: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="[]",
        server_default="[]",
        sort_order=104,
    )
    verification_policy_json: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=105)
    handoff_payload_json: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=106)
    failure_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0", sort_order=107)
    max_attempts: Mapped[int] = mapped_column(Integer, nullable=False, default=3, server_default="3", sort_order=108)
    depth: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1", sort_order=109)


class SwarmDispatchRow(Base):
    """Swarm 派发尝试账本（单调递增 attempt + W3C traceparent/tracestate 透传）。"""

    __tablename__ = "swarm_dispatches"
    __table_args__ = (
        CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'stale', 'cancelled', 'circuit_broken')",
            name="ck_swarm_dispatches_status",
        ),
        UniqueConstraint("task_id", "attempt", name="uq_swarm_dispatches_task_attempt"),
        Index("idx_swarm_dispatches_task_status", "task_id", "status", text("started_at DESC")),
        Index("idx_swarm_dispatches_session", "session_id", text("started_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    task_id: Mapped[str] = mapped_column(Text, ForeignKey("swarm_tasks.id", ondelete="CASCADE"), nullable=False)
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="RESTRICT"), nullable=False)
    attempt: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="running", server_default="running")
    traceparent: Mapped[str | None] = mapped_column(Text, nullable=True)
    tracestate: Mapped[str | None] = mapped_column(Text, nullable=True)
    started_at: Mapped[str] = mapped_column(Text, nullable=False)
    ended_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    progress_note: Mapped[str | None] = mapped_column(Text, nullable=True)
    infra_retry_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")


class VerificationReceiptRow(Base):
    """控制面确定性验证与独立只读审查回执表（强绑定 head_sha）。"""

    __tablename__ = "verification_receipts"
    __table_args__ = (
        CheckConstraint(
            "review_verdict IS NULL OR review_verdict IN ('approved', 'changes_requested')",
            name="ck_verification_receipts_verdict",
        ),
        Index("idx_verification_receipts_task", "task_id", text("verified_at DESC")),
        Index("idx_verification_receipts_dispatch", "dispatch_id"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    task_id: Mapped[str] = mapped_column(Text, ForeignKey("swarm_tasks.id", ondelete="CASCADE"), nullable=False)
    dispatch_id: Mapped[str] = mapped_column(
        Text, ForeignKey("swarm_dispatches.id", ondelete="CASCADE"), nullable=False
    )
    head_sha: Mapped[str] = mapped_column(Text, nullable=False)
    command: Mapped[str] = mapped_column(Text, nullable=False)
    exit_code: Mapped[int] = mapped_column(Integer, nullable=False)
    stdout_tail: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    reviewer_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    review_verdict: Mapped[str | None] = mapped_column(Text, nullable=True)
    review_notes: Mapped[str | None] = mapped_column(Text, nullable=True)
    verified_at: Mapped[str] = mapped_column(Text, nullable=False)


class SwarmTelemetrySummaryRow(Base):
    """毕业论文 `telemetry.v1` 多智能体协作六大维度聚合指标表。"""

    __tablename__ = "swarm_telemetry_summaries"

    swarm_id: Mapped[str] = mapped_column(Text, primary_key=True)
    schema_version: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="telemetry.v1",
        server_default="telemetry.v1",
    )
    server_version: Mapped[str] = mapped_column(Text, nullable=False)
    server_git_sha: Mapped[str] = mapped_column(Text, nullable=False)
    config_hash: Mapped[str] = mapped_column(Text, nullable=False)
    plan_hash: Mapped[str] = mapped_column(Text, nullable=False)
    summary_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    wall_clock_ms: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    sum_worker_active_ms: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    critical_path_ms: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    parallel_speedup: Mapped[float] = mapped_column(Float, nullable=False, default=0.0, server_default="0.0")
    total_tokens: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    coordination_overhead_ratio: Mapped[float] = mapped_column(Float, nullable=False, default=0.0, server_default="0.0")
    coordinator_peak_context_tokens: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    submit_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    verifier_reject_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    false_completion_rate: Mapped[float] = mapped_column(Float, nullable=False, default=0.0, server_default="0.0")
    ping_pong_blocked_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    final_pass: Mapped[int | None] = mapped_column(Integer, nullable=True)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class BotMessageRow(Base):
    """SQLite 持久化 Bot Mailbox 表（点对点问答/广播/交接 + W3C traceparent/tracestate）。"""

    __tablename__ = "bot_messages"
    __table_args__ = (
        CheckConstraint(
            "kind IN ('task', 'question', 'reply', 'broadcast', 'handoff', 'status')",
            name="ck_bot_messages_kind",
        ),
        CheckConstraint(
            "status IN ('pending', 'delivered', 'consumed', 'expired')",
            name="ck_bot_messages_status",
        ),
        Index(
            "idx_bot_messages_to_session_status",
            "to_session_id",
            "status",
            text("created_at ASC"),
            sqlite_where=text("to_session_id IS NOT NULL"),
        ),
        Index("idx_bot_messages_to_bot_status", "to_bot_id", "status", text("created_at ASC")),
        Index("idx_bot_messages_swarm_created", "swarm_id", text("created_at DESC")),
        Index(
            "idx_bot_messages_thread",
            "thread_id",
            text("created_at ASC"),
            sqlite_where=text("thread_id IS NOT NULL"),
        ),
        Index(
            "idx_bot_messages_reply_to",
            "reply_to_msg_id",
            sqlite_where=text("reply_to_msg_id IS NOT NULL"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    swarm_id: Mapped[str] = mapped_column(Text, nullable=False)
    from_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    from_bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="RESTRICT"), nullable=False)
    to_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    to_bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="RESTRICT"), nullable=False)
    thread_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    reply_to_msg_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bot_messages.id", ondelete="SET NULL"),
        nullable=True,
    )
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    payload_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    dispatch_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("swarm_dispatches.id", ondelete="SET NULL"),
        nullable=True,
    )
    traceparent: Mapped[str | None] = mapped_column(Text, nullable=True)
    tracestate: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    delivered_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    consumed_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    hop_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    dedupe_key: Mapped[str | None] = mapped_column(Text, nullable=True)
    awaits_answer: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    expires_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class MailboxDeliveryRow(Base):
    """邮箱消息幂等投递账本表（防止重启恢复或并发唤醒重复投递同一消息）。"""

    __tablename__ = "mailbox_deliveries"
    __table_args__ = (Index("idx_mailbox_deliveries_message", "message_id"),)

    session_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        primary_key=True,
    )
    message_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("bot_messages.id", ondelete="CASCADE"),
        primary_key=True,
    )
    operation_id: Mapped[str] = mapped_column(Text, nullable=False)
    delivered_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = [
    "BotMessageRow",
    "MailboxDeliveryRow",
    "SwarmDispatchRow",
    "SwarmTaskRow",
    "SwarmTelemetrySummaryRow",
    "VerificationReceiptRow",
]
