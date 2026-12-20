-- +goose Up
-- +goose StatementBegin
ALTER TABLE work_item_comments
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'comment'
        CONSTRAINT ck_work_item_comments_kind CHECK (
            kind IN ('comment', 'ask', 'answer', 'status_change')
        );

ALTER TABLE work_item_comments
    ADD COLUMN ask_json TEXT;

ALTER TABLE work_item_comments
    ADD COLUMN reply_to_comment_id TEXT;

ALTER TABLE work_item_comments
    ADD COLUMN reply_to_question TEXT;

CREATE INDEX IF NOT EXISTS idx_work_item_comments_item_kind
    ON work_item_comments (item_id, kind, created_at DESC, id DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_work_item_comments_item_kind;

ALTER TABLE work_item_comments DROP COLUMN reply_to_question;
ALTER TABLE work_item_comments DROP COLUMN reply_to_comment_id;
ALTER TABLE work_item_comments DROP COLUMN ask_json;
ALTER TABLE work_item_comments DROP COLUMN kind;
-- +goose StatementEnd
