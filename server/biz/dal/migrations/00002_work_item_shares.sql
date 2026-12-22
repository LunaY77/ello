-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS work_item_shares (
    item_id TEXT NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    access_level TEXT NOT NULL DEFAULT 'read'
        CONSTRAINT ck_work_item_shares_access_level CHECK (access_level IN ('read', 'write')),
    granted_by_bot_id TEXT REFERENCES bots (id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (item_id, bot_id)
);

CREATE INDEX IF NOT EXISTS idx_work_item_shares_bot_item
    ON work_item_shares (bot_id, item_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS work_item_shares;
-- +goose StatementEnd
