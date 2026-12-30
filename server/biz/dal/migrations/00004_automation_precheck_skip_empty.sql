-- +goose Up
ALTER TABLE automations ADD COLUMN skip_on_empty_stdout INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE automations DROP COLUMN skip_on_empty_stdout;
