-- +goose Up
-- +goose StatementBegin
ALTER TABLE work_items ADD COLUMN source_session_id TEXT;
ALTER TABLE work_items ADD COLUMN source_node_id TEXT;

ALTER TABLE work_item_comments ADD COLUMN source_session_id TEXT;
ALTER TABLE work_item_comments ADD COLUMN source_node_id TEXT;
ALTER TABLE work_item_comments ADD COLUMN source_run_id TEXT;

ALTER TABLE sessions ADD COLUMN last_message_preview TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN origin_bot_id TEXT;
ALTER TABLE sessions ADD COLUMN origin_workflow_id TEXT;

CREATE INDEX IF NOT EXISTS idx_sessions_bot_origin
    ON sessions (bot_id, origin_bot_id);

CREATE INDEX IF NOT EXISTS idx_workflow_runs_session_id
    ON workflow_runs (session_id);

UPDATE sessions
SET origin_bot_id = COALESCE(
    (SELECT p.bot_id FROM sessions AS p WHERE p.id = sessions.parent_session_id),
    (SELECT f.bot_id FROM sessions AS f WHERE f.id = sessions.forked_from_session_id)
)
WHERE origin_bot_id IS NULL
  AND (parent_session_id IS NOT NULL OR forked_from_session_id IS NOT NULL);

UPDATE sessions
SET origin_workflow_id = (
    SELECT wr.workflow_id
    FROM workflow_runs AS wr
    WHERE wr.session_id = sessions.id
    ORDER BY wr.started_at ASC, wr.id ASC
    LIMIT 1
)
WHERE origin_workflow_id IS NULL
  AND EXISTS (
      SELECT 1 FROM workflow_runs AS wr WHERE wr.session_id = sessions.id
  );
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_workflow_runs_session_id;
DROP INDEX IF EXISTS idx_sessions_bot_origin;

ALTER TABLE sessions DROP COLUMN origin_workflow_id;
ALTER TABLE sessions DROP COLUMN origin_bot_id;
ALTER TABLE sessions DROP COLUMN last_message_preview;

ALTER TABLE work_item_comments DROP COLUMN source_run_id;
ALTER TABLE work_item_comments DROP COLUMN source_node_id;
ALTER TABLE work_item_comments DROP COLUMN source_session_id;

ALTER TABLE work_items DROP COLUMN source_node_id;
ALTER TABLE work_items DROP COLUMN source_session_id;
-- +goose StatementEnd
