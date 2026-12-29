-- Whether each Matter updated or Deadline marked done trigger already matches a record,
-- so it fires when the record starts to match and not again on every later save. subject_id
-- is the matter or the deadline; like received_events.record_id it is no link, so it never
-- holds a core record back from deletion. record_version is the record's own updated_at, so
-- a slow delivery never puts back an older answer.
-- +goose Up
CREATE TABLE trigger_matches (
  trigger_id TEXT NOT NULL REFERENCES triggers (id) ON DELETE CASCADE,
  subject_id TEXT NOT NULL,
  matching BOOLEAN NOT NULL,
  event_id TEXT NOT NULL,
  record_version TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (trigger_id, subject_id)
);

-- +goose Down
DROP TABLE trigger_matches;
