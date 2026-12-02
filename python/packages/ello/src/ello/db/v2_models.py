"""Ello v2 控制面 29 张 SQLite 规范表 SQLAlchemy 2.0 强类型 ORM 模型。

表结构完整覆盖 23 张核心业务表 + 3 张浏览器/批注预留表 + 3 张同步/幂等/设置系统表，
严格保留 `kb_*` 与 `canvas_*` 表前缀不占用。
"""

from __future__ import annotations

from sqlalchemy import (
    CheckConstraint,
    Float,
    ForeignKey,
    Index,
    Integer,
    Text,
    UniqueConstraint,
    text,
)
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column


class V2Base(DeclarativeBase):
    """Ello v2 控制面 29 表 ORM 基类。"""


# ==================== 1. Bots & Projects & Worktrees ====================


class BotRow(V2Base):
    """一等数字同事主体表（不可变 ULID id + 可变唯一 handle）。"""

    __tablename__ = "bots"
    __table_args__ = (
        CheckConstraint(
            "default_permission_mode IN ('inherit', 'ask', 'accept_edits', 'smart_auto', 'full_access')",
            name="ck_bots_default_permission_mode",
        ),
        CheckConstraint("computer_target IN ('local', 'cloud')", name="ck_bots_computer_target"),
        CheckConstraint(
            "who_can_ask IN ('owner_only', 'whitelist', 'any_connector_peer')",
            name="ck_bots_who_can_ask",
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    handle: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    display_name: Mapped[str] = mapped_column(Text, nullable=False)
    role: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    icon: Mapped[str] = mapped_column(Text, nullable=False, default="code", server_default="code")
    color: Mapped[str] = mapped_column(Text, nullable=False, default="indigo", server_default="indigo")
    avatar_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    enabled: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    paused: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    muted: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    archived_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_harness_id: Mapped[str] = mapped_column(Text, nullable=False, default="native", server_default="native")
    default_model: Mapped[str | None] = mapped_column(Text, nullable=True)
    fallback_model: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_effort: Mapped[str] = mapped_column(Text, nullable=False, default="medium", server_default="medium")
    default_fast: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    default_permission_mode: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="inherit",
        server_default="inherit",
    )
    computer_target: Mapped[str] = mapped_column(Text, nullable=False, default="local", server_default="local")
    who_can_ask: Mapped[str] = mapped_column(Text, nullable=False, default="owner_only", server_default="owner_only")
    tools_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    allowed_skills_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    patrol_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    mem_tidy_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    notify_prefs_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    soul_revision: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class ProjectRow(V2Base):
    """受管根项目表（支持递归发现嵌套 Git 子仓清单）。"""

    __tablename__ = "projects"

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    root_path: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    host_id: Mapped[str] = mapped_column(Text, nullable=False, default="local", server_default="local")
    is_git_repo: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    nested_repos_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    default_branch: Mapped[str | None] = mapped_column(Text, nullable=True)
    repo_remote: Mapped[str | None] = mapped_column(Text, nullable=True)
    git_provider: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    archived_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class BotProjectRow(V2Base):
    """Bot 与 Project 的多对多授权关联表。"""

    __tablename__ = "bot_projects"
    __table_args__ = (CheckConstraint("access_role IN ('member', 'readonly')", name="ck_bot_projects_access_role"),)

    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), primary_key=True)
    access_role: Mapped[str] = mapped_column(Text, nullable=False, default="member", server_default="member")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class WorktreeRow(V2Base):
    """Project 下的一等研发 Worktree 表（支持嵌套子仓路径与 Bot 归属去重）。"""

    __tablename__ = "worktrees"
    __table_args__ = (
        CheckConstraint(
            "kanban_status IN ('todo', 'in_progress', 'in_review', 'done')",
            name="ck_worktrees_kanban_status",
        ),
        CheckConstraint("sleep_state IN ('active', 'sleeping')", name="ck_worktrees_sleep_state"),
        Index("idx_worktrees_project", "project_id", text("updated_at DESC")),
        Index("idx_worktrees_owner_bot", "owner_bot_id", sqlite_where=text("owner_bot_id IS NOT NULL")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), nullable=False)
    repo_rel_path: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    path: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    branch: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    base_branch: Mapped[str | None] = mapped_column(Text, nullable=True)
    is_primary: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    owner_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    parent_worktree_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("worktrees.id", ondelete="SET NULL"),
        nullable=True,
    )
    display_name: Mapped[str | None] = mapped_column(Text, nullable=True)
    emoji: Mapped[str | None] = mapped_column(Text, nullable=True)
    kanban_status: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="in_progress",
        server_default="in_progress",
    )
    sleep_state: Mapped[str] = mapped_column(Text, nullable=False, default="active", server_default="active")
    notes_md: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    linked_refs_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


# ==================== 2. Sessions, DAG Nodes, Rewinds, Runs & Queue ====================


class SessionRow(V2Base):
    """统一会话资源表（合并元信息、四级权限覆写、精确整型 Context 水位与 v3 fork_anchor_json 留口）。"""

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
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class SessionNodeRow(V2Base):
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


class SessionRewindRow(V2Base):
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


class SessionHarnessThreadRow(V2Base):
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


class RunRow(V2Base):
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


class RunQueueItemRow(V2Base):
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
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


# ==================== 3. Unified Inbox, Connectors, Workflows & Outbox ====================


class InboxItemRow(V2Base):
    """统一人工介入收件箱表（覆盖 7 类待办：cmd/choice/fail/memory_candidate/browser_*/computer_*）。"""

    __tablename__ = "inbox_items"
    __table_args__ = (
        CheckConstraint(
            "kind IN ('cmd', 'choice', 'fail', 'memory_candidate', "
            "'browser_handoff', 'browser_write', 'computer_foreground')",
            name="ck_inbox_items_kind",
        ),
        CheckConstraint(
            "state IN ('pending', 'resolved', 'rejected', 'ignored', 'expired')",
            name="ck_inbox_items_state",
        ),
        Index("idx_inbox_state_created", "state", text("created_at DESC")),
        Index("idx_inbox_session_call", "session_id", "call_id", sqlite_where=text("call_id IS NOT NULL")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    state: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=True,
    )
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    call_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    title: Mapped[str] = mapped_column(Text, nullable=False)
    summary: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    args_hash: Mapped[str | None] = mapped_column(Text, nullable=True)
    resolution_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    decided_via: Mapped[str | None] = mapped_column(Text, nullable=True)
    expires_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    resolved_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class ConnectorRow(V2Base):
    """可插拔外部连接器配置与运行态表（仅保存 secret_ref，绝不落盘明文凭据）。"""

    __tablename__ = "connectors"
    __table_args__ = (
        CheckConstraint(
            "transport_mode IS NULL OR transport_mode IN ('forward', 'reverse', 'websocket', 'polling')",
            name="ck_connectors_transport_mode",
        ),
        CheckConstraint(
            "connection_state IN ('connected', 'connecting', 'disconnected', 'error')",
            name="ck_connectors_connection_state",
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    mark: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    enabled: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    transport_mode: Mapped[str | None] = mapped_column(Text, nullable=True)
    endpoint: Mapped[str | None] = mapped_column(Text, nullable=True)
    app_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    secret_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    default_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    connection_state: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="disconnected",
        server_default="disconnected",
    )
    last_error: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_connected_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class WorkflowRow(V2Base):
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
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class WorkflowRunRow(V2Base):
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


class ConnectorWhitelistRow(V2Base):
    """连接器结构化联系人白名单表。"""

    __tablename__ = "connector_whitelist"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    peer_id: Mapped[str] = mapped_column(Text, primary_key=True)
    peer_kind: Mapped[str] = mapped_column(Text, nullable=False, default="dm", server_default="dm")
    display_name: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    note: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class ConnectorBotAclRow(V2Base):
    """连接器允许路由访问的 Bot 权限表。"""

    __tablename__ = "connector_bot_acl"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)


class ConnectorRouteRow(V2Base):
    """连接器联系人与目标 Bot 的活跃会话路由表。"""

    __tablename__ = "connector_routes"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    peer_id: Mapped[str] = mapped_column(Text, primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)
    active_session_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=False,
    )
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class OutboxItemRow(V2Base):
    """泛化出站可靠投递队列表（按 connector_id + peer_id 投递）。"""

    __tablename__ = "outbox_items"
    __table_args__ = (
        CheckConstraint(
            "kind IN ('reply', 'proactive', 'inbox_prompt', 'workflow')",
            name="ck_outbox_items_kind",
        ),
        CheckConstraint(
            "status IN ('pending', 'sending', 'sent', 'uncertain', 'dead', 'cancelled')",
            name="ck_outbox_items_status",
        ),
        Index("idx_outbox_status_retry", "status", "next_retry_at"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), nullable=False)
    peer_id: Mapped[str] = mapped_column(Text, nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    idem_key: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    attempts: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_error: Mapped[str | None] = mapped_column(Text, nullable=True)
    next_retry_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


# ==================== 4. Code Comments, Memory Tidy & 05 Reserved Tables ====================


class CodeCommentRow(V2Base):
    """行级代码审阅批注表。"""

    __tablename__ = "code_comments"
    __table_args__ = (
        CheckConstraint("side IN ('file', 'new', 'old')", name="ck_code_comments_side"),
        CheckConstraint("status IN ('open', 'sent', 'resolved')", name="ck_code_comments_status"),
        Index("idx_code_comments_session", "session_id", "status"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), nullable=False)
    worktree_id: Mapped[str] = mapped_column(Text, ForeignKey("worktrees.id", ondelete="CASCADE"), nullable=False)
    file_path: Mapped[str] = mapped_column(Text, nullable=False)
    commit_sha: Mapped[str | None] = mapped_column(Text, nullable=True)
    start_line: Mapped[int] = mapped_column(Integer, nullable=False)
    end_line: Mapped[int] = mapped_column(Integer, nullable=False)
    side: Mapped[str] = mapped_column(Text, nullable=False, default="file", server_default="file")
    body: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="open", server_default="open")
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class MemoryTidyRunRow(V2Base):
    """记忆自动整理与一键撤回审计表。"""

    __tablename__ = "memory_tidy_runs"
    __table_args__ = (
        CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'undone')",
            name="ck_memory_tidy_runs_status",
        ),
        Index("idx_memory_tidy_bot", "bot_id", text("created_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    status: Mapped[str] = mapped_column(Text, nullable=False)
    snapshot_dir: Mapped[str] = mapped_column(Text, nullable=False)
    sessions_scanned: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    changes_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    diff_summary_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    duration_ms: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    undone_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class BrowserProfileRow(V2Base):
    """浏览器隔离分区 Profile 表（05 扩展点）。"""

    __tablename__ = "browser_profiles"
    __table_args__ = (
        CheckConstraint("scope_kind IN ('global', 'project', 'bot')", name="ck_browser_profiles_scope_kind"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    scope_kind: Mapped[str] = mapped_column(Text, nullable=False)
    owner_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    partition_key: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class BrowserTabRow(V2Base):
    """内嵌/无头浏览器标签页元数据表（ID 前缀 `btab_`，对应 A2 规范）。"""

    __tablename__ = "browser_tabs"
    __table_args__ = (
        CheckConstraint("host_kind IN ('desktop', 'headless')", name="ck_browser_tabs_host_kind"),
        Index("idx_browser_tabs_session", "session_id", text("last_active_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=True,
    )
    project_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("projects.id", ondelete="SET NULL"),
        nullable=True,
    )
    profile_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("browser_profiles.id", ondelete="CASCADE"),
        nullable=False,
    )
    url: Mapped[str] = mapped_column(Text, nullable=False, default="about:blank", server_default="about:blank")
    title: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    host_kind: Mapped[str] = mapped_column(Text, nullable=False, default="desktop", server_default="desktop")
    is_pinned: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_active_at: Mapped[str] = mapped_column(Text, nullable=False)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class PageAnnotationRow(V2Base):
    """页面批注与 Design Mode 反馈表（使用 `browser_tab_id` 与 `payload_json.anchor` 子键约定）。"""

    __tablename__ = "page_annotations"
    __table_args__ = (
        CheckConstraint("intent IN ('change', 'question')", name="ck_page_annotations_intent"),
        CheckConstraint("priority IN ('low', 'normal', 'high')", name="ck_page_annotations_priority"),
        CheckConstraint("status IN ('draft', 'sent', 'resolved')", name="ck_page_annotations_status"),
        Index("idx_page_annotations_session", "session_id", "status"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    browser_tab_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("browser_tabs.id", ondelete="SET NULL"),
        nullable=True,
    )
    intent: Mapped[str] = mapped_column(Text, nullable=False, default="change", server_default="change")
    priority: Mapped[str] = mapped_column(Text, nullable=False, default="normal", server_default="normal")
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="draft", server_default="draft")
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


# ==================== 5. Sync Journal, Idempotency & Settings ====================


class ChangeEventRow(V2Base):
    """全局增量变更流水表（`entity` 为开放 TEXT，原生放行 `kb`/`canvas` 等领域）。"""

    __tablename__ = "change_events"
    __table_args__ = (
        CheckConstraint(
            "action IN ('created', 'updated', 'deleted', 'state_changed')",
            name="ck_change_events_action",
        ),
        {"sqlite_autoincrement": True},
    )

    seq: Mapped[int] = mapped_column(Integer, primary_key=True, autoincrement=True)
    entity: Mapped[str] = mapped_column(Text, nullable=False)
    action: Mapped[str] = mapped_column(Text, nullable=False)
    entity_id: Mapped[str] = mapped_column(Text, nullable=False)
    scope_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    revision: Mapped[int | None] = mapped_column(Integer, nullable=True)
    patch_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class IdempotencyKeyRow(V2Base):
    """写接口幂等键缓存表（默认 24h TTL）。"""

    __tablename__ = "idempotency_keys"
    __table_args__ = (Index("idx_idempotency_keys_expires", "expires_at"),)

    idem_key: Mapped[str] = mapped_column(Text, primary_key=True)
    method: Mapped[str] = mapped_column(Text, nullable=False)
    route: Mapped[str] = mapped_column(Text, nullable=False)
    request_hash: Mapped[str] = mapped_column(Text, nullable=False)
    status_code: Mapped[int] = mapped_column(Integer, nullable=False)
    response_json: Mapped[str] = mapped_column(Text, nullable=False)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    expires_at: Mapped[str] = mapped_column(Text, nullable=False)


class AppSettingRow(V2Base):
    """全局控制面动态配置键值表。"""

    __tablename__ = "app_settings"

    key: Mapped[str] = mapped_column(Text, primary_key=True)
    value_json: Mapped[str] = mapped_column(Text, nullable=False)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


# ==================== 6. Native Swarm & Persistent Bot Mailbox (ADR-2) ====================


class SwarmTaskRow(V2Base):
    """Swarm 任务表（持有权威 `active_dispatch_id` Fencing Token）。"""

    __tablename__ = "swarm_tasks"
    __table_args__ = (
        CheckConstraint(
            "status IN ('pending', 'running', 'blocked', 'completed', 'failed', 'cancelled')",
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
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class SwarmDispatchRow(V2Base):
    """Swarm 派发尝试账本（单调递增 attempt + W3C traceparent/tracestate 透传）。"""

    __tablename__ = "swarm_dispatches"
    __table_args__ = (
        CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'stale', 'cancelled')",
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


class BotMessageRow(V2Base):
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


__all__ = [
    "AppSettingRow",
    "BotMessageRow",
    "BotProjectRow",
    "BotRow",
    "BrowserProfileRow",
    "BrowserTabRow",
    "ChangeEventRow",
    "CodeCommentRow",
    "ConnectorBotAclRow",
    "ConnectorRouteRow",
    "ConnectorRow",
    "ConnectorWhitelistRow",
    "IdempotencyKeyRow",
    "InboxItemRow",
    "MemoryTidyRunRow",
    "OutboxItemRow",
    "PageAnnotationRow",
    "ProjectRow",
    "RunQueueItemRow",
    "RunRow",
    "SessionHarnessThreadRow",
    "SessionNodeRow",
    "SessionRewindRow",
    "SessionRow",
    "SwarmDispatchRow",
    "SwarmTaskRow",
    "V2Base",
    "WorkflowRow",
    "WorkflowRunRow",
    "WorktreeRow",
]
