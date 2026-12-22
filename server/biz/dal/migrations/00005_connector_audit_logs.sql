-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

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

CREATE TABLE inbox_items_new (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_inbox_items_kind CHECK (
            kind IN (
                'cmd', 'choice', 'fail', 'memory_candidate',
                'browser_handoff', 'browser_write', 'computer_foreground',
                'soul_edit'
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

INSERT INTO inbox_items_new (
    id, kind, state, bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
)
SELECT
    id, kind, state, bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
FROM inbox_items;

DROP TABLE inbox_items;
ALTER TABLE inbox_items_new RENAME TO inbox_items;

CREATE INDEX IF NOT EXISTS idx_inbox_state_created
    ON inbox_items (state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_session_call
    ON inbox_items (session_id, call_id)
    WHERE call_id IS NOT NULL;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE inbox_items_old (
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

INSERT INTO inbox_items_old (
    id, kind, state, bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
)
SELECT
    id, kind, state, bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
FROM inbox_items
WHERE kind <> 'soul_edit';

DROP TABLE inbox_items;
ALTER TABLE inbox_items_old RENAME TO inbox_items;

CREATE INDEX IF NOT EXISTS idx_inbox_state_created
    ON inbox_items (state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_session_call
    ON inbox_items (session_id, call_id)
    WHERE call_id IS NOT NULL;

DROP INDEX IF EXISTS idx_connector_audit_logs_connector;
DROP INDEX IF EXISTS idx_connector_audit_logs_kind_outcome;
DROP INDEX IF EXISTS idx_connector_audit_logs_bot_created;
DROP INDEX IF EXISTS idx_connector_audit_logs_created;
DROP TABLE IF EXISTS connector_audit_logs;

COMMIT;

PRAGMA foreign_keys = ON;
