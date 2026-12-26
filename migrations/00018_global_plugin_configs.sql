-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;

-- The existing UNIQUE NULLS NOT DISTINCT (plugin_id, library_id) permits
-- one global config per installed plugin. Retain scoped rows and their
-- dependent secrets and history without promoting any of them to global.
UPDATE qi.plugin_configs
SET enabled = false, row_version = row_version + 1, updated_at = now()
WHERE library_id IS NOT NULL AND enabled;
ALTER TABLE qi.plugin_configs ADD CONSTRAINT plugin_configs_global_only
  CHECK (library_id IS NULL OR NOT enabled);

-- Match jobs.Cancel so old batches do not hold up the import queue.
UPDATE qi.jobs j
SET cancel_requested = true, error_code = NULL, updated_at = now(),
    status = CASE WHEN j.status = 'queued' THEN 'cancelled' ELSE j.status END,
    finished_at = CASE WHEN j.status = 'queued' THEN now() ELSE j.finished_at END
FROM qi.plugin_configs c
WHERE j.kind = 'plugin.batch' AND j.status IN ('queued', 'running')
  AND c.library_id IS NOT NULL AND j.payload->>'config_id' = c.id::text;

RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
-- Never resume retired automations or replay cancelled work on rollback.
ALTER TABLE qi.plugin_configs DROP CONSTRAINT plugin_configs_global_only;
RESET ROLE;
-- +goose StatementEnd
