-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE inbox_items_new (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL
        CONSTRAINT ck_inbox_items_kind CHECK (
            kind IN (
                'cmd', 'choice', 'fail', 'memory_candidate',
                'browser_handoff', 'browser_write', 'computer_foreground',
                'soul_edit', 'bot_offer'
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

CREATE INDEX IF NOT EXISTS idx_inbox_session_kind_state
    ON inbox_items (session_id, kind, state);

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

UPDATE work_item_links
SET inbox_item_id = NULL
WHERE inbox_item_id IN (
    SELECT id FROM inbox_items WHERE kind = 'bot_offer'
);

CREATE TABLE inbox_items_old (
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

INSERT INTO inbox_items_old (
    id, kind, state, bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
)
SELECT
    id,
    kind,
    CASE state
        WHEN 'approved' THEN 'resolved'
        WHEN 'cancelled' THEN 'ignored'
        WHEN 'superseded' THEN 'ignored'
        ELSE state
    END,
    bot_id, session_id, run_id, call_id,
    title, summary, payload_json, args_hash, resolution_json,
    decided_via, expires_at, revision, created_at, resolved_at
FROM inbox_items
WHERE kind <> 'bot_offer';

DROP TABLE inbox_items;
ALTER TABLE inbox_items_old RENAME TO inbox_items;

CREATE INDEX IF NOT EXISTS idx_inbox_state_created
    ON inbox_items (state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_session_call
    ON inbox_items (session_id, call_id)
    WHERE call_id IS NOT NULL;

COMMIT;

PRAGMA foreign_keys = ON;
