-- The values Documents asked for on a document step's last refusal (the contract's
-- "missing" list). Null when it asked for none. The typed values are never stored.
-- +goose Up
ALTER TABLE applied_steps ADD COLUMN document_missing JSONB;

-- +goose Down
ALTER TABLE applied_steps DROP COLUMN document_missing;
