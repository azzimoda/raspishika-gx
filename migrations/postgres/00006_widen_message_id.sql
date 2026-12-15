-- +goose Up
-- SQLite stores message_id as a 64-bit integer and the Go model uses int;
-- widen the PostgreSQL column from INTEGER to BIGINT to match. VK message
-- ids share the same table and must not overflow int32.

ALTER TABLE update_logs ALTER COLUMN message_id TYPE BIGINT;

-- +goose Down
ALTER TABLE update_logs ALTER COLUMN message_id TYPE INTEGER;
