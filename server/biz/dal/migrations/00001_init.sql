-- +goose Up
-- Canonical Ello control-plane SQLite schema.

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
    name_key TEXT NOT NULL,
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
    allowed_skills_json TEXT NOT NULL DEFAULT '[]',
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

CREATE UNIQUE INDEX IF NOT EXISTS uq_bots_active_name_key
    ON bots (name_key)
    WHERE archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_bots_folder
    ON bots (folder_id, folder_position ASC);

-- ============================================================================
-- 2. Workspace Domain (projects, bot_projects, worktrees, retired_worktree_names)
-- ============================================================================

CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    root_path TEXT NOT NULL,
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

CREATE UNIQUE INDEX IF NOT EXISTS uq_projects_active_root_path
    ON projects (root_path)
    WHERE archived_at IS NULL;

CREATE TABLE IF NOT EXISTS bot_projects (
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    access_role TEXT NOT NULL DEFAULT 'member'
        CONSTRAINT ck_bot_projects_access_role CHECK (access_role IN ('member', 'readonly')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (bot_id, project_id)
);

CREATE INDEX IF NOT EXISTS idx_bot_projects_project
    ON bot_projects (project_id);

CREATE TABLE IF NOT EXISTS worktrees (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    repo_rel_path TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL,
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
    updated_at TEXT NOT NULL,
    CONSTRAINT uq_worktrees_project_path UNIQUE (project_id, path)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_worktrees_primary_per_repo
    ON worktrees (project_id, repo_rel_path)
    WHERE is_primary = 1;

CREATE INDEX IF NOT EXISTS idx_worktrees_project_primary_updated
    ON worktrees (project_id, is_primary DESC, updated_at DESC, id DESC);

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
            session_kind IN ('home', 'project', 'btw', 'delegation', 'automation')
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
    last_message_preview TEXT NOT NULL DEFAULT '',
    origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    origin_automation_id TEXT REFERENCES automations (id) ON DELETE SET NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sessions_bot_home
    ON sessions (bot_id)
    WHERE session_kind = 'home' AND archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_active_list
    ON sessions (bot_id, ephemeral, pinned DESC, updated_at DESC, id DESC)
    WHERE archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_updated
    ON sessions (bot_id, ephemeral, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_project_wt
    ON sessions (project_id, worktree_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_worktree_updated
    ON sessions (worktree_id, updated_at DESC)
    WHERE worktree_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_parent
    ON sessions (parent_session_id)
    WHERE parent_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_fork_origin
    ON sessions (forked_from_session_id, forked_at_node_id);

CREATE INDEX IF NOT EXISTS idx_sessions_bot_origin
    ON sessions (bot_id, origin_bot_id);

CREATE TABLE IF NOT EXISTS session_nodes (
    node_id TEXT PRIMARY KEY NOT NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    parent_node_id TEXT REFERENCES session_nodes (node_id) ON DELETE SET NULL,
    seq INTEGER NOT NULL,
    kind TEXT NOT NULL,
    role TEXT,
    reply_to_node_id TEXT REFERENCES session_nodes (node_id) ON DELETE SET NULL,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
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

CREATE INDEX IF NOT EXISTS idx_session_nodes_session_input
    ON session_nodes (session_id, input_id)
    WHERE input_id IS NOT NULL;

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
                'user', 'automation', 'delegation', 'connector',
                'approval_resume', 'mailbox_wake', 'swarm_critical_wake', 'memory_tidy'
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
    dispatch_id TEXT REFERENCES delegation_dispatches (id) ON DELETE SET NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_runs_one_active_per_session
    ON runs (session_id)
    WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer');

CREATE INDEX IF NOT EXISTS idx_runs_session_active
    ON runs (session_id)
    WHERE status IN ('queued', 'running', 'waiting_for_user', 'waiting_for_peer');

CREATE INDEX IF NOT EXISTS idx_runs_scheduler
    ON runs (status, priority DESC, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_runs_session_created
    ON runs (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runs_bot_created
    ON runs (bot_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runs_dispatch
    ON runs (dispatch_id)
    WHERE dispatch_id IS NOT NULL;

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
    trigger_kind TEXT NOT NULL DEFAULT 'user'
        CONSTRAINT ck_run_queue_trigger_kind CHECK (
            trigger_kind IN (
                'user', 'automation', 'delegation', 'connector',
                'approval_resume', 'mailbox_wake', 'swarm_critical_wake', 'memory_tidy'
            )
        ),
    priority INTEGER NOT NULL DEFAULT 100,
    dispatch_id TEXT REFERENCES delegation_dispatches (id) ON DELETE SET NULL,
    traceparent TEXT,
    tracestate TEXT
);

CREATE INDEX IF NOT EXISTS idx_run_queue_session
    ON run_queue_items (session_id, status, position ASC);

CREATE INDEX IF NOT EXISTS idx_run_queue_session_pos_desc
    ON run_queue_items (session_id, position DESC);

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

CREATE INDEX IF NOT EXISTS idx_code_comments_worktree_created
    ON code_comments (worktree_id, created_at ASC);

-- ============================================================================
-- 4. Inbox Domain (inbox_items)
-- ============================================================================

CREATE TABLE IF NOT EXISTS inbox_items (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_inbox_items_kind CHECK (
            kind IN (
                'cmd', 'choice', 'fail', 'memory_candidate',
                'browser_handoff', 'browser_write', 'computer_foreground',
                'soul_edit', 'bot_offer', 'peer_ask'
            )
        ),
    state TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_inbox_items_state CHECK (
            state IN (
                'pending', 'resolved', 'approved', 'rejected',
                'cancelled', 'superseded', 'ignored', 'expired'
            )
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

CREATE INDEX IF NOT EXISTS idx_inbox_bot_state_created
    ON inbox_items (bot_id, state, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_session_state
    ON inbox_items (session_id, state)
    WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_inbox_session_call
    ON inbox_items (session_id, call_id)
    WHERE call_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_inbox_session_kind_state
    ON inbox_items (session_id, kind, state);

-- ============================================================================
-- 5. Delegation, Work Item, Mailbox & Wait Domains (delegation_tasks,
--    delegation_dispatches, work_items, work_item_comments, work_item_links,
--    work_item_shares, worktree_leases, bot_messages, mailbox_deliveries,
--    event_waits)
-- ============================================================================

CREATE TABLE IF NOT EXISTS delegation_tasks (
    id TEXT PRIMARY KEY NOT NULL,
    swarm_id TEXT NOT NULL,
    coordinator_session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    spec_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_delegation_tasks_status CHECK (
            status IN ('pending', 'running', 'blocked', 'completed', 'failed', 'cancelled')
        ),
    active_dispatch_id TEXT REFERENCES delegation_dispatches (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED,
    assigned_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    assigned_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    result_json TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    depth INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_delegation_tasks_swarm_status
    ON delegation_tasks (swarm_id, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_delegation_tasks_coordinator
    ON delegation_tasks (coordinator_session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_delegation_tasks_assigned_session
    ON delegation_tasks (assigned_session_id)
    WHERE assigned_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_delegation_tasks_work_item
    ON delegation_tasks (work_item_id)
    WHERE work_item_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS delegation_dispatches (
    id TEXT PRIMARY KEY NOT NULL,
    task_id TEXT NOT NULL REFERENCES delegation_tasks (id) ON DELETE CASCADE,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    attempt INTEGER NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'running'
        CONSTRAINT ck_delegation_dispatches_status CHECK (
            status IN ('running', 'completed', 'failed', 'stale', 'cancelled')
        ),
    traceparent TEXT,
    tracestate TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT,
    progress_note TEXT,
    CONSTRAINT uq_delegation_dispatches_task_attempt UNIQUE (task_id, attempt)
);

CREATE INDEX IF NOT EXISTS idx_delegation_dispatches_task_status
    ON delegation_dispatches (task_id, status, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_delegation_dispatches_session
    ON delegation_dispatches (session_id, started_at DESC);

CREATE TABLE IF NOT EXISTS work_items (
    id TEXT PRIMARY KEY NOT NULL,
    owner_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    origin_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    swarm_task_id TEXT REFERENCES delegation_tasks (id) ON DELETE SET NULL,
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
    source_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    source_node_id TEXT REFERENCES session_nodes (node_id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_work_items_keyset
    ON work_items (updated_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_work_items_owner_status
    ON work_items (owner_bot_id, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_work_items_session_status
    ON work_items (session_id, status)
    WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_work_items_source_session
    ON work_items (source_session_id)
    WHERE source_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_work_items_project_updated
    ON work_items (project_id, updated_at DESC)
    WHERE project_id IS NOT NULL;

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
    created_at TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'comment'
        CONSTRAINT ck_work_item_comments_kind CHECK (
            kind IN ('comment', 'ask', 'answer', 'status_change', 'progress')
        ),
    ask_json TEXT,
    progress_json TEXT,
    reply_to_comment_id TEXT REFERENCES work_item_comments (id) ON DELETE SET NULL,
    reply_to_question TEXT,
    source_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    source_node_id TEXT REFERENCES session_nodes (node_id) ON DELETE SET NULL,
    source_run_id TEXT REFERENCES runs (id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_created
    ON work_item_comments (item_id, created_at ASC, id ASC);

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_kind
    ON work_item_comments (item_id, kind, created_at DESC, id DESC);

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

CREATE UNIQUE INDEX IF NOT EXISTS uq_work_item_links_item_kind_target
    ON work_item_links (item_id, link_kind, target_ref);

CREATE INDEX IF NOT EXISTS idx_work_item_links_item_created
    ON work_item_links (item_id, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_work_item_links_kind_target
    ON work_item_links (link_kind, target_ref);

CREATE INDEX IF NOT EXISTS idx_work_item_links_inbox_item
    ON work_item_links (inbox_item_id)
    WHERE inbox_item_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS work_item_shares (
    item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    access_level TEXT NOT NULL DEFAULT 'read'
        CONSTRAINT ck_work_item_shares_access_level CHECK (access_level IN ('read', 'write')),
    granted_by_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (item_id, bot_id)
);

CREATE INDEX IF NOT EXISTS idx_work_item_shares_bot_item
    ON work_item_shares (bot_id, item_id);

CREATE TABLE IF NOT EXISTS worktree_leases (
    worktree_id TEXT NOT NULL REFERENCES worktrees (id) ON DELETE CASCADE,
    holder_key TEXT NOT NULL,
    holder_dispatch_id TEXT REFERENCES delegation_dispatches (id) ON DELETE SET NULL,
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

CREATE INDEX IF NOT EXISTS idx_worktree_leases_holder_key
    ON worktree_leases (holder_key);

CREATE INDEX IF NOT EXISTS idx_worktree_leases_dispatch
    ON worktree_leases (holder_dispatch_id)
    WHERE holder_dispatch_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_worktree_leases_session
    ON worktree_leases (holder_session_id)
    WHERE holder_session_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS bot_messages (
    id TEXT PRIMARY KEY NOT NULL,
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
    dispatch_id TEXT REFERENCES delegation_dispatches (id) ON DELETE SET NULL,
    traceparent TEXT,
    tracestate TEXT,
    created_at TEXT NOT NULL,
    queued_at TEXT,
    delivered_at TEXT,
    consumed_at TEXT,
    hop_count INTEGER NOT NULL DEFAULT 0,
    awaits_answer INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_session_status
    ON bot_messages (to_session_id, status, created_at ASC)
    WHERE to_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_bot_status
    ON bot_messages (to_bot_id, status, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_bot_messages_from_bot
    ON bot_messages (from_bot_id);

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

CREATE TABLE IF NOT EXISTS event_waits (
    id TEXT PRIMARY KEY NOT NULL,
    target_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    target_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    wait_kind TEXT NOT NULL
        CONSTRAINT ck_event_waits_kind CHECK (
            wait_kind IN ('delegate_settled', 'mail_reply', 'timer', 'external_event')
        ),
    match_ref_id TEXT NOT NULL DEFAULT '',
    event_filter_json TEXT NOT NULL DEFAULT '{}',
    deadline_at TEXT,
    prompt_note TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'active'
        CONSTRAINT ck_event_waits_state CHECK (
            state IN ('active', 'resolved_by_event', 'timed_out', 'cancelled')
        ),
    outcome_json TEXT,
    traceparent TEXT NOT NULL DEFAULT '',
    tracestate TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    resolved_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_event_waits_active_deadline
    ON event_waits (state, deadline_at)
    WHERE state = 'active' AND deadline_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_event_waits_active_match
    ON event_waits (state, wait_kind, match_ref_id)
    WHERE state = 'active';

CREATE INDEX IF NOT EXISTS idx_event_waits_target_session
    ON event_waits (target_session_id, state, created_at DESC)
    WHERE target_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_event_waits_target_bot_created
    ON event_waits (target_bot_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_event_waits_work_item
    ON event_waits (work_item_id)
    WHERE work_item_id IS NOT NULL;

-- ============================================================================
-- 6. Connector & Outbound Delivery Domain (connectors, connector_whitelist,
--    connector_bot_acl, connector_routes, connector_audit_logs, outbox_items)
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

CREATE UNIQUE INDEX IF NOT EXISTS uq_connectors_singleton_github
    ON connectors (kind)
    WHERE kind = 'github';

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

CREATE INDEX IF NOT EXISTS idx_connector_bot_acl_bot
    ON connector_bot_acl (bot_id);

CREATE TABLE IF NOT EXISTS connector_routes (
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    peer_id TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    active_session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (connector_id, peer_id, bot_id)
);

CREATE TABLE IF NOT EXISTS connector_audit_logs (
    id TEXT PRIMARY KEY NOT NULL,
    connector_id TEXT REFERENCES connectors (id) ON DELETE SET NULL,
    connector_kind TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    bot_name TEXT NOT NULL DEFAULT '',
    session_id TEXT,
    run_id TEXT,
    operation TEXT NOT NULL,
    target_ref TEXT,
    outcome TEXT NOT NULL
        CONSTRAINT ck_connector_audit_logs_outcome CHECK (
            outcome IN ('allowed', 'denied', 'error')
        ),
    detail TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_connector_audit_logs_created
    ON connector_audit_logs (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_connector_audit_logs_bot_created
    ON connector_audit_logs (bot_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_connector_audit_logs_kind_outcome
    ON connector_audit_logs (connector_kind, outcome, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_connector_audit_logs_connector
    ON connector_audit_logs (connector_id, created_at DESC, id DESC)
    WHERE connector_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS outbox_items (
    id TEXT PRIMARY KEY NOT NULL,
    connector_id TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    peer_id TEXT NOT NULL,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_outbox_items_kind CHECK (
            kind IN ('reply', 'proactive', 'inbox_prompt', 'automation')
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

CREATE INDEX IF NOT EXISTS idx_outbox_connector_peer_created
    ON outbox_items (connector_id, peer_id, created_at DESC, id DESC)
    WHERE session_id IS NOT NULL;

-- ============================================================================
-- 7. Automation Domain (automations, automation_runs)
-- ============================================================================

CREATE TABLE IF NOT EXISTS automations (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
    worktree_id TEXT REFERENCES worktrees (id) ON DELETE SET NULL,
    trigger_kind TEXT NOT NULL
        CONSTRAINT ck_automations_trigger_kind CHECK (
            trigger_kind IN ('cron', 'interval', 'event', 'manual')
        ),
    schedule_expr TEXT,
    timezone TEXT NOT NULL DEFAULT 'UTC',
    overlap_policy TEXT NOT NULL DEFAULT 'skip'
        CONSTRAINT ck_automations_overlap_policy CHECK (
            overlap_policy IN ('skip', 'queue', 'parallel')
        ),
    precheck_cmd TEXT,
    precheck_timeout_s INTEGER NOT NULL DEFAULT 15,
    prompt TEXT NOT NULL,
    delivery_policy TEXT NOT NULL DEFAULT 'on_non_empty'
        CONSTRAINT ck_automations_delivery_policy CHECK (
            delivery_policy IN ('always', 'on_non_empty', 'on_alert', 'never')
        ),
    target_connector_id TEXT REFERENCES connectors (id) ON DELETE SET NULL,
    target_peer_id TEXT,
    enabled INTEGER NOT NULL DEFAULT 1,
    next_fire_at TEXT,
    last_run_id TEXT REFERENCES automation_runs (id) ON DELETE SET NULL,
    last_run_at TEXT,
    last_status TEXT NOT NULL DEFAULT 'idle'
        CONSTRAINT ck_automations_last_status CHECK (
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

CREATE INDEX IF NOT EXISTS idx_automations_next_fire
    ON automations (enabled, next_fire_at)
    WHERE enabled = 1;

CREATE INDEX IF NOT EXISTS idx_automations_bot_updated
    ON automations (bot_id, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS automation_runs (
    id TEXT PRIMARY KEY NOT NULL,
    automation_id TEXT NOT NULL REFERENCES automations (id) ON DELETE CASCADE,
    session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    run_id TEXT REFERENCES runs (id) ON DELETE SET NULL,
    trigger_source TEXT NOT NULL
        CONSTRAINT ck_automation_runs_trigger_source CHECK (
            trigger_source IN ('schedule', 'manual', 'event')
        ),
    status TEXT NOT NULL
        CONSTRAINT ck_automation_runs_status CHECK (
            status IN ('queued', 'prechecking', 'skipped_precheck', 'running', 'completed', 'failed')
        ),
    precheck_exit INTEGER,
    precheck_output TEXT,
    delivery_status TEXT
        CONSTRAINT ck_automation_runs_delivery_status CHECK (
            delivery_status IS NULL OR delivery_status IN ('pending', 'sent', 'failed', 'skipped')
        ),
    delivery_reason TEXT,
    output_summary TEXT,
    duration_ms INTEGER,
    error_code TEXT,
    error_message TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_automation_runs_automation_started
    ON automation_runs (automation_id, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_automation_runs_session_id
    ON automation_runs (session_id);

-- ============================================================================
-- 8. Browser Domain (browser_profiles, browser_tabs)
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
        CONSTRAINT ck_pairing_sessions_role CHECK (role IN ('ui_client', 'execution_node', 'paired_server')),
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

CREATE INDEX IF NOT EXISTS idx_change_events_created_at
    ON change_events (created_at);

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

-- ============================================================================
-- 12. Peer Federation Domain (paired_servers, peer_outbox,
--     peer_mutation_receipts, peer_links, peer_allowances)
-- ============================================================================

CREATE TABLE IF NOT EXISTS paired_servers (
    id TEXT PRIMARY KEY NOT NULL,
    server_id TEXT NOT NULL,
    name TEXT NOT NULL,
    public_key TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    endpoint TEXT,
    transport_hint TEXT NOT NULL DEFAULT 'direct'
        CONSTRAINT ck_paired_servers_transport CHECK (transport_hint IN ('direct', 'relay')),
    inbound_token_hash TEXT NOT NULL,
    outbound_token_cipher TEXT NOT NULL DEFAULT '',
    trust_revision INTEGER NOT NULL DEFAULT 1
        CONSTRAINT ck_paired_servers_trust_rev CHECK (trust_revision >= 1),
    capabilities_json TEXT NOT NULL DEFAULT '[]',
    cached_bots_json TEXT NOT NULL DEFAULT '[]',
    cached_bots_at TEXT,
    tailscale_node TEXT,
    last_seen_at TEXT,
    disconnected_at TEXT,
    revoked_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT uq_paired_servers_server_id UNIQUE (server_id)
);

CREATE INDEX IF NOT EXISTS idx_paired_servers_fingerprint
    ON paired_servers (fingerprint);

CREATE INDEX IF NOT EXISTS idx_paired_servers_revoked
    ON paired_servers (revoked_at);

CREATE TABLE IF NOT EXISTS peer_outbox (
    id TEXT PRIMARY KEY NOT NULL,
    peer_id TEXT NOT NULL REFERENCES paired_servers (id) ON DELETE CASCADE,
    conversation_key TEXT NOT NULL DEFAULT '',
    coalesce_key TEXT,
    request_id TEXT NOT NULL,
    method TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CONSTRAINT ck_peer_outbox_status CHECK (
            status IN ('pending', 'sending', 'held', 'acked', 'failed', 'expired')
        ),
    held_reason TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    next_retry_at TEXT,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT uq_peer_outbox_peer_request UNIQUE (peer_id, request_id)
);

CREATE INDEX IF NOT EXISTS idx_peer_outbox_drain
    ON peer_outbox (peer_id, status, next_retry_at, created_at ASC, id ASC);

CREATE INDEX IF NOT EXISTS idx_peer_outbox_coalesce
    ON peer_outbox (peer_id, coalesce_key, status);

CREATE INDEX IF NOT EXISTS idx_peer_outbox_conversation
    ON peer_outbox (peer_id, conversation_key, status);

CREATE TABLE IF NOT EXISTS peer_mutation_receipts (
    caller_server_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    method TEXT NOT NULL,
    payload_hash TEXT NOT NULL,
    status_code INTEGER NOT NULL,
    response_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    PRIMARY KEY (caller_server_id, request_id)
);

CREATE INDEX IF NOT EXISTS idx_peer_mutation_receipts_expires
    ON peer_mutation_receipts (expires_at);

CREATE INDEX IF NOT EXISTS idx_peer_mutation_receipts_created
    ON peer_mutation_receipts (created_at ASC);

CREATE TABLE IF NOT EXISTS peer_links (
    id TEXT PRIMARY KEY NOT NULL,
    peer_id TEXT NOT NULL REFERENCES paired_servers (id) ON DELETE CASCADE,
    peer_server_id TEXT NOT NULL,
    direction TEXT NOT NULL
        CONSTRAINT ck_peer_links_direction CHECK (direction IN ('outbound', 'inbound')),
    kind TEXT NOT NULL
        CONSTRAINT ck_peer_links_kind CHECK (kind IN ('mail', 'delegate')),
    origin_hop INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_peer_links_origin_hop CHECK (origin_hop IN (0, 1)),
    conversation_key TEXT NOT NULL DEFAULT '',
    local_ref_id TEXT NOT NULL DEFAULT '',
    remote_ref_id TEXT NOT NULL DEFAULT '',
    local_dispatch_id TEXT,
    remote_dispatch_id TEXT,
    local_bot_id TEXT,
    local_session_id TEXT,
    remote_bot_ref TEXT NOT NULL DEFAULT '',
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    inbox_item_id TEXT REFERENCES inbox_items (id) ON DELETE SET NULL,
    state TEXT NOT NULL DEFAULT 'running'
        CONSTRAINT ck_peer_links_state CHECK (
            state IN (
                'pending_approval', 'queued_offline', 'running', 'blocked',
                'completed', 'failed', 'cancelled'
            )
        ),
    freshness TEXT NOT NULL DEFAULT 'live'
        CONSTRAINT ck_peer_links_freshness CHECK (
            freshness IN ('live', 'cached', 'unverifiable')
        ),
    stop_owed INTEGER NOT NULL DEFAULT 0
        CONSTRAINT ck_peer_links_stop_owed CHECK (stop_owed IN (0, 1)),
    reconnect_deadline_at TEXT,
    payload_json TEXT NOT NULL DEFAULT '{}',
    result_json TEXT,
    error_code TEXT,
    error_message TEXT,
    last_synced_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_peer_links_peer_state
    ON peer_links (peer_id, state, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_peer_links_local_ref
    ON peer_links (kind, local_ref_id);

CREATE INDEX IF NOT EXISTS idx_peer_links_remote_ref
    ON peer_links (peer_id, kind, remote_ref_id);

CREATE INDEX IF NOT EXISTS idx_peer_links_local_session
    ON peer_links (local_session_id, direction);

CREATE INDEX IF NOT EXISTS idx_peer_links_inbox_item
    ON peer_links (inbox_item_id);

CREATE INDEX IF NOT EXISTS idx_peer_links_deadline
    ON peer_links (state, reconnect_deadline_at);

CREATE TABLE IF NOT EXISTS peer_allowances (
    id TEXT PRIMARY KEY NOT NULL,
    peer_fingerprint TEXT NOT NULL,
    local_bot_id TEXT NOT NULL DEFAULT '*',
    policy TEXT NOT NULL
        CONSTRAINT ck_peer_allowances_policy CHECK (
            policy IN ('always_allow', 'ask', 'deny')
        ),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT uq_peer_allowances_fp_bot UNIQUE (peer_fingerprint, local_bot_id)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS peer_allowances;
DROP TABLE IF EXISTS peer_links;
DROP TABLE IF EXISTS peer_mutation_receipts;
DROP TABLE IF EXISTS peer_outbox;
DROP TABLE IF EXISTS paired_servers;

DROP TABLE IF EXISTS app_settings;
DROP TABLE IF EXISTS idempotency_keys;
DROP TABLE IF EXISTS change_events;

DROP TABLE IF EXISTS pairing_sessions;
DROP TABLE IF EXISTS paired_devices;

DROP TABLE IF EXISTS github_object_snapshots;

DROP TABLE IF EXISTS browser_tabs;
DROP TABLE IF EXISTS browser_profiles;

DROP TABLE IF EXISTS automation_runs;
DROP TABLE IF EXISTS automations;

DROP TABLE IF EXISTS outbox_items;
DROP TABLE IF EXISTS connector_audit_logs;
DROP TABLE IF EXISTS connector_routes;
DROP TABLE IF EXISTS connector_bot_acl;
DROP TABLE IF EXISTS connector_whitelist;
DROP TABLE IF EXISTS connectors;

DROP TABLE IF EXISTS event_waits;
DROP TABLE IF EXISTS mailbox_deliveries;
DROP TABLE IF EXISTS bot_messages;
DROP TABLE IF EXISTS worktree_leases;
DROP TABLE IF EXISTS work_item_shares;
DROP TABLE IF EXISTS work_item_links;
DROP TABLE IF EXISTS work_item_comments;
DROP TABLE IF EXISTS work_items;
DROP TABLE IF EXISTS delegation_dispatches;
DROP TABLE IF EXISTS delegation_tasks;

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
