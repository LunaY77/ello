-- +goose Up
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_page_annotations_session;
DROP TABLE IF EXISTS page_annotations;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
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
-- +goose StatementEnd
