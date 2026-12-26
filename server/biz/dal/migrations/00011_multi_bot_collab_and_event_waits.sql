-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE bot_messages_new (
    id TEXT PRIMARY KEY NOT NULL,
    swarm_id TEXT,
    from_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    from_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    to_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    to_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    thread_id TEXT,
    reply_to_msg_id TEXT REFERENCES bot_messages_new (id) ON DELETE SET NULL,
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
    expires_at TEXT,
    queued_at TEXT
);

INSERT INTO bot_messages_new (
    id, swarm_id, from_session_id, from_bot_id, to_session_id, to_bot_id,
    thread_id, reply_to_msg_id, kind, payload_json, status, dispatch_id,
    traceparent, tracestate, created_at, delivered_at, consumed_at,
    hop_count, dedupe_key, awaits_answer, expires_at, queued_at
)
SELECT
    id, NULLIF(swarm_id, ''), from_session_id, from_bot_id, to_session_id, to_bot_id,
    thread_id, reply_to_msg_id, kind, payload_json, status, dispatch_id,
    traceparent, tracestate, created_at, delivered_at, consumed_at,
    hop_count, dedupe_key, awaits_answer, expires_at, queued_at
FROM bot_messages;

DROP TABLE bot_messages;
ALTER TABLE bot_messages_new RENAME TO bot_messages;

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_session_status
    ON bot_messages (to_session_id, status, created_at ASC)
    WHERE to_session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_to_bot_status
    ON bot_messages (to_bot_id, status, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_bot_messages_swarm_created
    ON bot_messages (swarm_id, created_at DESC)
    WHERE swarm_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_thread
    ON bot_messages (thread_id, created_at ASC)
    WHERE thread_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bot_messages_reply_to
    ON bot_messages (reply_to_msg_id)
    WHERE reply_to_msg_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS event_waits (
    id TEXT PRIMARY KEY NOT NULL,
    target_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    target_session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    work_item_id TEXT REFERENCES work_items (id) ON DELETE SET NULL,
    wait_kind TEXT NOT NULL
        CONSTRAINT ck_event_waits_kind CHECK (
            wait_kind IN (
                'delegate_settled', 'mail_reply', 'approval_resolved',
                'timer', 'external_event'
            )
        ),
    match_ref_id TEXT NOT NULL DEFAULT '',
    deadline_at TEXT,
    prompt_note TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'active'
        CONSTRAINT ck_event_waits_state CHECK (
            state IN ('active', 'resolved_by_event', 'timed_out', 'cancelled')
        ),
    outcome_json TEXT,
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
    ON event_waits (target_session_id, state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_event_waits_work_item
    ON event_waits (work_item_id)
    WHERE work_item_id IS NOT NULL;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

DROP INDEX IF EXISTS idx_event_waits_work_item;
DROP INDEX IF EXISTS idx_event_waits_target_session;
DROP INDEX IF EXISTS idx_event_waits_active_match;
DROP INDEX IF EXISTS idx_event_waits_active_deadline;
DROP TABLE IF EXISTS event_waits;

CREATE TABLE bot_messages_old (
    id TEXT PRIMARY KEY NOT NULL,
    swarm_id TEXT NOT NULL,
    from_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    from_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    to_session_id TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    to_bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE RESTRICT,
    thread_id TEXT,
    reply_to_msg_id TEXT REFERENCES bot_messages_old (id) ON DELETE SET NULL,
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
    expires_at TEXT,
    queued_at TEXT
);

INSERT INTO bot_messages_old (
    id, swarm_id, from_session_id, from_bot_id, to_session_id, to_bot_id,
    thread_id, reply_to_msg_id, kind, payload_json, status, dispatch_id,
    traceparent, tracestate, created_at, delivered_at, consumed_at,
    hop_count, dedupe_key, awaits_answer, expires_at, queued_at
)
SELECT
    id, COALESCE(swarm_id, ''), from_session_id, from_bot_id, to_session_id, to_bot_id,
    thread_id, reply_to_msg_id, kind, payload_json, status, dispatch_id,
    traceparent, tracestate, created_at, delivered_at, consumed_at,
    hop_count, dedupe_key, awaits_answer, expires_at, queued_at
FROM bot_messages;

DROP TABLE bot_messages;
ALTER TABLE bot_messages_old RENAME TO bot_messages;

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

COMMIT;

PRAGMA foreign_keys = ON;
