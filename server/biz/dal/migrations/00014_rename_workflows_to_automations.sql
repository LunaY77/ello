-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE automations (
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
    last_run_id TEXT,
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

INSERT INTO automations (
    id, name, bot_id, project_id, worktree_id, trigger_kind, schedule_expr,
    timezone, overlap_policy, precheck_cmd, precheck_timeout_s, prompt,
    delivery_policy, target_connector_id, target_peer_id, enabled, next_fire_at,
    last_run_id, last_run_at, last_status, revision, created_at, updated_at,
    event_filter_json, once, deadline_at, work_item_id
)
SELECT
    id, name, bot_id, project_id, worktree_id, trigger_kind, schedule_expr,
    timezone, overlap_policy, precheck_cmd, precheck_timeout_s, prompt,
    delivery_policy, target_connector_id, target_peer_id, enabled, next_fire_at,
    last_run_id, last_run_at, last_status, revision, created_at, updated_at,
    event_filter_json, once, deadline_at, work_item_id
FROM workflows;

CREATE TABLE automation_runs (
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
    error_message TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT
);

INSERT INTO automation_runs (
    id, automation_id, session_id, run_id, trigger_source, status,
    precheck_exit, precheck_output, delivery_status, delivery_reason,
    output_summary, duration_ms, error_message, started_at, ended_at
)
SELECT
    id, workflow_id, session_id, run_id, trigger_source, status,
    precheck_exit, precheck_output, delivery_status, delivery_reason,
    output_summary, duration_ms, error_message, started_at, ended_at
FROM workflow_runs;

DROP INDEX IF EXISTS idx_workflow_runs_session_id;
DROP INDEX IF EXISTS idx_wf_runs_wf_started;
DROP TABLE workflow_runs;

DROP INDEX IF EXISTS idx_workflows_next_fire;
DROP TABLE workflows;

CREATE INDEX IF NOT EXISTS idx_automations_next_fire
    ON automations (enabled, next_fire_at)
    WHERE enabled = 1;

CREATE INDEX IF NOT EXISTS idx_automation_runs_automation_started
    ON automation_runs (automation_id, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_automation_runs_session_id
    ON automation_runs (session_id);

CREATE TABLE sessions_next (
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
    parent_session_id TEXT REFERENCES sessions_next (id) ON DELETE SET NULL,
    parent_call_id TEXT,
    forked_from_session_id TEXT REFERENCES sessions_next (id) ON DELETE SET NULL,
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
    origin_bot_id TEXT,
    origin_automation_id TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO sessions_next (
    id, session_kind, bot_id, project_id, worktree_id, harness_id, harness_ref,
    harness_ref_stale, pending_harness_switch, parent_session_id, parent_call_id,
    forked_from_session_id, forked_at_node_id, fork_anchor_json, ephemeral,
    active_head_node_id, latest_seq, last_read_seq, title, pinned, muted,
    archived_at, model_override, effort_override, fast_override,
    permission_mode_override, computer_target_override, context_tokens,
    context_prev_tokens, context_window, context_breakdown_json, last_suggestion,
    last_message_preview, origin_bot_id, origin_automation_id, revision,
    created_at, updated_at
)
SELECT
    id,
    CASE session_kind WHEN 'workflow' THEN 'automation' ELSE session_kind END,
    bot_id, project_id, worktree_id, harness_id, harness_ref,
    harness_ref_stale, pending_harness_switch, parent_session_id, parent_call_id,
    forked_from_session_id, forked_at_node_id, fork_anchor_json, ephemeral,
    active_head_node_id, latest_seq, last_read_seq, title, pinned, muted,
    archived_at, model_override, effort_override, fast_override,
    permission_mode_override, computer_target_override, context_tokens,
    context_prev_tokens, context_window, context_breakdown_json, last_suggestion,
    last_message_preview, origin_bot_id, origin_workflow_id, revision,
    created_at, updated_at
FROM sessions;

DROP TABLE sessions;
ALTER TABLE sessions_next RENAME TO sessions;

CREATE UNIQUE INDEX IF NOT EXISTS uq_sessions_bot_home
    ON sessions (bot_id)
    WHERE session_kind = 'home' AND archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_updated
    ON sessions (bot_id, ephemeral, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_project_wt
    ON sessions (project_id, worktree_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_fork_origin
    ON sessions (forked_from_session_id, forked_at_node_id);

CREATE INDEX IF NOT EXISTS idx_sessions_bot_origin
    ON sessions (bot_id, origin_bot_id);

CREATE TABLE runs_next (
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

INSERT INTO runs_next (
    id, session_id, bot_id, harness_id, status, trigger_kind, priority,
    harness_pid, trace_id, parent_span_id, usage_json, cost_usd_est,
    cache_savings_usd_est, error_code, error_message, created_at, started_at,
    ended_at, swarm_id, dispatch_id, timeout_seconds, infra_retry_count
)
SELECT
    id, session_id, bot_id, harness_id, status,
    CASE trigger_kind WHEN 'workflow' THEN 'automation' ELSE trigger_kind END,
    priority, harness_pid, trace_id, parent_span_id, usage_json, cost_usd_est,
    cache_savings_usd_est, error_code, error_message, created_at, started_at,
    ended_at, swarm_id, dispatch_id, timeout_seconds, infra_retry_count
FROM runs;

DROP TABLE runs;
ALTER TABLE runs_next RENAME TO runs;

CREATE UNIQUE INDEX IF NOT EXISTS uq_runs_one_active_per_session
    ON runs (session_id)
    WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer');

CREATE INDEX IF NOT EXISTS idx_runs_scheduler
    ON runs (status, priority DESC, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_runs_session_created
    ON runs (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runs_usage_agg
    ON runs (created_at DESC, harness_id, bot_id);

CREATE TABLE outbox_items_next (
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

INSERT INTO outbox_items_next (
    id, connector_id, peer_id, session_id, run_id, kind, idem_key,
    payload_json, status, attempts, last_error, next_retry_at,
    created_at, updated_at
)
SELECT
    id, connector_id, peer_id, session_id, run_id,
    CASE kind WHEN 'workflow' THEN 'automation' ELSE kind END,
    idem_key, payload_json, status, attempts, last_error, next_retry_at,
    created_at, updated_at
FROM outbox_items;

DROP TABLE outbox_items;
ALTER TABLE outbox_items_next RENAME TO outbox_items;

CREATE INDEX IF NOT EXISTS idx_outbox_status_retry
    ON outbox_items (status, next_retry_at);

UPDATE run_queue_items
SET trigger_kind = 'automation'
WHERE trigger_kind = 'workflow';

UPDATE change_events
SET entity = 'automation'
WHERE entity = 'workflow';

UPDATE change_events
SET entity = 'automation_run'
WHERE entity = 'workflow_run';

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

UPDATE change_events
SET entity = 'workflow_run'
WHERE entity = 'automation_run';

UPDATE change_events
SET entity = 'workflow'
WHERE entity = 'automation';

UPDATE run_queue_items
SET trigger_kind = 'workflow'
WHERE trigger_kind = 'automation';

CREATE TABLE outbox_items_prev (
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

INSERT INTO outbox_items_prev (
    id, connector_id, peer_id, session_id, run_id, kind, idem_key,
    payload_json, status, attempts, last_error, next_retry_at,
    created_at, updated_at
)
SELECT
    id, connector_id, peer_id, session_id, run_id,
    CASE kind WHEN 'automation' THEN 'workflow' ELSE kind END,
    idem_key, payload_json, status, attempts, last_error, next_retry_at,
    created_at, updated_at
FROM outbox_items;

DROP TABLE outbox_items;
ALTER TABLE outbox_items_prev RENAME TO outbox_items;

CREATE INDEX IF NOT EXISTS idx_outbox_status_retry
    ON outbox_items (status, next_retry_at);

CREATE TABLE runs_prev (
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

INSERT INTO runs_prev (
    id, session_id, bot_id, harness_id, status, trigger_kind, priority,
    harness_pid, trace_id, parent_span_id, usage_json, cost_usd_est,
    cache_savings_usd_est, error_code, error_message, created_at, started_at,
    ended_at, swarm_id, dispatch_id, timeout_seconds, infra_retry_count
)
SELECT
    id, session_id, bot_id, harness_id, status,
    CASE trigger_kind WHEN 'automation' THEN 'workflow' ELSE trigger_kind END,
    priority, harness_pid, trace_id, parent_span_id, usage_json, cost_usd_est,
    cache_savings_usd_est, error_code, error_message, created_at, started_at,
    ended_at, swarm_id, dispatch_id, timeout_seconds, infra_retry_count
FROM runs;

DROP TABLE runs;
ALTER TABLE runs_prev RENAME TO runs;

CREATE UNIQUE INDEX IF NOT EXISTS uq_runs_one_active_per_session
    ON runs (session_id)
    WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer');

CREATE INDEX IF NOT EXISTS idx_runs_scheduler
    ON runs (status, priority DESC, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_runs_session_created
    ON runs (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_runs_usage_agg
    ON runs (created_at DESC, harness_id, bot_id);

CREATE TABLE sessions_prev (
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
    parent_session_id TEXT REFERENCES sessions_prev (id) ON DELETE SET NULL,
    parent_call_id TEXT,
    forked_from_session_id TEXT REFERENCES sessions_prev (id) ON DELETE SET NULL,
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
    origin_bot_id TEXT,
    origin_workflow_id TEXT,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO sessions_prev (
    id, session_kind, bot_id, project_id, worktree_id, harness_id, harness_ref,
    harness_ref_stale, pending_harness_switch, parent_session_id, parent_call_id,
    forked_from_session_id, forked_at_node_id, fork_anchor_json, ephemeral,
    active_head_node_id, latest_seq, last_read_seq, title, pinned, muted,
    archived_at, model_override, effort_override, fast_override,
    permission_mode_override, computer_target_override, context_tokens,
    context_prev_tokens, context_window, context_breakdown_json, last_suggestion,
    last_message_preview, origin_bot_id, origin_workflow_id, revision,
    created_at, updated_at
)
SELECT
    id,
    CASE session_kind WHEN 'automation' THEN 'workflow' ELSE session_kind END,
    bot_id, project_id, worktree_id, harness_id, harness_ref,
    harness_ref_stale, pending_harness_switch, parent_session_id, parent_call_id,
    forked_from_session_id, forked_at_node_id, fork_anchor_json, ephemeral,
    active_head_node_id, latest_seq, last_read_seq, title, pinned, muted,
    archived_at, model_override, effort_override, fast_override,
    permission_mode_override, computer_target_override, context_tokens,
    context_prev_tokens, context_window, context_breakdown_json, last_suggestion,
    last_message_preview, origin_bot_id, origin_automation_id, revision,
    created_at, updated_at
FROM sessions;

DROP TABLE sessions;
ALTER TABLE sessions_prev RENAME TO sessions;

CREATE UNIQUE INDEX IF NOT EXISTS uq_sessions_bot_home
    ON sessions (bot_id)
    WHERE session_kind = 'home' AND archived_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_updated
    ON sessions (bot_id, ephemeral, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_project_wt
    ON sessions (project_id, worktree_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_sessions_fork_origin
    ON sessions (forked_from_session_id, forked_at_node_id);

CREATE INDEX IF NOT EXISTS idx_sessions_bot_origin
    ON sessions (bot_id, origin_bot_id);

CREATE TABLE workflows (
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
    last_run_at TEXT,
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

INSERT INTO workflows (
    id, name, bot_id, project_id, worktree_id, trigger_kind, schedule_expr,
    timezone, overlap_policy, precheck_cmd, precheck_timeout_s, prompt,
    delivery_policy, target_connector_id, target_peer_id, enabled, next_fire_at,
    last_run_id, last_run_at, last_status, revision, created_at, updated_at,
    event_filter_json, once, deadline_at, work_item_id
)
SELECT
    id, name, bot_id, project_id, worktree_id, trigger_kind, schedule_expr,
    timezone, overlap_policy, precheck_cmd, precheck_timeout_s, prompt,
    delivery_policy, target_connector_id, target_peer_id, enabled, next_fire_at,
    last_run_id, last_run_at, last_status, revision, created_at, updated_at,
    event_filter_json, once, deadline_at, work_item_id
FROM automations;

CREATE TABLE workflow_runs (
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
    delivery_reason TEXT,
    output_summary TEXT,
    duration_ms INTEGER,
    error_message TEXT,
    started_at TEXT NOT NULL,
    ended_at TEXT
);

INSERT INTO workflow_runs (
    id, workflow_id, session_id, run_id, trigger_source, status,
    precheck_exit, precheck_output, delivery_status, delivery_reason,
    output_summary, duration_ms, error_message, started_at, ended_at
)
SELECT
    id, automation_id, session_id, run_id, trigger_source, status,
    precheck_exit, precheck_output, delivery_status, delivery_reason,
    output_summary, duration_ms, error_message, started_at, ended_at
FROM automation_runs;

DROP INDEX IF EXISTS idx_automation_runs_session_id;
DROP INDEX IF EXISTS idx_automation_runs_automation_started;
DROP TABLE automation_runs;

DROP INDEX IF EXISTS idx_automations_next_fire;
DROP TABLE automations;

CREATE INDEX IF NOT EXISTS idx_workflows_next_fire
    ON workflows (enabled, next_fire_at)
    WHERE enabled = 1;

CREATE INDEX IF NOT EXISTS idx_wf_runs_wf_started
    ON workflow_runs (workflow_id, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_workflow_runs_session_id
    ON workflow_runs (session_id);

COMMIT;

PRAGMA foreign_keys = ON;
