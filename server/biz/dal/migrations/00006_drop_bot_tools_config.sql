-- +goose Up
-- +goose StatementBegin
ALTER TABLE bots DROP COLUMN tools_config_json;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE bots ADD COLUMN tools_config_json TEXT NOT NULL DEFAULT '{}';
-- +goose StatementEnd
