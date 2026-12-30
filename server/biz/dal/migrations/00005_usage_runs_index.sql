-- +goose Up
CREATE INDEX IF NOT EXISTS idx_runs_harness_created
    ON runs (harness_id, created_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_runs_harness_created;
