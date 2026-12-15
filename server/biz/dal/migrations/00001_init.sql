-- +goose Up
-- Clean-slate Ello control-plane SQLite schema (43 tables, DB-001..DB-043).
-- Replaces legacy Alembic migrations 0001..0010 without removed bot_groups* tables.

-- ============================================================================
-- 1. Bot & Bot Folder Domain (bot_folders, bots)
-- ============================================================================

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS bot_folders (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL CONSTRAINT ck_bot_folders_name_length CHECK (length(trim(name)) BETWEEN 1 AND 64),
    position INTEGER NOT NULL DEFAULT 0 CONSTRAINT ck_bot_folders_position CHECK (position >= 0),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bot_folders_position
    ON bot_folders (position ASC, created_at ASC, id ASC);

CREATE TABLE IF NOT EXISTS bots (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    name_key TEXT NOT NULL CONSTRAINT uq_bots_name_key UNIQUE,
    role TEXT NOT NULL DEFAULT '',
    icon TEXT NOT NULL DEFAULT 'code',
    color TEXT NOT NULL DEFAULT 'indigo',
    avatar_ref TEXT,
    enabled INTEGER NOT NULL DEFAULT 1,
    paused INTEGER NOT NULL DEFAULT 0,
    muted INTEGER NOT NULL DEFAULT 0,
    archived_at TEXT,
    default_harness_id TEXT NOT NULL DEFAULT 'native',
    default_model TEXT,
    fallback_model TEXT,
    default_effort TEXT NOT NULL DEFAULT 'medium',
    default_fast INTEGER NOT NULL DEFAULT 0,
    default_permission_mode TEXT NOT NULL DEFAULT 'inherit'
        CONSTRAINT ck_bots_default_permission_mode CHECK (
            default_permission_mode IN ('inherit', 'ask', 'accept_edits', 'smart_auto', 'full_access')
        ),
    computer_target TEXT NOT NULL DEFAULT 'local'
        CONSTRAINT ck_bots_computer_target CHECK (computer_target IN ('local', 'cloud')),
    who_can_ask TEXT NOT NULL DEFAULT 'owner_only'
        CONSTRAINT ck_bots_who_can_ask CHECK (
            who_can_ask IN ('owner_only', 'whitelist', 'any_connector_peer')
        ),
    tools_config_json TEXT NOT NULL DEFAULT '{}',
    allowed_skills_json TEXT NOT NULL DEFAULT '[]',
    patrol_config_json TEXT NOT NULL DEFAULT '{}',
    mem_tidy_config_json TEXT NOT NULL DEFAULT '{}',
    notify_prefs_json TEXT NOT NULL DEFAULT '{}',
    soul_revision TEXT NOT NULL DEFAULT '',
    folder_id TEXT REFERENCES bot_folders (id) ON DELETE SET NULL,
    folder_position INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_bots_folder_position CHECK (folder_position >= 0),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bots_folder
    ON bots (folder_id, folder_position ASC);

-- ============================================================================
-- 2. Workspace Domain (projects, bot_projects, worktrees, retired_worktree_names)
-- ============================================================================

CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    root_path TEXT NOT NULL UNIQUE,
    host_id TEXT NOT NULL DEFAULT 'local',
    is_git_repo INTEGER NOT NULL DEFAULT 0,
    nested_repos_json TEXT NOT NULL DEFAULT '[]',
    default_branch TEXT,
    repo_remote TEXT,
    git_provider TEXT,
    default_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    archived_at TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    gh_account_json TEXT
);

CREATE TABLE IF NOT EXISTS bot_projects (
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    access_role TEXT NOT NULL DEFAULT 'member'
        CONSTRAINT ck_bot_projects_access_role CHECK (access_role IN ('member', 'readonly')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (bot_id, project_id)
);

CREATE TABLE IF NOT EXISTS worktrees (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    repo_rel_path TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL UNIQUE,
    branch TEXT NOT NULL DEFAULT '',
    base_branch TEXT,
    is_primary INTEGER NOT NULL DEFAULT 0,
    owner_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    parent_worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    display_name TEXT,
    emoji TEXT,
    kanban_status TEXT NOT NULL DEFAULT 'in_progress'
        CONSTRAINT ck_worktrees_kanban_status CHECK (
            kanban_status IN ('todo', 'in_progress', 'in_review', 'done')
        ),
    sleep_state TEXT NOT NULL DEFAULT 'active'
        CONSTRAINT ck_worktrees_sleep_state CHECK (sleep_state IN ('active', 'sleeping')),
    notes_md TEXT NOT NULL DEFAULT '',
    linked_refs_json TEXT NOT NULL DEFAULT '[]',
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_worktrees_project
    ON worktrees (project_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_worktrees_owner_bot
    ON worktrees (owner_bot_id)
    WHERE owner_bot_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS retired_worktree_names (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    dir_basename TEXT NOT NULL,
    retired_at TEXT NOT NULL,
    PRIMARY KEY (project_id, dir_basename)
);

-- ============================================================================
-- 3. Session & Execution Domain (sessions, session_nodes, session_rewinds,
--    session_harness_threads, runs, run_queue_items, memory_tidy_runs, code_comments)
-- ============================================================================

CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY NOT NULL,
    session_kind TEXT NOT NULL
        CONSTRAINT ck_sessions_kind CHECK (
            session_kind IN ('home', 'project', 'btw', 'delegation', 'workflow')
        ),
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    harness_id TEXT NOT NULL,
    harness_ref TEXT,
    harness_ref_stale INTEGER NOT NULL DEFAULT 0,
    pending_harness_switch TEXT,
    parent_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    parent_call_id TEXT,
    forked_from_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    forked_at_node_id TEXT,
    fork_anchor_json TEXT,
    ephemeral INTEGER NOT NULL DEFAULT 0,
    active_head_node_id TEXT,
    latest_seq INTEGER NOT NULL DEFAULT 0,
    last_read_seq INTEGER NOT NULL DEFAULT 0,
    title TEXT NOT NULL DEFAULT '',
    pinned INTEGER NOT NULL DEFAULT 0,
    muted INTEGER NOT NULL DEFAULT 0,
    archived_at TEXT,
    model_override TEXT,
    effort_override TEXT,
    fast_override INTEGER,
    permission_mode_override TEXT
        CONSTRAINT ck_sessions_permission_mode_override CHECK (
            permission_mode_override IS NULL
            OR permission_mode_override IN ('ask', 'accept_edits', 'smart_auto', 'full_access')
        ),
    computer_target_override TEXT
        CONSTRAINT ck_sessions_computer_target_override CHECK (
            computer_target_override IS NULL
            OR computer_target_override IN ('local', 'cloud')
        ),
    context_tokens INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_sessions_context_tokens_nonneg CHECK (context_tokens >= 0),
    context_prev_tokens INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_sessions_context_prev_tokens_nonneg CHECK (context_prev_tokens >= 0),
    context_window INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_sessions_context_window_nonneg CHECK (context_window >= 0),
    context_breakdown_json TEXT,
    last_suggestion TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sessions_bot_home
    ON sessions (bot_id)
    WHERE session_kind = 'home' AND archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_updated
    ON sessions (bot_id, ephemeral, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_project_wt
    ON sessions (project_id, worktree_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_fork_origin
    ON sessions (forked_from_session_id, forked_at_node_id);

CREATE TABLE IF NOT EXISTS session_nodes (
    node_id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    parent_node_id TEXT,
    seq INTEGER NOT NULL,
    kind TEXT NOT NULL,
    role TEXT,
    reply_to_node_id TEXT,
    run_id TEXT,
    input_id TEXT,
    source_kind TEXT,
    source_connector_id TEXT,
    git_checkpoint_ref TEXT,
    has_file_changes INTEGER NOT NULL DEFAULT 0,
    byte_offset INTEGER NOT NULL,
    byte_length INTEGER NOT NULL,
    has_images INTEGER NOT NULL DEFAULT 0,
    token_estimate INTEGER NOT NULL DEFAULT 0,
    is_on_active_branch INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    CONSTRAINT uq_session_nodes_session_seq UNIQUE (session_id, seq)
);

CREATE INDEX IF NOT EXISTS idx_nodes_session_active_seq
    ON session_nodes (session_id, is_on_active_branch, seq);

CREATE INDEX IF NOT EXISTS idx_nodes_session_parent
    ON session_nodes (session_id, parent_node_id);

CREATE TABLE IF NOT EXISTS session_rewinds (
    rewind_id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    prev_head_node_id TEXT NOT NULL,
    new_head_node_id TEXT,
    prev_harness_ref TEXT,
    discarded_count INTEGER NOT NULL,
    prefill_text TEXT NOT NULL DEFAULT '',
    git_checkpoint_ref TEXT,
    created_at TEXT NOT NULL,
    restored_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_rewinds_session
    ON session_rewinds (session_id, created_at DESC);

CREATE TABLE IF NOT EXISTS session_harness_threads (
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    harness_id TEXT NOT NULL,
    native_ref TEXT NOT NULL,
    synced_up_to_node_id TEXT,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, harness_id)
);

CREATE INDEX IF NOT EXISTS idx_session_harness_threads_updated
    ON session_harness_threads (session_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS runs (
    id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    harness_id TEXT NOT NULL,
    status TEXT NOT NULL
        CONSTRAINT ck_runs_status CHECK (
            status IN (
                'queued', 'running', 'waiting_for_user', 'waiting_for_peer',
                'completed', 'failed', 'cancelled', 'interrupted'
            )
        ),
    trigger_kind TEXT NOT NULL
        CONSTRAINT ck_runs_trigger_kind CHECK (
            trigger_kind IN (
                'user', 'workflow', 'delegation', 'connector',
                'approval_resume', 'mailbox_wake', 'memory_tidy'
            )
        ),
    priority INTEGER NOT NULL DEFAULT 100,
    harness_pid INTEGER,
    trace_id TEXT,
    parent_span_id TEXT,
    usage_json TEXT,
    cost_usd_est REAL NOT NULL DEFAULT 0.0,
    cache_savings_usd_est REAL NOT NULL DEFAULT 0.0,
    error_code TEXT,
    error_message TEXT,
    created_at TEXT NOT NULL,
    started_at TEXT,
    ended_at TEXT,
    swarm_id TEXT,
    dispatch_id TEXT,
    timeout_seconds REAL,
    infra_retry_count INTEGER NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_runs_one_active_per_session
    ON runs (session_id)
    WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer');

CREATE INDEX IF NOT EXISTS idx_runs_scheduler
    ON runs (status, priority DESC, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_runs_session_created
    ON runs (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runs_usage_agg
    ON runs (created_at DESC, harness_id, bot_id);

CREATE TABLE IF NOT EXISTS run_queue_items (
    id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    delivery_mode TEXT NOT NULL DEFAULT 'auto'
        CONSTRAINT ck_run_queue_delivery_mode CHECK (delivery_mode IN ('auto', 'steer', 'queue')),
    status TEXT NOT NULL DEFAULT 'queued'
        CONSTRAINT ck_run_queue_status CHECK (
            status IN ('queued', 'steering', 'injected', 'consumed', 'cancelled')
        ),
    input_id TEXT NOT NULL UNIQUE,
    payload_json TEXT NOT NULL,
    position INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    trigger_kind TEXT NOT NULL DEFAULT 'user',
    priority INTEGER NOT NULL DEFAULT 100,
    swarm_id TEXT,
    dispatch_id TEXT,
    traceparent TEXT,
    tracestate TEXT,
    not_before_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_run_queue_session
    ON run_queue_items (session_id, status, position ASC);

CREATE TABLE IF NOT EXISTS memory_tidy_runs (
    id TEXT PRIMARY KEY NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    status TEXT NOT NULL
        CONSTRAINT ck_memory_tidy_runs_status CHECK (
            status IN ('running', 'completed', 'failed', 'undone')
        ),
    snapshot_dir TEXT NOT NULL,
    sessions_scanned INTEGER NOT NULL DEFAULT 0,
    changes_count INTEGER NOT NULL DEFAULT 0,
    diff_summary_json TEXT NOT NULL DEFAULT '{}',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    undone_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_memory_tidy_bot
    ON memory_tidy_runs (bot_id, created_at DESC);

CREATE TABLE IF NOT EXISTS code_comments (
    id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    worktree_id TEXT NOT NULL REFERENCES worktrees (id) ON DELETE CASCADE,
    file_path TEXT NOT NULL,
    commit_sha TEXT,
    start_line INTEGER NOT NULL,
    end_line INTEGER NOT NULL,
    side TEXT NOT NULL DEFAULT 'file'
        CONSTRAINT ck_code_comments_side CHECK (side IN ('file', 'new', 'old')),
    body TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open'
        CONSTRAINT ck_code_comments_status CHECK (status IN ('open', 'sent', 'resolved')),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_code_comments_session
    ON code_comments (session_id, status);

-- ============================================================================
-- 4. Inbox Domain (inbox_items)
-- ============================================================================

CREATE TABLE IF NOT EXISTS inbox_items (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_inbox_items_kind CHECK (
            kind IN (
                'cmd', 'choice', 'fail', 'memory_candidate',
                'browser_handoff', 'browser_write', 'computer_foreground'
            )
        ),
    state TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_inbox_items_state CHECK (
            state IN ('pending', 'resolved', 'rejected', 'ignored', 'expired')
        ),
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    session_id TEXT REFERENCES sessions (id) ON DELETE CASCADE,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    call_id TEXT,
    title TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL,
    args_hash TEXT,
    resolution_json TEXT,
    decided_via TEXT,
    expires_at TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    resolved_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_inbox_state_created
    ON inbox_items (state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_session_call
    ON inbox_items (session_id, call_id)
    WHERE call_id IS NOT NULL;

-- ============================================================================
-- 5. Swarm & Work Item Domains (swarm_tasks, work_items, work_item_comments,
--    work_item_links, item_dependencies, swarm_dispatches, worktree_leases,
--    verification_receipts, swarm_telemetry_summaries, bot_messages, mailbox_deliveries)
-- ============================================================================

CREATE TABLE IF NOT EXISTS swarm_tasks (
    id TEXT PRIMARY KEY NOT NULL,
    swarm_id TEXT NOT NULL,
    coordinator_session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    spec_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_swarm_tasks_status CHECK (
            status IN (
                'pending', 'ready', 'running', 'awaiting_verification',
                'blocked', 'completed', 'failed', 'cancelled'
            )
        ),
    active_dispatch_id TEXT,
    assigned_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    assigned_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    result_json TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    depends_on_task_ids_json TEXT NOT NULL DEFAULT '[]',
    verification_policy_json TEXT,
    handoff_payload_json TEXT,
    failure_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    depth INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_swarm_tasks_swarm_status
    ON swarm_tasks (swarm_id, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_swarm_tasks_coordinator
    ON swarm_tasks (coordinator_session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_swarm_tasks_assigned_session
    ON swarm_tasks (assigned_session_id)
    WHERE assigned_session_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS work_items (
    id TEXT PRIMARY KEY NOT NULL,
    parent_item_id TEXT REFERENCES work_items (id) ON DELETE RESTRICT,
    depth INTEGER NOT NULL DEFAULT 1
        CONSTRAINT ck_work_items_depth CHECK (depth >= 1 AND depth <= 3),
    owner_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    swarm_task_id TEXT REFERENCES swarm_tasks (id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    done_means TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'planned'
        CONSTRAINT ck_work_items_status CHECK (
            status IN ('planned', 'in_progress', 'needs_you', 'waiting', 'done', 'cancelled')
        ),
    waiting_note TEXT,
    priority TEXT NOT NULL DEFAULT 'p2'
        CONSTRAINT ck_work_items_priority CHECK (priority IN ('p0', 'p1', 'p2', 'p3')),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    closed_at TEXT,
    verification_policy_json TEXT,
    latest_receipt_id TEXT
);

CREATE INDEX IF NOT EXISTS idx_work_items_keyset
    ON work_items (updated_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_work_items_owner_status
    ON work_items (owner_bot_id, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_work_items_parent
    ON work_items (parent_item_id, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_work_items_swarm_task
    ON work_items (swarm_task_id)
    WHERE swarm_task_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS work_item_comments (
    id TEXT PRIMARY KEY NOT NULL,
    item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    author_kind TEXT NOT NULL
        CONSTRAINT ck_work_item_comments_author_kind CHECK (author_kind IN ('user', 'bot', 'system')),
    author_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    body TEXT NOT NULL,
    attachments_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_created
    ON work_item_comments (item_id, created_at ASC, id ASC);

CREATE TABLE IF NOT EXISTS work_item_links (
    id TEXT PRIMARY KEY NOT NULL,
    item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    link_kind TEXT NOT NULL
        CONSTRAINT ck_work_item_links_kind CHECK (
            link_kind IN (
                'session', 'inbox_item', 'swarm_task', 'swarm_dispatch',
                'github_pr', 'github_issue', 'browser_tab', 'url'
            )
        ),
    target_ref TEXT NOT NULL,
    inbox_item_id TEXT REFERENCES inbox_items (id) ON DELETE SET NULL,
    label TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_work_item_links_item_created
    ON work_item_links (item_id, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_work_item_links_inbox_item
    ON work_item_links (inbox_item_id)
    WHERE inbox_item_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS item_dependencies (
    item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    depends_on_item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    CONSTRAINT ck_item_dependencies_no_self CHECK (item_id <> depends_on_item_id),
    PRIMARY KEY (item_id, depends_on_item_id)
);

CREATE INDEX IF NOT EXISTS idx_item_dependencies_depends_on
    ON item_dependencies (depends_on_item_id);

CREATE TABLE IF NOT EXISTS swarm_dispatches (
    id TEXT PRIMARY KEY NOT NULL,
    task_id TEXT NOT NULL REFERENCES swarm_tasks (id) ON DELETE CASCADE,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    attempt INTEGER NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'running'
        CONSTRAINT ck_swarm_dispatches_status CHECK (
            status IN ('running', 'completed', 'failed', 'stale', 'cancelled', 'circuit_broken')
        ),
    traceparent TEXT,
    tracestate TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT,
    progress_note TEXT,
    infra_retry_count INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT uq_swarm_dispatches_task_attempt UNIQUE (task_id, attempt)
);

CREATE INDEX IF NOT EXISTS idx_swarm_dispatches_task_status
    ON swarm_dispatches (task_id, status, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_swarm_dispatches_session
    ON swarm_dispatches (session_id, started_at DESC);

CREATE TABLE IF NOT EXISTS worktree_leases (
    worktree_id TEXT NOT NULL REFERENCES worktrees (id) ON DELETE CASCADE,
    holder_key TEXT NOT NULL,
    holder_dispatch_id TEXT REFERENCES swarm_dispatches (id) ON DELETE SET NULL,
    holder_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    mode TEXT NOT NULL DEFAULT 'exclusive'
        CONSTRAINT ck_worktree_leases_mode CHECK (mode IN ('exclusive', 'shared_readonly')),
    acquired_at TEXT NOT NULL,
    expires_at TEXT,
    PRIMARY KEY (worktree_id, holder_key)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_worktree_leases_exclusive
    ON worktree_leases (worktree_id)
    WHERE mode = 'exclusive';

CREATE INDEX IF NOT EXISTS idx_worktree_leases_dispatch
    ON worktree_leases (holder_dispatch_id)
    WHERE holder_dispatch_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_worktree_leases_session
    ON worktree_leases (holder_session_id)
    WHERE holder_session_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS verification_receipts (
    id TEXT PRIMARY KEY NOT NULL,
    task_id TEXT NOT NULL REFERENCES swarm_tasks (id) ON DELETE CASCADE,
    dispatch_id TEXT NOT NULL REFERENCES swarm_dispatches (id) ON DELETE CASCADE,
    head_sha TEXT NOT NULL,
    command TEXT NOT NULL,
    exit_code INTEGER NOT NULL,
    stdout_tail TEXT NOT NULL DEFAULT '',
    reviewer_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    review_verdict TEXT
        CONSTRAINT ck_verification_receipts_verdict CHECK (
            review_verdict IS NULL OR review_verdict IN ('approved', 'changes_requested')
        ),
    review_notes TEXT,
    verified_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_verification_receipts_task
    ON verification_receipts (task_id, verified_at DESC);

CREATE INDEX IF NOT EXISTS idx_verification_receipts_dispatch
    ON verification_receipts (dispatch_id);

CREATE TABLE IF NOT EXISTS swarm_telemetry_summaries (
    swarm_id TEXT PRIMARY KEY NOT NULL,
    schema_version TEXT NOT NULL DEFAULT 'telemetry.v1',
    server_version TEXT NOT NULL,
    server_git_sha TEXT NOT NULL,
    config_hash TEXT NOT NULL,
    plan_hash TEXT NOT NULL,
    summary_json TEXT NOT NULL DEFAULT '{}',
    wall_clock_ms INTEGER NOT NULL DEFAULT 0,
    sum_worker_active_ms INTEGER NOT NULL DEFAULT 0,
    critical_path_ms INTEGER NOT NULL DEFAULT 0,
    parallel_speedup REAL NOT NULL DEFAULT 0.0,
    total_tokens INTEGER NOT NULL DEFAULT 0,
    coordination_overhead_ratio REAL NOT NULL DEFAULT 0.0,
    coordinator_peak_context_tokens INTEGER NOT NULL DEFAULT 0,
    submit_count INTEGER NOT NULL DEFAULT 0,
    verifier_reject_count INTEGER NOT NULL DEFAULT 0,
    false_completion_rate REAL NOT NULL DEFAULT 0.0,
    ping_pong_blocked_count INTEGER NOT NULL DEFAULT 0,
    final_pass INTEGER,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bot_messages (
    id TEXT PRIMARY KEY NOT NULL,
    swarm_id TEXT NOT NULL,
    from_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    from_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    to_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    to_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    thread_id TEXT,
    reply_to_msg_id TEXT REFERENCES bot_messages (id) ON DELETE SET NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_bot_messages_kind CHECK (
            kind IN ('task', 'question', 'reply', 'broadcast', 'handoff', 'status')
        ),
    payload_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_bot_messages_status CHECK (
            status IN ('pending', 'delivered', 'consumed', 'expired')
        ),
    dispatch_id TEXT REFERENCES swarm_dispatches (id) ON DELETE SET NULL,
    traceparent TEXT,
    tracestate TEXT,
    created_at TEXT NOT NULL,
    delivered_at TEXT,
    consumed_at TEXT,
    hop_count INTEGER NOT NULL DEFAULT 0,
    dedupe_key TEXT,
    awaits_answer INTEGER NOT NULL DEFAULT 0,
    expires_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_session_status
    ON bot_messages (to_session_id, status, created_at ASC)
    WHERE to_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_bot_status
    ON bot_messages (to_bot_id, status, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_bot_messages_swarm_created
    ON bot_messages (swarm_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_bot_messages_thread
    ON bot_messages (thread_id, created_at ASC)
    WHERE thread_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_reply_to
    ON bot_messages (reply_to_msg_id)
    WHERE reply_to_msg_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS mailbox_deliveries (
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    message_id TEXT NOT NULL REFERENCES bot_messages (id) ON DELETE CASCADE,
    operation_id TEXT NOT NULL,
    delivered_at TEXT NOT NULL,
    PRIMARY KEY (session_id, message_id)
);

CREATE INDEX IF NOT EXISTS idx_mailbox_deliveries_message
    ON mailbox_deliveries (message_id);

-- ============================================================================
-- 6. Connector & Outbound Delivery Domain (connectors, connector_whitelist,
--    connector_bot_acl, connector_routes, outbox_items)
-- ============================================================================

CREATE TABLE IF NOT EXISTS connectors (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    mark TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    transport_mode TEXT
        CONSTRAINT ck_connectors_transport_mode CHECK (
            transport_mode IS NULL
            OR transport_mode IN ('forward', 'reverse', 'websocket', 'polling')
        ),
    endpoint TEXT,
    app_id TEXT,
    secret_ref TEXT,
    config_json TEXT NOT NULL DEFAULT '{}',
    default_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    connection_state TEXT NOT NULL DEFAULT 'disconnected'
        CONSTRAINT ck_connectors_connection_state CHECK (
            connection_state IN ('connected', 'connecting', 'disconnected', 'error')
        ),
    last_error TEXT,
    last_connected_at TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS connector_whitelist (
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    peer_id TEXT NOT NULL,
    peer_kind TEXT NOT NULL DEFAULT 'dm',
    display_name TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (connector_id, peer_id)
);

CREATE TABLE IF NOT EXISTS connector_bot_acl (
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    PRIMARY KEY (connector_id, bot_id)
);

CREATE TABLE IF NOT EXISTS connector_routes (
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    peer_id TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    active_session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (connector_id, peer_id, bot_id)
);

CREATE TABLE IF NOT EXISTS outbox_items (
    id TEXT PRIMARY KEY NOT NULL,
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    peer_id TEXT NOT NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_outbox_items_kind CHECK (
            kind IN ('reply', 'proactive', 'inbox_prompt', 'workflow')
        ),
    idem_key TEXT NOT NULL UNIQUE,
    payload_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_outbox_items_status CHECK (
            status IN ('pending', 'sending', 'sent', 'uncertain', 'dead', 'cancelled')
        ),
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    next_retry_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_outbox_status_retry
    ON outbox_items (status, next_retry_at);

-- ============================================================================
-- 7. Workflow & OnceWait Domain (workflows, workflow_runs, once_waits)
-- ============================================================================

CREATE TABLE IF NOT EXISTS workflows (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    trigger_kind TEXT NOT NULL
        CONSTRAINT ck_workflows_trigger_kind CHECK (
            trigger_kind IN ('cron', 'interval', 'event', 'manual')
        ),
    schedule_expr TEXT,
    timezone TEXT NOT NULL DEFAULT 'UTC',
    overlap_policy TEXT NOT NULL DEFAULT 'skip'
        CONSTRAINT ck_workflows_overlap_policy CHECK (
            overlap_policy IN ('skip', 'queue', 'parallel')
        ),
    precheck_cmd TEXT,
    precheck_timeout_s INTEGER NOT NULL DEFAULT 15,
    prompt TEXT NOT NULL,
    delivery_policy TEXT NOT NULL DEFAULT 'on_non_empty'
        CONSTRAINT ck_workflows_delivery_policy CHECK (
            delivery_policy IN ('always', 'on_non_empty', 'on_alert', 'never')
        ),
    target_connector_id TEXT REFERENCES connectors (id) ON DELETE SET NULL,
    target_peer_id TEXT,
    enabled INTEGER NOT NULL DEFAULT 1,
    next_fire_at TEXT,
    last_run_id TEXT,
    last_status TEXT NOT NULL DEFAULT 'idle'
        CONSTRAINT ck_workflows_last_status CHECK (
            last_status IN ('idle', 'running', 'completed', 'failed', 'skipped_precheck')
        ),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    event_filter_json TEXT,
    once INTEGER NOT NULL DEFAULT 0,
    deadline_at TEXT,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_workflows_next_fire
    ON workflows (enabled, next_fire_at)
    WHERE enabled = 1;

CREATE TABLE IF NOT EXISTS workflow_runs (
    id TEXT PRIMARY KEY NOT NULL,
    workflow_id TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    trigger_source TEXT NOT NULL
        CONSTRAINT ck_workflow_runs_trigger_source CHECK (
            trigger_source IN ('schedule', 'manual', 'event')
        ),
    status TEXT NOT NULL
        CONSTRAINT ck_workflow_runs_status CHECK (
            status IN ('queued', 'prechecking', 'skipped_precheck', 'running', 'completed', 'failed')
        ),
    precheck_exit INTEGER,
    precheck_output TEXT,
    delivery_status TEXT
        CONSTRAINT ck_workflow_runs_delivery_status CHECK (
            delivery_status IS NULL OR delivery_status IN ('pending', 'sent', 'failed', 'skipped')
        ),
    duration_ms INTEGER,
    error_message TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_wf_runs_wf_started
    ON workflow_runs (workflow_id, started_at DESC);

CREATE TABLE IF NOT EXISTS once_waits (
    id TEXT PRIMARY KEY NOT NULL,
    owner_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    owner_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    event_type TEXT NOT NULL,
    event_filter_json TEXT NOT NULL DEFAULT '{}',
    prompt TEXT NOT NULL DEFAULT '',
    deadline_at TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'armed'
        CONSTRAINT ck_once_waits_state CHECK (
            state IN ('armed', 'fired', 'expired', 'cancelled')
        ),
    outcome_json TEXT,
    created_at TEXT NOT NULL,
    consumed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_once_waits_state_event
    ON once_waits (state, event_type);

CREATE INDEX IF NOT EXISTS idx_once_waits_state_deadline
    ON once_waits (state, deadline_at);

-- ============================================================================
-- 8. Browser Domain (browser_profiles, browser_tabs, page_annotations)
-- ============================================================================

CREATE TABLE IF NOT EXISTS browser_profiles (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    scope_kind TEXT NOT NULL
        CONSTRAINT ck_browser_profiles_scope_kind CHECK (scope_kind IN ('global', 'project', 'bot')),
    owner_id TEXT,
    partition_key TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS browser_tabs (
    id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    profile_id TEXT NOT NULL REFERENCES browser_profiles (id) ON DELETE CASCADE,
    url TEXT NOT NULL DEFAULT 'about:blank',
    title TEXT NOT NULL DEFAULT '',
    host_kind TEXT NOT NULL DEFAULT 'desktop'
        CONSTRAINT ck_browser_tabs_host_kind CHECK (host_kind IN ('desktop', 'headless')),
    is_pinned INTEGER NOT NULL DEFAULT 0,
    last_active_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_browser_tabs_session
    ON browser_tabs (session_id, last_active_at DESC);

CREATE TABLE IF NOT EXISTS page_annotations (
    id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    browser_tab_id TEXT REFERENCES browser_tabs (id) ON DELETE SET NULL,
    intent TEXT NOT NULL DEFAULT 'change'
        CONSTRAINT ck_page_annotations_intent CHECK (intent IN ('change', 'question')),
    priority TEXT NOT NULL DEFAULT 'normal'
        CONSTRAINT ck_page_annotations_priority CHECK (priority IN ('low', 'normal', 'high')),
    payload_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft'
        CONSTRAINT ck_page_annotations_status CHECK (status IN ('draft', 'sent', 'resolved')),
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_page_annotations_session
    ON page_annotations (session_id, status);

-- ============================================================================
-- 9. GitHub Snapshot Domain (github_object_snapshots)
-- ============================================================================

CREATE TABLE IF NOT EXISTS github_object_snapshots (
    id TEXT PRIMARY KEY NOT NULL,
    host TEXT NOT NULL DEFAULT 'github.com',
    owner TEXT NOT NULL,
    repo TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'pr'
        CONSTRAINT ck_github_object_snapshots_kind CHECK (kind IN ('pr', 'issue')),
    number INTEGER NOT NULL
        CONSTRAINT ck_github_object_snapshots_number CHECK (number >= 1),
    title TEXT NOT NULL DEFAULT '',
    url TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'open'
        CONSTRAINT ck_github_object_snapshots_state CHECK (state IN ('draft', 'open', 'merged', 'closed')),
    mergeable TEXT NOT NULL DEFAULT 'unknown'
        CONSTRAINT ck_github_object_snapshots_mergeable CHECK (
            mergeable IN ('mergeable', 'conflicted', 'unknown')
        ),
    ci_status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_github_object_snapshots_ci_status CHECK (
            ci_status IN ('passed', 'failed', 'pending', 'neutral')
        ),
    ci_summary TEXT NOT NULL DEFAULT '',
    unresolved_threads INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_github_object_snapshots_unresolved CHECK (unresolved_threads >= 0),
    head_sha TEXT,
    base_branch TEXT,
    etag TEXT,
    synced_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT uq_github_object_snapshots_ref UNIQUE (host, owner, repo, kind, number)
);

CREATE INDEX IF NOT EXISTS idx_github_snapshots_repo_number
    ON github_object_snapshots (owner, repo, number);

CREATE INDEX IF NOT EXISTS idx_github_snapshots_synced_at
    ON github_object_snapshots (synced_at);

-- ============================================================================
-- 10. Device Pairing & Auth Domain (paired_devices, pairing_sessions)
-- ============================================================================

CREATE TABLE IF NOT EXISTS paired_devices (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    role TEXT NOT NULL
        CONSTRAINT ck_paired_devices_role CHECK (role IN ('ui_client', 'execution_node')),
    scopes_json TEXT NOT NULL DEFAULT '[]',
    token_hash TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    platform TEXT NOT NULL
        CONSTRAINT ck_paired_devices_platform CHECK (
            platform IN ('macos', 'windows', 'linux', 'android', 'web')
        ),
    public_key TEXT,
    host_id TEXT,
    created_at TEXT NOT NULL,
    last_seen_at TEXT,
    revoked_at TEXT,
    last_ip TEXT
);

CREATE INDEX IF NOT EXISTS idx_paired_devices_revoked_at
    ON paired_devices (revoked_at);

CREATE INDEX IF NOT EXISTS idx_paired_devices_role_revoked
    ON paired_devices (role, revoked_at);

CREATE INDEX IF NOT EXISTS idx_paired_devices_host_id
    ON paired_devices (host_id);

CREATE TABLE IF NOT EXISTS pairing_sessions (
    id TEXT PRIMARY KEY NOT NULL,
    code_hash TEXT NOT NULL,
    role TEXT NOT NULL
        CONSTRAINT ck_pairing_sessions_role CHECK (role IN ('ui_client', 'execution_node')),
    label TEXT,
    scopes_json TEXT NOT NULL DEFAULT '[]',
    transport_hint TEXT NOT NULL DEFAULT 'direct'
        CONSTRAINT ck_pairing_sessions_transport_hint CHECK (transport_hint IN ('direct', 'relay')),
    expires_at TEXT NOT NULL,
    consumed_at TEXT,
    consumed_by_device_id TEXT REFERENCES paired_devices (id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    CONSTRAINT uq_pairing_sessions_code_hash UNIQUE (code_hash)
);

CREATE INDEX IF NOT EXISTS idx_pairing_sessions_expires_at
    ON pairing_sessions (expires_at);

CREATE INDEX IF NOT EXISTS idx_pairing_sessions_consumed_at
    ON pairing_sessions (consumed_at);

-- ============================================================================
-- 11. System Domain (change_events, idempotency_keys, app_settings)
-- ============================================================================

CREATE TABLE IF NOT EXISTS change_events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    entity TEXT NOT NULL,
    action TEXT NOT NULL
        CONSTRAINT ck_change_events_action CHECK (
            action IN ('created', 'updated', 'deleted', 'state_changed')
        ),
    entity_id TEXT NOT NULL,
    scope_json TEXT NOT NULL DEFAULT '{}',
    revision INTEGER,
    patch_json TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    idem_key TEXT PRIMARY KEY NOT NULL,
    method TEXT NOT NULL,
    route TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    status_code INTEGER NOT NULL,
    response_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_idempotency_keys_expires
    ON idempotency_keys (expires_at);

CREATE TABLE IF NOT EXISTS app_settings (
    key TEXT PRIMARY KEY NOT NULL,
    value_json TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS app_settings;
DROP TABLE IF EXISTS idempotency_keys;
DROP TABLE IF EXISTS change_events;

DROP TABLE IF EXISTS pairing_sessions;
DROP TABLE IF EXISTS paired_devices;

DROP TABLE IF EXISTS github_object_snapshots;

DROP TABLE IF EXISTS page_annotations;
DROP TABLE IF EXISTS browser_tabs;
DROP TABLE IF EXISTS browser_profiles;

DROP TABLE IF EXISTS once_waits;
DROP TABLE IF EXISTS workflow_runs;
DROP TABLE IF EXISTS workflows;

DROP TABLE IF EXISTS outbox_items;
DROP TABLE IF EXISTS connector_routes;
DROP TABLE IF EXISTS connector_bot_acl;
DROP TABLE IF EXISTS connector_whitelist;
DROP TABLE IF EXISTS connectors;

DROP TABLE IF EXISTS mailbox_deliveries;
DROP TABLE IF EXISTS bot_messages;
DROP TABLE IF EXISTS swarm_telemetry_summaries;
DROP TABLE IF EXISTS verification_receipts;
DROP TABLE IF EXISTS worktree_leases;
DROP TABLE IF EXISTS swarm_dispatches;
DROP TABLE IF EXISTS item_dependencies;
DROP TABLE IF EXISTS work_item_links;
DROP TABLE IF EXISTS work_item_comments;
DROP TABLE IF EXISTS work_items;
DROP TABLE IF EXISTS swarm_tasks;

DROP TABLE IF EXISTS inbox_items;

DROP TABLE IF EXISTS code_comments;
DROP TABLE IF EXISTS memory_tidy_runs;
DROP TABLE IF EXISTS run_queue_items;
DROP TABLE IF EXISTS runs;
DROP TABLE IF EXISTS session_harness_threads;
DROP TABLE IF EXISTS session_rewinds;
DROP TABLE IF EXISTS session_nodes;
DROP TABLE IF EXISTS sessions;

DROP TABLE IF EXISTS retired_worktree_names;
DROP TABLE IF EXISTS worktrees;
DROP TABLE IF EXISTS bot_projects;
DROP TABLE IF EXISTS projects;

DROP TABLE IF EXISTS bots;
DROP TABLE IF EXISTS bot_folders;
-- +goose StatementEnd
