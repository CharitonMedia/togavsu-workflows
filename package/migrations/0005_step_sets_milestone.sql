-- A step can set a milestone's date when it completes (spec 12.4: a milestone's date
-- is set by hand or by a step completing). Empty means the step sets none.
-- +goose Up
ALTER TABLE steps ADD COLUMN sets_milestone_key TEXT NOT NULL DEFAULT '' CHECK (sets_milestone_key = '' OR sets_milestone_key ~ '^[a-z][a-z0-9_]*$');
ALTER TABLE applied_steps ADD COLUMN sets_milestone_key TEXT NOT NULL DEFAULT '';
-- The firm day the step's milestone was set, so a retried delivery sets it once.
ALTER TABLE applied_steps ADD COLUMN milestone_set_on DATE NULL;

-- +goose Down
ALTER TABLE applied_steps DROP COLUMN milestone_set_on;
ALTER TABLE applied_steps DROP COLUMN sets_milestone_key;
ALTER TABLE steps DROP COLUMN sets_milestone_key;
