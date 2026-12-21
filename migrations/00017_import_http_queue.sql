-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
CREATE INDEX jobs_import_group_idx ON qi.jobs ((payload->>'import_group'))
  WHERE kind='plugin.batch' AND payload ? 'import_group' AND status IN ('queued','running');
CREATE INDEX jobs_import_http_idx ON qi.jobs ((payload->>'auto_http_plugin'), (coalesce(finished_at, 'infinity')), created_at, id)
  WHERE kind='plugin.batch' AND payload ? 'auto_http_plugin';
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP INDEX qi.jobs_import_http_idx;
DROP INDEX qi.jobs_import_group_idx;
RESET ROLE;
-- +goose StatementEnd
