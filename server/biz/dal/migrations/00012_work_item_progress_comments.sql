-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE work_item_comments_new (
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
    reply_to_comment_id TEXT,
    reply_to_question TEXT,
    source_session_id TEXT,
    source_node_id TEXT,
    source_run_id TEXT,
    progress_json TEXT
);

INSERT INTO work_item_comments_new (
    id, item_id, author_kind, author_bot_id, body, attachments_json, created_at,
    kind, ask_json, reply_to_comment_id, reply_to_question,
    source_session_id, source_node_id, source_run_id, progress_json
)
SELECT
    id, item_id, author_kind, author_bot_id, body, attachments_json, created_at,
    kind, ask_json, reply_to_comment_id, reply_to_question,
    source_session_id, source_node_id, source_run_id, NULL
FROM work_item_comments;

DROP TABLE work_item_comments;
ALTER TABLE work_item_comments_new RENAME TO work_item_comments;

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_created
    ON work_item_comments (item_id, created_at ASC, id ASC);

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_kind
    ON work_item_comments (item_id, kind, created_at DESC, id DESC);

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;

BEGIN IMMEDIATE;

CREATE TABLE work_item_comments_old (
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
            kind IN ('comment', 'ask', 'answer', 'status_change')
        ),
    ask_json TEXT,
    reply_to_comment_id TEXT,
    reply_to_question TEXT,
    source_session_id TEXT,
    source_node_id TEXT,
    source_run_id TEXT
);

INSERT INTO work_item_comments_old (
    id, item_id, author_kind, author_bot_id, body, attachments_json, created_at,
    kind, ask_json, reply_to_comment_id, reply_to_question,
    source_session_id, source_node_id, source_run_id
)
SELECT
    id, item_id, author_kind, author_bot_id, body, attachments_json, created_at,
    CASE WHEN kind = 'progress' THEN 'comment' ELSE kind END,
    ask_json, reply_to_comment_id, reply_to_question,
    source_session_id, source_node_id, source_run_id
FROM work_item_comments;

DROP TABLE work_item_comments;
ALTER TABLE work_item_comments_old RENAME TO work_item_comments;

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_created
    ON work_item_comments (item_id, created_at ASC, id ASC);

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_kind
    ON work_item_comments (item_id, kind, created_at DESC, id DESC);

COMMIT;

PRAGMA foreign_keys = ON;
