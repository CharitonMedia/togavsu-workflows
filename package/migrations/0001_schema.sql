-- Workflow templates, versioned steps, matter applications, firm tasks and trigger runs.
-- Times are timestamptz; date-only due dates stay dates. Core records link by id with
-- ON DELETE RESTRICT; no core rows are copied.
-- +goose Up

CREATE TABLE IF NOT EXISTS templates (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  practice_area_id TEXT NULL REFERENCES core.practice_areas (id) ON DELETE RESTRICT,
  status TEXT NOT NULL CHECK (status IN ('active', 'archived')),
  created_by TEXT NOT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS template_versions (
  id TEXT PRIMARY KEY,
  template_id TEXT NOT NULL REFERENCES templates (id) ON DELETE RESTRICT,
  version_number INTEGER NOT NULL CHECK (version_number >= 1),
  created_by TEXT NOT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  created_at TIMESTAMPTZ NOT NULL,
  UNIQUE (template_id, version_number)
);

ALTER TABLE templates
  ADD COLUMN IF NOT EXISTS current_version_id TEXT NULL REFERENCES template_versions (id) ON DELETE RESTRICT;

CREATE TABLE IF NOT EXISTS milestones (
  id TEXT PRIMARY KEY,
  version_id TEXT NOT NULL REFERENCES template_versions (id) ON DELETE CASCADE,
  key TEXT NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]*$'),
  name TEXT NOT NULL,
  position INTEGER NOT NULL CHECK (position >= 0),
  UNIQUE (version_id, key)
);

CREATE TABLE IF NOT EXISTS steps (
  id TEXT PRIMARY KEY,
  version_id TEXT NOT NULL REFERENCES template_versions (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('task', 'deadline', 'calendar_event', 'document', 'message')),
  title TEXT NOT NULL,
  milestone_key TEXT NOT NULL,
  offset_days INTEGER NOT NULL,
  offset_unit TEXT NOT NULL CHECK (offset_unit IN ('business', 'calendar')),
  assignee_rule TEXT NOT NULL CHECK (assignee_rule IN ('responsible_attorney', 'paralegal', 'named_user')),
  assignee_user_id TEXT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  calendar_kind TEXT NULL CHECK (calendar_kind IS NULL OR calendar_kind IN ('court_date', 'client_meeting', 'deadline', 'block', 'other')),
  document_template_id TEXT NULL,
  message_subject TEXT NOT NULL DEFAULT '',
  message_body TEXT NOT NULL DEFAULT '',
  message_auto_send BOOLEAN NOT NULL DEFAULT false,
  message_to_role TEXT NOT NULL DEFAULT 'client',
  position INTEGER NOT NULL CHECK (position >= 0),
  CHECK (
    (assignee_rule = 'named_user' AND assignee_user_id IS NOT NULL)
    OR (assignee_rule <> 'named_user' AND assignee_user_id IS NULL)
  ),
  CHECK (
    (kind = 'calendar_event' AND calendar_kind IS NOT NULL)
    OR (kind <> 'calendar_event' AND calendar_kind IS NULL)
  ),
  CHECK (
    (kind = 'document' AND document_template_id IS NOT NULL AND document_template_id <> '')
    OR (kind <> 'document')
  )
);

ALTER TABLE steps ADD COLUMN IF NOT EXISTS message_to_role TEXT NOT NULL DEFAULT 'client';

CREATE TABLE IF NOT EXISTS triggers (
  id TEXT PRIMARY KEY,
  template_id TEXT NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
  event_action TEXT NOT NULL,
  practice_area_id TEXT NULL REFERENCES core.practice_areas (id) ON DELETE RESTRICT,
  field_path TEXT NOT NULL DEFAULT '',
  field_value TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL CHECK (mode IN ('apply_workflow', 'run_step')),
  step_id TEXT NULL REFERENCES steps (id) ON DELETE SET NULL,
  active BOOLEAN NOT NULL DEFAULT true,
  created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS applications (
  id TEXT PRIMARY KEY,
  matter_id TEXT NOT NULL REFERENCES core.matters (id) ON DELETE RESTRICT,
  template_id TEXT NOT NULL REFERENCES templates (id) ON DELETE RESTRICT,
  version_id TEXT NOT NULL REFERENCES template_versions (id) ON DELETE RESTRICT,
  applied_at TIMESTAMPTZ NOT NULL,
  applied_by TEXT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  trigger_id TEXT NULL REFERENCES triggers (id) ON DELETE SET NULL,
  source_event_id TEXT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS applications_trigger_event_once
  ON applications (trigger_id, source_event_id)
  WHERE trigger_id IS NOT NULL AND source_event_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS matter_milestones (
  id TEXT PRIMARY KEY,
  application_id TEXT NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
  milestone_key TEXT NOT NULL,
  name TEXT NOT NULL,
  occurs_on DATE NULL,
  UNIQUE (application_id, milestone_key)
);

CREATE TABLE IF NOT EXISTS applied_steps (
  id TEXT PRIMARY KEY,
  application_id TEXT NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
  template_step_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('task', 'deadline', 'calendar_event', 'document', 'message')),
  title TEXT NOT NULL,
  milestone_key TEXT NOT NULL,
  offset_days INTEGER NOT NULL,
  offset_unit TEXT NOT NULL CHECK (offset_unit IN ('business', 'calendar')),
  assignee_rule TEXT NOT NULL,
  assignee_user_id TEXT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  calendar_kind TEXT NULL,
  document_template_id TEXT NULL,
  message_subject TEXT NOT NULL DEFAULT '',
  message_body TEXT NOT NULL DEFAULT '',
  message_auto_send BOOLEAN NOT NULL DEFAULT false,
  message_to_role TEXT NOT NULL DEFAULT 'client',
  status TEXT NOT NULL CHECK (status IN ('open', 'done', 'waived', 'failed', 'skipped')),
  due_on DATE NULL,
  task_id TEXT NULL,
  deadline_id TEXT NULL,
  calendar_event_id TEXT NULL,
  document_file_id TEXT NULL,
  message_draft_id TEXT NULL,
  error_message TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL CHECK (position >= 0),
  updated_at TIMESTAMPTZ NOT NULL
);

ALTER TABLE applied_steps ADD COLUMN IF NOT EXISTS message_to_role TEXT NOT NULL DEFAULT 'client';

CREATE TABLE IF NOT EXISTS firm_tasks (
  id TEXT PRIMARY KEY,
  matter_id TEXT NOT NULL REFERENCES core.matters (id) ON DELETE RESTRICT,
  title TEXT NOT NULL,
  assignee_user_id TEXT NOT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  due_on DATE NULL,
  status TEXT NOT NULL CHECK (status IN ('open', 'done', 'waived')),
  source_step_id TEXT NULL REFERENCES applied_steps (id) ON DELETE SET NULL,
  application_id TEXT NULL REFERENCES applications (id) ON DELETE SET NULL,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  created_by TEXT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  reminded_at TIMESTAMPTZ NULL
);

ALTER TABLE firm_tasks ADD COLUMN IF NOT EXISTS reminded_at TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS firm_tasks_assignee_due ON firm_tasks (assignee_user_id, due_on);
CREATE INDEX IF NOT EXISTS firm_tasks_matter ON firm_tasks (matter_id);

CREATE TABLE IF NOT EXISTS task_comments (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES firm_tasks (id) ON DELETE CASCADE,
  author_user_id TEXT NOT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  body TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS message_drafts (
  id TEXT PRIMARY KEY,
  matter_id TEXT NOT NULL REFERENCES core.matters (id) ON DELETE RESTRICT,
  application_id TEXT NULL REFERENCES applications (id) ON DELETE SET NULL,
  source_step_id TEXT NULL REFERENCES applied_steps (id) ON DELETE SET NULL,
  assignee_user_id TEXT NOT NULL REFERENCES core.users (id) ON DELETE RESTRICT,
  to_contact_id TEXT NULL REFERENCES core.contacts (id) ON DELETE RESTRICT,
  subject TEXT NOT NULL,
  body TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('draft', 'sent', 'failed')),
  error_message TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  sent_at TIMESTAMPTZ NULL
);

ALTER TABLE message_drafts ADD COLUMN IF NOT EXISTS to_contact_id TEXT NULL REFERENCES core.contacts (id) ON DELETE RESTRICT;

CREATE TABLE IF NOT EXISTS runs (
  id TEXT PRIMARY KEY,
  trigger_id TEXT NULL REFERENCES triggers (id) ON DELETE SET NULL,
  event_id TEXT NULL,
  event_action TEXT NOT NULL DEFAULT '',
  matter_id TEXT NULL REFERENCES core.matters (id) ON DELETE RESTRICT,
  application_id TEXT NULL REFERENCES applications (id) ON DELETE SET NULL,
  result TEXT NOT NULL CHECK (result IN ('applied', 'skipped', 'failed', 'step_done')),
  error_message TEXT NOT NULL DEFAULT '',
  started_at TIMESTAMPTZ NOT NULL,
  finished_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS received_events (
  event_id TEXT PRIMARY KEY,
  action TEXT NOT NULL,
  record_id TEXT NOT NULL DEFAULT '',
  matter_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'handled' CHECK (status IN ('handled', 'failed')),
  error_message TEXT NOT NULL DEFAULT '',
  received_at TIMESTAMPTZ NOT NULL
);

ALTER TABLE received_events ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'handled';
ALTER TABLE received_events ADD COLUMN IF NOT EXISTS error_message TEXT NOT NULL DEFAULT '';

-- +goose Down
DROP TABLE IF EXISTS received_events;
DROP TABLE IF EXISTS runs;
DROP TABLE IF EXISTS message_drafts;
DROP TABLE IF EXISTS task_comments;
DROP TABLE IF EXISTS firm_tasks;
DROP TABLE IF EXISTS applied_steps;
DROP TABLE IF EXISTS matter_milestones;
DROP TABLE IF EXISTS applications;
DROP TABLE IF EXISTS triggers;
DROP TABLE IF EXISTS steps;
DROP TABLE IF EXISTS milestones;
ALTER TABLE templates DROP COLUMN IF EXISTS current_version_id;
DROP TABLE IF EXISTS template_versions;
DROP TABLE IF EXISTS templates;
