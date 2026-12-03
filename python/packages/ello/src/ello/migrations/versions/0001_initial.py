# pyright: strict
"""初始化 Ello 控制面全部 29 张 SQLite 规范表与索引。

Revision ID: 0001_initial
Revises:
Create Date: 2026-12-03 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0001_initial"
down_revision: str | Sequence[str] | None = None
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def _create_bot_workspace_tables() -> None:
    op.create_table(
        "bots",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("handle", sa.Text(), nullable=False),
        sa.Column("display_name", sa.Text(), nullable=False),
        sa.Column("role", sa.Text(), server_default="", nullable=False),
        sa.Column("icon", sa.Text(), server_default="code", nullable=False),
        sa.Column("color", sa.Text(), server_default="indigo", nullable=False),
        sa.Column("avatar_ref", sa.Text(), nullable=True),
        sa.Column("enabled", sa.Integer(), server_default="1", nullable=False),
        sa.Column("paused", sa.Integer(), server_default="0", nullable=False),
        sa.Column("muted", sa.Integer(), server_default="0", nullable=False),
        sa.Column("archived_at", sa.Text(), nullable=True),
        sa.Column("default_harness_id", sa.Text(), server_default="native", nullable=False),
        sa.Column("default_model", sa.Text(), nullable=True),
        sa.Column("fallback_model", sa.Text(), nullable=True),
        sa.Column("default_effort", sa.Text(), server_default="medium", nullable=False),
        sa.Column("default_fast", sa.Integer(), server_default="0", nullable=False),
        sa.Column("default_permission_mode", sa.Text(), server_default="inherit", nullable=False),
        sa.Column("computer_target", sa.Text(), server_default="local", nullable=False),
        sa.Column("who_can_ask", sa.Text(), server_default="owner_only", nullable=False),
        sa.Column("tools_config_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("allowed_skills_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("patrol_config_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("mem_tidy_config_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("notify_prefs_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("soul_revision", sa.Text(), server_default="", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "default_permission_mode IN ('inherit', 'ask', 'accept_edits', 'smart_auto', 'full_access')",
            name="ck_bots_default_permission_mode",
        ),
        sa.CheckConstraint("computer_target IN ('local', 'cloud')", name="ck_bots_computer_target"),
        sa.CheckConstraint(
            "who_can_ask IN ('owner_only', 'whitelist', 'any_connector_peer')",
            name="ck_bots_who_can_ask",
        ),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("handle"),
    )

    op.create_table(
        "projects",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("root_path", sa.Text(), nullable=False),
        sa.Column("host_id", sa.Text(), server_default="local", nullable=False),
        sa.Column("is_git_repo", sa.Integer(), server_default="0", nullable=False),
        sa.Column("nested_repos_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("default_branch", sa.Text(), nullable=True),
        sa.Column("repo_remote", sa.Text(), nullable=True),
        sa.Column("git_provider", sa.Text(), nullable=True),
        sa.Column("default_bot_id", sa.Text(), nullable=True),
        sa.Column("archived_at", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["default_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("root_path"),
    )

    op.create_table(
        "bot_projects",
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("project_id", sa.Text(), nullable=False),
        sa.Column("access_role", sa.Text(), server_default="member", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("access_role IN ('member', 'readonly')", name="ck_bot_projects_access_role"),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("bot_id", "project_id"),
    )

    op.create_table(
        "worktrees",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("project_id", sa.Text(), nullable=False),
        sa.Column("repo_rel_path", sa.Text(), server_default="", nullable=False),
        sa.Column("path", sa.Text(), nullable=False),
        sa.Column("branch", sa.Text(), server_default="", nullable=False),
        sa.Column("base_branch", sa.Text(), nullable=True),
        sa.Column("is_primary", sa.Integer(), server_default="0", nullable=False),
        sa.Column("owner_bot_id", sa.Text(), nullable=True),
        sa.Column("parent_worktree_id", sa.Text(), nullable=True),
        sa.Column("display_name", sa.Text(), nullable=True),
        sa.Column("emoji", sa.Text(), nullable=True),
        sa.Column("kanban_status", sa.Text(), server_default="in_progress", nullable=False),
        sa.Column("sleep_state", sa.Text(), server_default="active", nullable=False),
        sa.Column("notes_md", sa.Text(), server_default="", nullable=False),
        sa.Column("linked_refs_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "kanban_status IN ('todo', 'in_progress', 'in_review', 'done')",
            name="ck_worktrees_kanban_status",
        ),
        sa.CheckConstraint("sleep_state IN ('active', 'sleeping')", name="ck_worktrees_sleep_state"),
        sa.ForeignKeyConstraint(["owner_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["parent_worktree_id"], ["worktrees.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("path"),
    )
    op.create_index("idx_worktrees_project", "worktrees", ["project_id", sa.text("updated_at DESC")])
    op.create_index(
        "idx_worktrees_owner_bot",
        "worktrees",
        ["owner_bot_id"],
        sqlite_where=sa.text("owner_bot_id IS NOT NULL"),
    )


def _create_session_run_tables() -> None:
    op.create_table(
        "sessions",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_kind", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("project_id", sa.Text(), nullable=True),
        sa.Column("worktree_id", sa.Text(), nullable=True),
        sa.Column("harness_id", sa.Text(), nullable=False),
        sa.Column("harness_ref", sa.Text(), nullable=True),
        sa.Column("harness_ref_stale", sa.Integer(), server_default="0", nullable=False),
        sa.Column("pending_harness_switch", sa.Text(), nullable=True),
        sa.Column("parent_session_id", sa.Text(), nullable=True),
        sa.Column("parent_call_id", sa.Text(), nullable=True),
        sa.Column("forked_from_session_id", sa.Text(), nullable=True),
        sa.Column("forked_at_node_id", sa.Text(), nullable=True),
        sa.Column("fork_anchor_json", sa.Text(), nullable=True),
        sa.Column("ephemeral", sa.Integer(), server_default="0", nullable=False),
        sa.Column("active_head_node_id", sa.Text(), nullable=True),
        sa.Column("latest_seq", sa.Integer(), server_default="0", nullable=False),
        sa.Column("last_read_seq", sa.Integer(), server_default="0", nullable=False),
        sa.Column("title", sa.Text(), server_default="", nullable=False),
        sa.Column("pinned", sa.Integer(), server_default="0", nullable=False),
        sa.Column("muted", sa.Integer(), server_default="0", nullable=False),
        sa.Column("archived_at", sa.Text(), nullable=True),
        sa.Column("model_override", sa.Text(), nullable=True),
        sa.Column("effort_override", sa.Text(), nullable=True),
        sa.Column("fast_override", sa.Integer(), nullable=True),
        sa.Column("permission_mode_override", sa.Text(), nullable=True),
        sa.Column("computer_target_override", sa.Text(), nullable=True),
        sa.Column("context_tokens", sa.Integer(), server_default="0", nullable=False),
        sa.Column("context_prev_tokens", sa.Integer(), server_default="0", nullable=False),
        sa.Column("context_window", sa.Integer(), server_default="0", nullable=False),
        sa.Column("context_breakdown_json", sa.Text(), nullable=True),
        sa.Column("last_suggestion", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "session_kind IN ('home', 'project', 'btw', 'delegation', 'workflow')",
            name="ck_sessions_kind",
        ),
        sa.CheckConstraint(
            "permission_mode_override IS NULL OR "
            "permission_mode_override IN ('ask', 'accept_edits', 'smart_auto', 'full_access')",
            name="ck_sessions_permission_mode_override",
        ),
        sa.CheckConstraint(
            "computer_target_override IS NULL OR computer_target_override IN ('local', 'cloud')",
            name="ck_sessions_computer_target_override",
        ),
        sa.CheckConstraint("context_tokens >= 0", name="ck_sessions_context_tokens_nonneg"),
        sa.CheckConstraint("context_prev_tokens >= 0", name="ck_sessions_context_prev_tokens_nonneg"),
        sa.CheckConstraint("context_window >= 0", name="ck_sessions_context_window_nonneg"),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["forked_from_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["parent_session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "uq_sessions_bot_home",
        "sessions",
        ["bot_id"],
        unique=True,
        sqlite_where=sa.text("session_kind = 'home' AND archived_at IS NULL"),
    )
    op.create_index("idx_sessions_bot_updated", "sessions", ["bot_id", "ephemeral", sa.text("updated_at DESC")])
    op.create_index("idx_sessions_project_wt", "sessions", ["project_id", "worktree_id", sa.text("updated_at DESC")])

    op.create_table(
        "session_nodes",
        sa.Column("node_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("parent_node_id", sa.Text(), nullable=True),
        sa.Column("seq", sa.Integer(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("role", sa.Text(), nullable=True),
        sa.Column("reply_to_node_id", sa.Text(), nullable=True),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("input_id", sa.Text(), nullable=True),
        sa.Column("source_kind", sa.Text(), nullable=True),
        sa.Column("source_connector_id", sa.Text(), nullable=True),
        sa.Column("git_checkpoint_ref", sa.Text(), nullable=True),
        sa.Column("has_file_changes", sa.Integer(), server_default="0", nullable=False),
        sa.Column("byte_offset", sa.Integer(), nullable=False),
        sa.Column("byte_length", sa.Integer(), nullable=False),
        sa.Column("has_images", sa.Integer(), server_default="0", nullable=False),
        sa.Column("token_estimate", sa.Integer(), server_default="0", nullable=False),
        sa.Column("is_on_active_branch", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("node_id"),
        sa.UniqueConstraint("session_id", "seq", name="uq_session_nodes_session_seq"),
    )
    op.create_index("idx_nodes_session_active_seq", "session_nodes", ["session_id", "is_on_active_branch", "seq"])
    op.create_index("idx_nodes_session_parent", "session_nodes", ["session_id", "parent_node_id"])

    op.create_table(
        "session_rewinds",
        sa.Column("rewind_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("prev_head_node_id", sa.Text(), nullable=False),
        sa.Column("new_head_node_id", sa.Text(), nullable=True),
        sa.Column("prev_harness_ref", sa.Text(), nullable=True),
        sa.Column("discarded_count", sa.Integer(), nullable=False),
        sa.Column("prefill_text", sa.Text(), server_default="", nullable=False),
        sa.Column("git_checkpoint_ref", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("restored_at", sa.Text(), nullable=True),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("rewind_id"),
    )
    op.create_index("idx_rewinds_session", "session_rewinds", ["session_id", sa.text("created_at DESC")])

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

    op.create_table(
        "runs",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("harness_id", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), nullable=False),
        sa.Column("trigger_kind", sa.Text(), nullable=False),
        sa.Column("priority", sa.Integer(), server_default="100", nullable=False),
        sa.Column("harness_pid", sa.Integer(), nullable=True),
        sa.Column("trace_id", sa.Text(), nullable=True),
        sa.Column("parent_span_id", sa.Text(), nullable=True),
        sa.Column("usage_json", sa.Text(), nullable=True),
        sa.Column("cost_usd_est", sa.Float(), server_default="0.0", nullable=False),
        sa.Column("cache_savings_usd_est", sa.Float(), server_default="0.0", nullable=False),
        sa.Column("error_code", sa.Text(), nullable=True),
        sa.Column("error_message", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("started_at", sa.Text(), nullable=True),
        sa.Column("ended_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "status IN ('queued', 'running', 'waiting_for_user', 'waiting_for_peer', "
            "'completed', 'failed', 'cancelled', 'interrupted')",
            name="ck_runs_status",
        ),
        sa.CheckConstraint(
            "trigger_kind IN ('user', 'workflow', 'delegation', 'connector', "
            "'approval_resume', 'mailbox_wake', 'memory_tidy')",
            name="ck_runs_trigger_kind",
        ),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "uq_runs_one_active_per_session",
        "runs",
        ["session_id"],
        unique=True,
        sqlite_where=sa.text("status IN ('running', 'waiting_for_user', 'waiting_for_peer')"),
    )
    op.create_index("idx_runs_scheduler", "runs", ["status", sa.text("priority DESC"), sa.text("created_at ASC")])
    op.create_index("idx_runs_session_created", "runs", ["session_id", sa.text("created_at DESC")])
    op.create_index("idx_runs_usage_agg", "runs", [sa.text("created_at DESC"), "harness_id", "bot_id"])

    op.create_table(
        "run_queue_items",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("delivery_mode", sa.Text(), server_default="auto", nullable=False),
        sa.Column("status", sa.Text(), server_default="queued", nullable=False),
        sa.Column("input_id", sa.Text(), nullable=False),
        sa.Column("payload_json", sa.Text(), nullable=False),
        sa.Column("position", sa.Integer(), nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("delivery_mode IN ('auto', 'steer', 'queue')", name="ck_run_queue_delivery_mode"),
        sa.CheckConstraint(
            "status IN ('queued', 'steering', 'injected', 'consumed', 'cancelled')",
            name="ck_run_queue_status",
        ),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("input_id"),
    )
    op.create_index("idx_run_queue_session", "run_queue_items", ["session_id", "status", sa.text("position ASC")])


def _create_inbox_connector_workflow_tables() -> None:
    op.create_table(
        "inbox_items",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("state", sa.Text(), server_default="pending", nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("call_id", sa.Text(), nullable=True),
        sa.Column("title", sa.Text(), nullable=False),
        sa.Column("summary", sa.Text(), server_default="", nullable=False),
        sa.Column("payload_json", sa.Text(), nullable=False),
        sa.Column("args_hash", sa.Text(), nullable=True),
        sa.Column("resolution_json", sa.Text(), nullable=True),
        sa.Column("decided_via", sa.Text(), nullable=True),
        sa.Column("expires_at", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("resolved_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "kind IN ('cmd', 'choice', 'fail', 'memory_candidate', "
            "'browser_handoff', 'browser_write', 'computer_foreground')",
            name="ck_inbox_items_kind",
        ),
        sa.CheckConstraint(
            "state IN ('pending', 'resolved', 'rejected', 'ignored', 'expired')",
            name="ck_inbox_items_state",
        ),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_inbox_state_created", "inbox_items", ["state", sa.text("created_at DESC")])
    op.create_index(
        "idx_inbox_session_call",
        "inbox_items",
        ["session_id", "call_id"],
        sqlite_where=sa.text("call_id IS NOT NULL"),
    )

    op.create_table(
        "connectors",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("mark", sa.Text(), server_default="", nullable=False),
        sa.Column("enabled", sa.Integer(), server_default="1", nullable=False),
        sa.Column("transport_mode", sa.Text(), nullable=True),
        sa.Column("endpoint", sa.Text(), nullable=True),
        sa.Column("app_id", sa.Text(), nullable=True),
        sa.Column("secret_ref", sa.Text(), nullable=True),
        sa.Column("config_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("default_bot_id", sa.Text(), nullable=True),
        sa.Column("connection_state", sa.Text(), server_default="disconnected", nullable=False),
        sa.Column("last_error", sa.Text(), nullable=True),
        sa.Column("last_connected_at", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "transport_mode IS NULL OR transport_mode IN ('forward', 'reverse', 'websocket', 'polling')",
            name="ck_connectors_transport_mode",
        ),
        sa.CheckConstraint(
            "connection_state IN ('connected', 'connecting', 'disconnected', 'error')",
            name="ck_connectors_connection_state",
        ),
        sa.ForeignKeyConstraint(["default_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )

    op.create_table(
        "workflows",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("project_id", sa.Text(), nullable=True),
        sa.Column("worktree_id", sa.Text(), nullable=True),
        sa.Column("trigger_kind", sa.Text(), nullable=False),
        sa.Column("schedule_expr", sa.Text(), nullable=True),
        sa.Column("timezone", sa.Text(), server_default="UTC", nullable=False),
        sa.Column("overlap_policy", sa.Text(), server_default="skip", nullable=False),
        sa.Column("precheck_cmd", sa.Text(), nullable=True),
        sa.Column("precheck_timeout_s", sa.Integer(), server_default="15", nullable=False),
        sa.Column("prompt", sa.Text(), nullable=False),
        sa.Column("delivery_policy", sa.Text(), server_default="on_non_empty", nullable=False),
        sa.Column("target_connector_id", sa.Text(), nullable=True),
        sa.Column("target_peer_id", sa.Text(), nullable=True),
        sa.Column("enabled", sa.Integer(), server_default="1", nullable=False),
        sa.Column("next_fire_at", sa.Text(), nullable=True),
        sa.Column("last_run_id", sa.Text(), nullable=True),
        sa.Column("last_status", sa.Text(), server_default="idle", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("trigger_kind IN ('cron', 'interval', 'event', 'manual')", name="ck_workflows_trigger_kind"),
        sa.CheckConstraint("overlap_policy IN ('skip', 'queue', 'parallel')", name="ck_workflows_overlap_policy"),
        sa.CheckConstraint(
            "delivery_policy IN ('always', 'on_non_empty', 'on_alert', 'never')",
            name="ck_workflows_delivery_policy",
        ),
        sa.CheckConstraint(
            "last_status IN ('idle', 'running', 'completed', 'failed', 'skipped_precheck')",
            name="ck_workflows_last_status",
        ),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["target_connector_id"], ["connectors.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_workflows_next_fire",
        "workflows",
        ["enabled", "next_fire_at"],
        sqlite_where=sa.text("enabled = 1"),
    )

    op.create_table(
        "workflow_runs",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("workflow_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("trigger_source", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), nullable=False),
        sa.Column("precheck_exit", sa.Integer(), nullable=True),
        sa.Column("precheck_output", sa.Text(), nullable=True),
        sa.Column("delivery_status", sa.Text(), nullable=True),
        sa.Column("duration_ms", sa.Integer(), nullable=True),
        sa.Column("error_message", sa.Text(), nullable=True),
        sa.Column("started_at", sa.Text(), nullable=False),
        sa.Column("ended_at", sa.Text(), nullable=True),
        sa.CheckConstraint("trigger_source IN ('schedule', 'manual', 'event')", name="ck_workflow_runs_trigger_source"),
        sa.CheckConstraint(
            "status IN ('queued', 'prechecking', 'skipped_precheck', 'running', 'completed', 'failed')",
            name="ck_workflow_runs_status",
        ),
        sa.CheckConstraint(
            "delivery_status IS NULL OR delivery_status IN ('pending', 'sent', 'failed', 'skipped')",
            name="ck_workflow_runs_delivery_status",
        ),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["workflow_id"], ["workflows.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_wf_runs_wf_started", "workflow_runs", ["workflow_id", sa.text("started_at DESC")])

    op.create_table(
        "connector_whitelist",
        sa.Column("connector_id", sa.Text(), nullable=False),
        sa.Column("peer_id", sa.Text(), nullable=False),
        sa.Column("peer_kind", sa.Text(), server_default="dm", nullable=False),
        sa.Column("display_name", sa.Text(), server_default="", nullable=False),
        sa.Column("note", sa.Text(), server_default="", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["connector_id"], ["connectors.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("connector_id", "peer_id"),
    )

    op.create_table(
        "connector_bot_acl",
        sa.Column("connector_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["connector_id"], ["connectors.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("connector_id", "bot_id"),
    )

    op.create_table(
        "connector_routes",
        sa.Column("connector_id", sa.Text(), nullable=False),
        sa.Column("peer_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("active_session_id", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["active_session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["connector_id"], ["connectors.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("connector_id", "peer_id", "bot_id"),
    )

    op.create_table(
        "outbox_items",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("connector_id", sa.Text(), nullable=False),
        sa.Column("peer_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("run_id", sa.Text(), nullable=True),
        sa.Column("kind", sa.Text(), nullable=False),
        sa.Column("idem_key", sa.Text(), nullable=False),
        sa.Column("payload_json", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("attempts", sa.Integer(), server_default="0", nullable=False),
        sa.Column("last_error", sa.Text(), nullable=True),
        sa.Column("next_retry_at", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "kind IN ('reply', 'proactive', 'inbox_prompt', 'workflow')",
            name="ck_outbox_items_kind",
        ),
        sa.CheckConstraint(
            "status IN ('pending', 'sending', 'sent', 'uncertain', 'dead', 'cancelled')",
            name="ck_outbox_items_status",
        ),
        sa.ForeignKeyConstraint(["connector_id"], ["connectors.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["run_id"], ["runs.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("idem_key"),
    )
    op.create_index("idx_outbox_status_retry", "outbox_items", ["status", "next_retry_at"])


def _create_swarm_tables() -> None:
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


def _create_browser_memory_system_tables() -> None:
    op.create_table(
        "code_comments",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("project_id", sa.Text(), nullable=False),
        sa.Column("worktree_id", sa.Text(), nullable=False),
        sa.Column("file_path", sa.Text(), nullable=False),
        sa.Column("commit_sha", sa.Text(), nullable=True),
        sa.Column("start_line", sa.Integer(), nullable=False),
        sa.Column("end_line", sa.Integer(), nullable=False),
        sa.Column("side", sa.Text(), server_default="file", nullable=False),
        sa.Column("body", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="open", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("side IN ('file', 'new', 'old')", name="ck_code_comments_side"),
        sa.CheckConstraint("status IN ('open', 'sent', 'resolved')", name="ck_code_comments_status"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["worktree_id"], ["worktrees.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_code_comments_session", "code_comments", ["session_id", "status"])

    op.create_table(
        "memory_tidy_runs",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("status", sa.Text(), nullable=False),
        sa.Column("snapshot_dir", sa.Text(), nullable=False),
        sa.Column("sessions_scanned", sa.Integer(), server_default="0", nullable=False),
        sa.Column("changes_count", sa.Integer(), server_default="0", nullable=False),
        sa.Column("diff_summary_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("duration_ms", sa.Integer(), server_default="0", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("undone_at", sa.Text(), nullable=True),
        sa.CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'undone')",
            name="ck_memory_tidy_runs_status",
        ),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_memory_tidy_bot", "memory_tidy_runs", ["bot_id", sa.text("created_at DESC")])

    op.create_table(
        "browser_profiles",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("scope_kind", sa.Text(), nullable=False),
        sa.Column("owner_id", sa.Text(), nullable=True),
        sa.Column("partition_key", sa.Text(), nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("scope_kind IN ('global', 'project', 'bot')", name="ck_browser_profiles_scope_kind"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("partition_key"),
    )

    op.create_table(
        "browser_tabs",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=True),
        sa.Column("project_id", sa.Text(), nullable=True),
        sa.Column("profile_id", sa.Text(), nullable=False),
        sa.Column("url", sa.Text(), server_default="about:blank", nullable=False),
        sa.Column("title", sa.Text(), server_default="", nullable=False),
        sa.Column("host_kind", sa.Text(), server_default="desktop", nullable=False),
        sa.Column("is_pinned", sa.Integer(), server_default="0", nullable=False),
        sa.Column("last_active_at", sa.Text(), nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("host_kind IN ('desktop', 'headless')", name="ck_browser_tabs_host_kind"),
        sa.ForeignKeyConstraint(["profile_id"], ["browser_profiles.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["project_id"], ["projects.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_browser_tabs_session", "browser_tabs", ["session_id", sa.text("last_active_at DESC")])

    op.create_table(
        "page_annotations",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("session_id", sa.Text(), nullable=False),
        sa.Column("browser_tab_id", sa.Text(), nullable=True),
        sa.Column("intent", sa.Text(), server_default="change", nullable=False),
        sa.Column("priority", sa.Text(), server_default="normal", nullable=False),
        sa.Column("payload_json", sa.Text(), nullable=False),
        sa.Column("status", sa.Text(), server_default="draft", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("intent IN ('change', 'question')", name="ck_page_annotations_intent"),
        sa.CheckConstraint("priority IN ('low', 'normal', 'high')", name="ck_page_annotations_priority"),
        sa.CheckConstraint("status IN ('draft', 'sent', 'resolved')", name="ck_page_annotations_status"),
        sa.ForeignKeyConstraint(["browser_tab_id"], ["browser_tabs.id"], ondelete="SET NULL"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_page_annotations_session", "page_annotations", ["session_id", "status"])

    op.create_table(
        "change_events",
        sa.Column("seq", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("entity", sa.Text(), nullable=False),
        sa.Column("action", sa.Text(), nullable=False),
        sa.Column("entity_id", sa.Text(), nullable=False),
        sa.Column("scope_json", sa.Text(), server_default="{}", nullable=False),
        sa.Column("revision", sa.Integer(), nullable=True),
        sa.Column("patch_json", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "action IN ('created', 'updated', 'deleted', 'state_changed')",
            name="ck_change_events_action",
        ),
        sa.PrimaryKeyConstraint("seq"),
        sqlite_autoincrement=True,
    )

    op.create_table(
        "idempotency_keys",
        sa.Column("idem_key", sa.Text(), nullable=False),
        sa.Column("method", sa.Text(), nullable=False),
        sa.Column("route", sa.Text(), nullable=False),
        sa.Column("request_hash", sa.Text(), nullable=False),
        sa.Column("status_code", sa.Integer(), nullable=False),
        sa.Column("response_json", sa.Text(), nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("expires_at", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("idem_key"),
    )
    op.create_index("idx_idempotency_keys_expires", "idempotency_keys", ["expires_at"])

    op.create_table(
        "app_settings",
        sa.Column("key", sa.Text(), nullable=False),
        sa.Column("value_json", sa.Text(), nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("key"),
    )


def _drop_browser_memory_system_tables() -> None:
    op.drop_table("app_settings")
    op.drop_index("idx_idempotency_keys_expires", table_name="idempotency_keys")
    op.drop_table("idempotency_keys")
    op.drop_table("change_events")

    op.drop_index("idx_page_annotations_session", table_name="page_annotations")
    op.drop_table("page_annotations")
    op.drop_index("idx_browser_tabs_session", table_name="browser_tabs")
    op.drop_table("browser_tabs")
    op.drop_table("browser_profiles")

    op.drop_index("idx_memory_tidy_bot", table_name="memory_tidy_runs")
    op.drop_table("memory_tidy_runs")
    op.drop_index("idx_code_comments_session", table_name="code_comments")
    op.drop_table("code_comments")


def _drop_swarm_tables() -> None:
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


def _drop_inbox_connector_workflow_tables() -> None:
    op.drop_index("idx_outbox_status_retry", table_name="outbox_items")
    op.drop_table("outbox_items")
    op.drop_table("connector_routes")
    op.drop_table("connector_bot_acl")
    op.drop_table("connector_whitelist")

    op.drop_index("idx_wf_runs_wf_started", table_name="workflow_runs")
    op.drop_table("workflow_runs")
    op.drop_index("idx_workflows_next_fire", table_name="workflows", sqlite_where=sa.text("enabled = 1"))
    op.drop_table("workflows")
    op.drop_table("connectors")

    op.drop_index("idx_inbox_session_call", table_name="inbox_items", sqlite_where=sa.text("call_id IS NOT NULL"))
    op.drop_index("idx_inbox_state_created", table_name="inbox_items")
    op.drop_table("inbox_items")


def _drop_session_run_and_bot_workspace_tables() -> None:
    op.drop_index("idx_run_queue_session", table_name="run_queue_items")
    op.drop_table("run_queue_items")
    op.drop_index("idx_runs_usage_agg", table_name="runs")
    op.drop_index("idx_runs_session_created", table_name="runs")
    op.drop_index("idx_runs_scheduler", table_name="runs")
    op.drop_index(
        "uq_runs_one_active_per_session",
        table_name="runs",
        sqlite_where=sa.text("status IN ('running', 'waiting_for_user', 'waiting_for_peer')"),
    )
    op.drop_table("runs")

    op.drop_index("idx_session_harness_threads_updated", table_name="session_harness_threads")
    op.drop_table("session_harness_threads")
    op.drop_index("idx_rewinds_session", table_name="session_rewinds")
    op.drop_table("session_rewinds")
    op.drop_index("idx_nodes_session_parent", table_name="session_nodes")
    op.drop_index("idx_nodes_session_active_seq", table_name="session_nodes")
    op.drop_table("session_nodes")

    op.drop_index("idx_sessions_project_wt", table_name="sessions")
    op.drop_index("idx_sessions_bot_updated", table_name="sessions")
    op.drop_index(
        "uq_sessions_bot_home",
        table_name="sessions",
        sqlite_where=sa.text("session_kind = 'home' AND archived_at IS NULL"),
    )
    op.drop_table("sessions")

    op.drop_index("idx_worktrees_owner_bot", table_name="worktrees", sqlite_where=sa.text("owner_bot_id IS NOT NULL"))
    op.drop_index("idx_worktrees_project", table_name="worktrees")
    op.drop_table("worktrees")
    op.drop_table("bot_projects")
    op.drop_table("projects")
    op.drop_table("bots")


def upgrade() -> None:
    """创建 Ello 控制面全部 29 张表与索引。"""
    _create_bot_workspace_tables()
    _create_session_run_tables()
    _create_inbox_connector_workflow_tables()
    _create_swarm_tables()
    _create_browser_memory_system_tables()


def downgrade() -> None:
    """按外键逆序删除 Ello 控制面全部 29 张表与索引。"""
    _drop_browser_memory_system_tables()
    _drop_swarm_tables()
    _drop_inbox_connector_workflow_tables()
    _drop_session_run_and_bot_workspace_tables()
