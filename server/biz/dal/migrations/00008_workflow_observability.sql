-- +goose Up
ALTER TABLE workflows ADD COLUMN last_run_at TEXT;
ALTER TABLE workflow_runs ADD COLUMN delivery_reason TEXT;
ALTER TABLE workflow_runs ADD COLUMN output_summary TEXT;

-- +goose Down
ALTER TABLE workflow_runs DROP COLUMN output_summary;
ALTER TABLE workflow_runs DROP COLUMN delivery_reason;
ALTER TABLE workflows DROP COLUMN last_run_at;
