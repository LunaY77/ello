-- +goose Up
ALTER TABLE event_waits ADD COLUMN traceparent TEXT NOT NULL DEFAULT '';
ALTER TABLE event_waits ADD COLUMN tracestate TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE event_waits DROP COLUMN tracestate;
ALTER TABLE event_waits DROP COLUMN traceparent;
