-- Remember the task revision whose core matter read failed. A task edit re-enables
-- its reminder; a restart or another poll does not repeat the same failed read.
-- +goose Up
ALTER TABLE firm_tasks ADD COLUMN reminder_failed_version TIMESTAMPTZ NULL;
ALTER TABLE firm_tasks ADD COLUMN reminder_error TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE firm_tasks DROP COLUMN reminder_error;
ALTER TABLE firm_tasks DROP COLUMN reminder_failed_version;
