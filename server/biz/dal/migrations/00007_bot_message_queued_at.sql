-- +goose Up
ALTER TABLE bot_messages ADD COLUMN queued_at TEXT;

-- +goose Down
ALTER TABLE bot_messages DROP COLUMN queued_at;
