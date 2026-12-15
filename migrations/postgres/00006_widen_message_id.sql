-- +goose Up
-- update_logs.message_id is a 64-bit message identifier.

ALTER TABLE update_logs ALTER COLUMN message_id TYPE BIGINT;

-- +goose Down
ALTER TABLE update_logs ALTER COLUMN message_id TYPE INTEGER;
