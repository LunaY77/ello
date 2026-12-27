-- +goose Up
-- Derived SQLite FTS5 search indexes, bot memory generation counters, and tidy lease columns.

-- +goose StatementBegin
ALTER TABLE bots ADD COLUMN memory_generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE bots ADD COLUMN memory_tidy_lease_until TEXT;
ALTER TABLE bots ADD COLUMN memory_tidy_lease_owner TEXT;

CREATE TABLE IF NOT EXISTS memory_index_meta (
    doc_key TEXT PRIMARY KEY NOT NULL,
    scope_kind TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    status TEXT NOT NULL,
    source_trust TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    l0_summary TEXT NOT NULL,
    l1_outline TEXT NOT NULL,
    code_refs_json TEXT NOT NULL DEFAULT '[]',
    indexed_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_memory_index_meta_scope_status
    ON memory_index_meta (scope_kind, scope_id, status);

CREATE TABLE IF NOT EXISTS memory_chunks (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    doc_key TEXT NOT NULL,
    scope_kind TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    status TEXT NOT NULL,
    chunk_index INTEGER NOT NULL,
    heading TEXT NOT NULL DEFAULT '',
    raw_text TEXT NOT NULL,
    search_tokens TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_memory_chunks_doc_key
    ON memory_chunks (doc_key);

CREATE INDEX IF NOT EXISTS idx_memory_chunks_scope_status
    ON memory_chunks (scope_kind, scope_id, status);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_chunks_fts USING fts5(
    heading,
    search_tokens,
    content='memory_chunks',
    content_rowid='id',
    tokenize="unicode61 tokenchars '_-=#'"
);

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ai AFTER INSERT ON memory_chunks BEGIN
    INSERT INTO memory_chunks_fts(rowid, heading, search_tokens)
    VALUES (new.id, new.heading, new.search_tokens);
END;

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ad AFTER DELETE ON memory_chunks BEGIN
    INSERT INTO memory_chunks_fts(memory_chunks_fts, rowid, heading, search_tokens)
    VALUES ('delete', old.id, old.heading, old.search_tokens);
END;

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_au AFTER UPDATE ON memory_chunks BEGIN
    INSERT INTO memory_chunks_fts(memory_chunks_fts, rowid, heading, search_tokens)
    VALUES ('delete', old.id, old.heading, old.search_tokens);
    INSERT INTO memory_chunks_fts(rowid, heading, search_tokens)
    VALUES (new.id, new.heading, new.search_tokens);
END;

CREATE TABLE IF NOT EXISTS session_chunks (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    session_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    session_kind TEXT NOT NULL,
    is_automation INTEGER NOT NULL DEFAULT 0,
    node_seq INTEGER NOT NULL,
    role TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    raw_text TEXT NOT NULL,
    search_tokens TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_session_chunks_bot_automation
    ON session_chunks (bot_id, is_automation);

CREATE INDEX IF NOT EXISTS idx_session_chunks_session_seq
    ON session_chunks (session_id, node_seq);

CREATE VIRTUAL TABLE IF NOT EXISTS session_chunks_fts USING fts5(
    search_tokens,
    content='session_chunks',
    content_rowid='id',
    tokenize="unicode61 tokenchars '_-=#'"
);

CREATE TRIGGER IF NOT EXISTS trg_session_chunks_ai AFTER INSERT ON session_chunks BEGIN
    INSERT INTO session_chunks_fts(rowid, search_tokens)
    VALUES (new.id, new.search_tokens);
END;

CREATE TRIGGER IF NOT EXISTS trg_session_chunks_ad AFTER DELETE ON session_chunks BEGIN
    INSERT INTO session_chunks_fts(session_chunks_fts, rowid, search_tokens)
    VALUES ('delete', old.id, old.search_tokens);
END;

CREATE TRIGGER IF NOT EXISTS trg_session_chunks_au AFTER UPDATE ON session_chunks BEGIN
    INSERT INTO session_chunks_fts(session_chunks_fts, rowid, search_tokens)
    VALUES ('delete', old.id, old.search_tokens);
    INSERT INTO session_chunks_fts(rowid, search_tokens)
    VALUES (new.id, new.search_tokens);
END;

CREATE TABLE IF NOT EXISTS memory_embeddings (
    chunk_id INTEGER PRIMARY KEY NOT NULL,
    model_id TEXT NOT NULL,
    embed_fingerprint TEXT NOT NULL,
    dim INTEGER NOT NULL,
    vector_blob BLOB NOT NULL,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS memory_embeddings;
DROP TRIGGER IF EXISTS trg_session_chunks_au;
DROP TRIGGER IF EXISTS trg_session_chunks_ad;
DROP TRIGGER IF EXISTS trg_session_chunks_ai;
DROP TABLE IF EXISTS session_chunks_fts;
DROP TABLE IF EXISTS session_chunks;
DROP TRIGGER IF EXISTS trg_memory_chunks_au;
DROP TRIGGER IF EXISTS trg_memory_chunks_ad;
DROP TRIGGER IF EXISTS trg_memory_chunks_ai;
DROP TABLE IF EXISTS memory_chunks_fts;
DROP TABLE IF EXISTS memory_chunks;
DROP TABLE IF EXISTS memory_index_meta;
ALTER TABLE bots DROP COLUMN memory_tidy_lease_owner;
ALTER TABLE bots DROP COLUMN memory_tidy_lease_until;
ALTER TABLE bots DROP COLUMN memory_generation;
-- +goose StatementEnd
