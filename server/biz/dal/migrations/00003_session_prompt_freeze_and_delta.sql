-- +goose Up
ALTER TABLE sessions ADD COLUMN frozen_prompt_text TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN frozen_prompt_meta_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE sessions ADD COLUMN last_synced_context_meta_json TEXT NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE sessions DROP COLUMN last_synced_context_meta_json;
ALTER TABLE sessions DROP COLUMN frozen_prompt_meta_json;
ALTER TABLE sessions DROP COLUMN frozen_prompt_text;
