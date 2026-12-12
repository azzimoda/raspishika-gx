-- +goose Up
-- Убирает ошибочно добавленные в 00007 флаги *_disabled. Отключение рассылок
-- при недоступном получателе уже выражается основными полями:
-- daily_sending_time = NULL, pair_sending = FALSE, update_notification = FALSE.
ALTER TABLE chats DROP COLUMN daily_disabled;
ALTER TABLE chats DROP COLUMN pair_disabled;
ALTER TABLE chats DROP COLUMN change_disabled;

-- +goose Down
ALTER TABLE chats ADD COLUMN daily_disabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE chats ADD COLUMN pair_disabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE chats ADD COLUMN change_disabled BOOLEAN NOT NULL DEFAULT FALSE;
