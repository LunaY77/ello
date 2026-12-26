-- +goose Up
ALTER TABLE automation_runs ADD COLUMN error_code TEXT;

-- +goose Down
ALTER TABLE automation_runs DROP COLUMN error_code;
