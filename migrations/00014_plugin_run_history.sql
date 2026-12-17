-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
CREATE INDEX plugin_runs_job_idx ON qi.plugin_runs (job_id, started_at DESC, id);
CREATE INDEX job_events_plugin_log_idx ON qi.job_events (job_id, (payload->>'run_id'), seq) WHERE event_type='plugin.log';
ALTER TABLE qi.plugin_runs ADD COLUMN changed boolean;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.plugin_runs DROP COLUMN changed;
DROP INDEX qi.job_events_plugin_log_idx;
DROP INDEX qi.plugin_runs_job_idx;
RESET ROLE;
-- +goose StatementEnd
