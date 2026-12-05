-- Durable event attempts, retry request snapshots and message recipient validation.
-- +goose Up
ALTER TABLE received_events ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0);
ALTER TABLE received_events DROP CONSTRAINT IF EXISTS received_events_status_check;
ALTER TABLE received_events ADD CONSTRAINT received_events_status_check CHECK (status IN ('unresolved', 'handled', 'failed'));
ALTER TABLE received_events ALTER COLUMN status SET DEFAULT 'unresolved';
ALTER TABLE runs DROP CONSTRAINT runs_result_check;
ALTER TABLE runs ADD CONSTRAINT runs_result_check CHECK (result IN ('applied', 'skipped', 'failed', 'step_done', 'unresolved'));
ALTER TABLE applied_steps ADD COLUMN core_request_body JSONB NULL;
ALTER TABLE steps ADD CONSTRAINT steps_message_to_role_check CHECK (message_to_role IN ('client', 'opposing party', 'other'));
ALTER TABLE applied_steps ADD CONSTRAINT applied_steps_message_to_role_check CHECK (message_to_role IN ('client', 'opposing party', 'other'));

-- +goose Down
-- A rollback with unresolved rows is refused by the restored constraints; resolve
-- those rows first. Goose rolls the migration back atomically on that refusal.
ALTER TABLE received_events DROP CONSTRAINT IF EXISTS received_events_status_check;
ALTER TABLE received_events ADD CONSTRAINT received_events_status_check CHECK (status IN ('handled', 'failed'));
ALTER TABLE received_events ALTER COLUMN status SET DEFAULT 'handled';
ALTER TABLE received_events DROP COLUMN attempts;
ALTER TABLE runs DROP CONSTRAINT runs_result_check;
ALTER TABLE runs ADD CONSTRAINT runs_result_check CHECK (result IN ('applied', 'skipped', 'failed', 'step_done'));
ALTER TABLE applied_steps DROP COLUMN core_request_body;
ALTER TABLE steps DROP CONSTRAINT steps_message_to_role_check;
ALTER TABLE applied_steps DROP CONSTRAINT applied_steps_message_to_role_check;
