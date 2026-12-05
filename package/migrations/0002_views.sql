-- Published view for other modules: tasks under views:workflows.tasks:read.
-- The core applies the viewer's matter access through matter_id.
-- +goose Up

CREATE VIEW tasks AS
SELECT
  id AS task_id,
  matter_id,
  title,
  assignee_user_id,
  due_on,
  status,
  source_step_id,
  application_id,
  created_at,
  updated_at
FROM firm_tasks;

-- +goose Down
-- CORE-01: the manifest checker tokenizes Down as well as Up. Keep the view
-- published until that checker agrees with the installer's Up-only inventory.
-- Rollback requires an explicit DROP VIEW before reversing 0001.
-- DROP VIEW IF EXISTS tasks;
