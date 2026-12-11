# pyright: strict
"""会话与执行域 ORM 模型（会话、节点拓扑、回退审计、Harness 线程映射、执行记录与队列）。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, Float, ForeignKey, Index, Integer, Text, UniqueConstraint, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class SessionRow(RevisionMixin, TimestampMixin, Base):
    """统一会话资源表（合并元信息、四级权限覆写、精确整型 Context 水位与扩展锚点留口）。"""

    __tablename__ = "sessions"
    __table_args__ = (
        CheckConstraint(
            "session_kind IN ('home', 'project', 'btw', 'delegation', 'workflow')",
            name="ck_sessions_kind",
        ),
        CheckConstraint(
            "permission_mode_override IS NULL OR "
            "permission_mode_override IN ('ask', 'accept_edits', 'smart_auto', 'full_access')",
            name="ck_sessions_permission_mode_override",
        ),
        CheckConstraint(
            "computer_target_override IS NULL OR computer_target_override IN ('local', 'cloud')",
            name="ck_sessions_computer_target_override",
        ),
        CheckConstraint("context_tokens >= 0", name="ck_sessions_context_tokens_nonneg"),
        CheckConstraint("context_prev_tokens >= 0", name="ck_sessions_context_prev_tokens_nonneg"),
        CheckConstraint("context_window >= 0", name="ck_sessions_context_window_nonneg"),
        Index(
            "uq_sessions_bot_home",
            "bot_id",
            unique=True,
            sqlite_where=text("session_kind = 'home' AND archived_at IS NULL"),
        ),
        Index("idx_sessions_bot_updated", "bot_id", "ephemeral", text("updated_at DESC")),
        Index("idx_sessions_project_wt", "project_id", "worktree_id", text("updated_at DESC")),
        Index("idx_sessions_fork_origin", "forked_from_session_id", "forked_at_node_id"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_kind: Mapped[str] = mapped_column(Text, nullable=False)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="RESTRICT"), nullable=False)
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
    harness_id: Mapped[str] = mapped_column(Text, nullable=False)
    harness_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    harness_ref_stale: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    pending_harness_switch: Mapped[str | None] = mapped_column(Text, nullable=True)
    parent_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    parent_call_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    forked_from_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    forked_at_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    fork_anchor_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    ephemeral: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    active_head_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    latest_seq: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_read_seq: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    title: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    pinned: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    muted: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    archived_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    model_override: Mapped[str | None] = mapped_column(Text, nullable=True)
    effort_override: Mapped[str | None] = mapped_column(Text, nullable=True)
    fast_override: Mapped[int | None] = mapped_column(Integer, nullable=True)
    permission_mode_override: Mapped[str | None] = mapped_column(Text, nullable=True)
    computer_target_override: Mapped[str | None] = mapped_column(Text, nullable=True)
    context_tokens: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    context_prev_tokens: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    context_window: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    context_breakdown_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_suggestion: Mapped[str | None] = mapped_column(Text, nullable=True)


class SessionNodeRow(Base):
    """DAG JSONL v4 轻量拓扑与字节偏移索引表（支持 O(k) pread 与活跃分支查询）。"""

    __tablename__ = "session_nodes"
    __table_args__ = (
        UniqueConstraint("session_id", "seq", name="uq_session_nodes_session_seq"),
        Index("idx_nodes_session_active_seq", "session_id", "is_on_active_branch", "seq"),
        Index("idx_nodes_session_parent", "session_id", "parent_node_id"),
    )

    node_id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    parent_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    seq: Mapped[int] = mapped_column(Integer, nullable=False)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    role: Mapped[str | None] = mapped_column(Text, nullable=True)
    reply_to_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    run_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    input_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    source_kind: Mapped[str | None] = mapped_column(Text, nullable=True)
    source_connector_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    git_checkpoint_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    has_file_changes: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    byte_offset: Mapped[int] = mapped_column(Integer, nullable=False)
    byte_length: Mapped[int] = mapped_column(Integer, nullable=False)
    has_images: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    token_estimate: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    is_on_active_branch: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class SessionRewindRow(Base):
    """非破坏性会话回退与服务端 Restore 审计表。"""

    __tablename__ = "session_rewinds"
    __table_args__ = (Index("idx_rewinds_session", "session_id", text("created_at DESC")),)

    rewind_id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    prev_head_node_id: Mapped[str] = mapped_column(Text, nullable=False)
    new_head_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    prev_harness_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    discarded_count: Mapped[int] = mapped_column(Integer, nullable=False)
    prefill_text: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    git_checkpoint_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    restored_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class SessionHarnessThreadRow(Base):
    """单会话多 Harness 原生线程引用与增量同步水位表（支撑同会话往返切换 Delta Sync）。"""

    __tablename__ = "session_harness_threads"
    __table_args__ = (Index("idx_session_harness_threads_updated", "session_id", text("updated_at DESC")),)

    session_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        primary_key=True,
    )
    harness_id: Mapped[str] = mapped_column(Text, primary_key=True)
    native_ref: Mapped[str] = mapped_column(Text, nullable=False)
    synced_up_to_node_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class RunRow(Base):
    """执行记录与 FinOps 用量表（单 Session 至多 1 个活跃 Run）。"""

    __tablename__ = "runs"
    __table_args__ = (
        CheckConstraint(
            "status IN ('queued', 'running', 'waiting_for_user', 'waiting_for_peer', "
            "'completed', 'failed', 'cancelled', 'interrupted')",
            name="ck_runs_status",
        ),
        CheckConstraint(
            "trigger_kind IN ('user', 'workflow', 'delegation', 'connector', "
            "'approval_resume', 'mailbox_wake', 'memory_tidy')",
            name="ck_runs_trigger_kind",
        ),
        Index(
            "uq_runs_one_active_per_session",
            "session_id",
            unique=True,
            sqlite_where=text("status IN ('running', 'waiting_for_user', 'waiting_for_peer')"),
        ),
        Index("idx_runs_scheduler", "status", text("priority DESC"), text("created_at ASC")),
        Index("idx_runs_session_created", "session_id", text("created_at DESC")),
        Index("idx_runs_usage_agg", text("created_at DESC"), "harness_id", "bot_id"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="RESTRICT"), nullable=False)
    harness_id: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False)
    trigger_kind: Mapped[str] = mapped_column(Text, nullable=False)
    priority: Mapped[int] = mapped_column(Integer, nullable=False, default=100, server_default="100")
    harness_pid: Mapped[int | None] = mapped_column(Integer, nullable=True)
    trace_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    parent_span_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    usage_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    cost_usd_est: Mapped[float] = mapped_column(Float, nullable=False, default=0.0, server_default="0.0")
    cache_savings_usd_est: Mapped[float] = mapped_column(Float, nullable=False, default=0.0, server_default="0.0")
    error_code: Mapped[str | None] = mapped_column(Text, nullable=True)
    error_message: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    started_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    ended_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    swarm_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    dispatch_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    timeout_seconds: Mapped[float | None] = mapped_column(Float, nullable=True)
    infra_retry_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")


class RunQueueItemRow(TimestampMixin, Base):
    """运行中 Steer/Queue 消息缓冲队列表。"""

    __tablename__ = "run_queue_items"
    __table_args__ = (
        CheckConstraint("delivery_mode IN ('auto', 'steer', 'queue')", name="ck_run_queue_delivery_mode"),
        CheckConstraint(
            "status IN ('queued', 'steering', 'injected', 'consumed', 'cancelled')",
            name="ck_run_queue_status",
        ),
        Index("idx_run_queue_session", "session_id", "status", text("position ASC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    delivery_mode: Mapped[str] = mapped_column(Text, nullable=False, default="auto", server_default="auto")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="queued", server_default="queued")
    input_id: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    position: Mapped[int] = mapped_column(Integer, nullable=False)
    trigger_kind: Mapped[str] = mapped_column(
        Text, nullable=False, default="user", server_default="user", sort_order=201
    )
    priority: Mapped[int] = mapped_column(Integer, nullable=False, default=100, server_default="100", sort_order=202)
    swarm_id: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=203)
    dispatch_id: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=204)
    traceparent: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=205)
    tracestate: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=206)
    not_before_at: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=207)


__all__ = [
    "RunQueueItemRow",
    "RunRow",
    "SessionHarnessThreadRow",
    "SessionNodeRow",
    "SessionRewindRow",
    "SessionRow",
]
