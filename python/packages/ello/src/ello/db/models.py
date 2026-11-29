"""Ello 服务控制面 SQLAlchemy 2.0 强类型 ORM 模型。"""

from sqlalchemy import (
    CheckConstraint,
    ForeignKey,
    Index,
    Integer,
    Text,
    UniqueConstraint,
    text,
)
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column


class Base(DeclarativeBase):
    """控制面 ORM 模型基类。"""


class Session(Base):
    """会话索引表。"""

    __tablename__ = "sessions"
    __table_args__ = (
        CheckConstraint("harness IN ('native', 'claude-code', 'antigravity')", name="ck_sessions_harness"),
        CheckConstraint("(parent_id IS NULL) = (parent_call_id IS NULL)", name="ck_sessions_parent_pair"),
        Index("sessions_updated", text("updated_at DESC")),
        Index("sessions_parent", "parent_id"),
        Index("sessions_timer", "timer_id"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    agent: Mapped[str] = mapped_column(Text, nullable=False)
    harness: Mapped[str] = mapped_column(Text, nullable=False)
    parent_id: Mapped[str | None] = mapped_column(Text, ForeignKey("sessions.id"), nullable=True)
    parent_call_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    timer_id: Mapped[int | None] = mapped_column(Integer, ForeignKey("timers.id"), nullable=True)
    title: Mapped[str | None] = mapped_column(Text, nullable=True)
    cwd: Mapped[str] = mapped_column(Text, nullable=False)
    harness_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    raw_format: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class Route(Base):
    """渠道当前会话路由表。"""

    __tablename__ = "routes"

    channel: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id"), nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class Event(Base):
    """统一入站事件队列表。"""

    __tablename__ = "events"
    __table_args__ = (
        CheckConstraint("status IN ('pending', 'claimed', 'done', 'failed')", name="ck_events_status"),
        UniqueConstraint("source", "external_id", name="uq_events_source_external_id"),
        Index("events_pending", "status", "session_id", "id"),
    )

    id: Mapped[int] = mapped_column(Integer, primary_key=True)
    source: Mapped[str] = mapped_column(Text, nullable=False)
    external_id: Mapped[str] = mapped_column(Text, nullable=False)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id"), nullable=False)
    payload: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id"), nullable=True)
    attempts: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    error: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class Run(Base):
    """执行记录表。"""

    __tablename__ = "runs"
    __table_args__ = (
        CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')",
            name="ck_runs_status",
        ),
        Index("runs_status", "status"),
        Index("runs_session", "session_id", text("started_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id"), nullable=False)
    agent: Mapped[str] = mapped_column(Text, nullable=False)
    harness: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="running", server_default="running")
    attempt: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    resumed_from: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id"), nullable=True)
    harness_pid: Mapped[int | None] = mapped_column(Integer, nullable=True)
    attended: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    error_code: Mapped[str | None] = mapped_column(Text, nullable=True)
    error_message: Mapped[str | None] = mapped_column(Text, nullable=True)
    usage: Mapped[str | None] = mapped_column(Text, nullable=True)
    started_at: Mapped[str] = mapped_column(Text, nullable=False)
    ended_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class Timer(Base):
    """持久化单次提醒与周期日程表。"""

    __tablename__ = "timers"
    __table_args__ = (
        CheckConstraint("kind IN ('followup', 'schedule')", name="ck_timers_kind"),
        CheckConstraint("status IN ('active', 'paused', 'done', 'cancelled')", name="ck_timers_status"),
        CheckConstraint("created_by IN ('agent', 'system')", name="ck_timers_created_by"),
        CheckConstraint("(kind = 'schedule') = (cron IS NOT NULL)", name="ck_timers_schedule_cron"),
        Index("timers_due", "status", "next_fire_at"),
    )

    id: Mapped[int] = mapped_column(Integer, primary_key=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    name: Mapped[str | None] = mapped_column(Text, nullable=True)
    prompt: Mapped[str] = mapped_column(Text, nullable=False)
    session_id: Mapped[str | None] = mapped_column(Text, ForeignKey("sessions.id"), nullable=True)
    cron: Mapped[str | None] = mapped_column(Text, nullable=True)
    timezone: Mapped[str | None] = mapped_column(Text, nullable=True)
    next_fire_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="active", server_default="active")
    created_by: Mapped[str] = mapped_column(Text, nullable=False)
    last_fired_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_event_id: Mapped[int | None] = mapped_column(Integer, ForeignKey("events.id"), nullable=True)
    skipped: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class OutboxRow(Base):
    """待发送队列主表。"""

    __tablename__ = "outbox"
    __table_args__ = (
        CheckConstraint("kind IN ('reply', 'message', 'proactive', 'notice', 'approval')", name="ck_outbox_kind"),
        CheckConstraint(
            "status IN ('pending', 'sent', 'uncertain', 'dead', 'cancelled')",
            name="ck_outbox_status",
        ),
        Index("outbox_due", "status", "next_attempt_at"),
    )

    id: Mapped[int] = mapped_column(Integer, primary_key=True)
    idem_key: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id"), nullable=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id"), nullable=False)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    channel: Mapped[str] = mapped_column(Text, nullable=False)
    text: Mapped[str] = mapped_column(Text, nullable=False)
    reply_to: Mapped[str | None] = mapped_column(Text, nullable=True)
    not_before: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    attempts: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    next_attempt_at: Mapped[str] = mapped_column(Text, nullable=False)
    error: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    sent_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    carried_to: Mapped[str | None] = mapped_column(Text, ForeignKey("sessions.id"), nullable=True)


class OutboxPart(Base):
    """待发送队列分片表。"""

    __tablename__ = "outbox_parts"
    __table_args__ = (
        CheckConstraint(
            "status IN ('pending', 'sending', 'sent', 'uncertain', 'failed')",
            name="ck_outbox_parts_status",
        ),
        Index("outbox_parts_external", "external_id"),
    )

    outbox_id: Mapped[int] = mapped_column(Integer, ForeignKey("outbox.id"), primary_key=True)
    part: Mapped[int] = mapped_column(Integer, primary_key=True)
    text: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    sending_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    external_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    sent_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class Approval(Base):
    """权限门禁审批表。"""

    __tablename__ = "approvals"
    __table_args__ = (
        CheckConstraint(
            "status IN ('pending', 'allowed', 'denied', 'executing', 'executed', 'failed', 'uncertain')",
            name="ck_approvals_status",
        ),
        UniqueConstraint("session_id", "call_id", name="uq_approvals_session_call"),
        Index("approvals_answer_mid", "answer_mid", unique=True, sqlite_where=text("answer_mid IS NOT NULL")),
        Index("approvals_status", "status"),
    )

    id: Mapped[int] = mapped_column(Integer, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id"), nullable=False)
    run_id: Mapped[str] = mapped_column(Text, ForeignKey("runs.id"), nullable=False)
    call_id: Mapped[str] = mapped_column(Text, nullable=False)
    tool: Mapped[str] = mapped_column(Text, nullable=False)
    arguments: Mapped[str] = mapped_column(Text, nullable=False)
    answer_mid: Mapped[str | None] = mapped_column(Text, nullable=True)
    read_version: Mapped[str | None] = mapped_column(Text, nullable=True)
    args_hash: Mapped[str] = mapped_column(Text, nullable=False)
    summary: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    decided_via: Mapped[str | None] = mapped_column(Text, nullable=True)
    result: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class Change(Base):
    """变更流水表。"""

    __tablename__ = "changes"
    __table_args__ = (
        CheckConstraint(
            "entity IN ('session', 'run', 'timer', 'outbox', 'approval', 'memory', 'models')",
            name="ck_changes_entity",
        ),
        {"sqlite_autoincrement": True},
    )

    seq: Mapped[int] = mapped_column(Integer, primary_key=True, autoincrement=True)
    entity: Mapped[str] = mapped_column(Text, nullable=False)
    entity_id: Mapped[str] = mapped_column(Text, nullable=False)
    at: Mapped[str] = mapped_column(Text, nullable=False)
