-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
CREATE INDEX IF NOT EXISTS job_events_created_at_idx ON qi.job_events (created_at);
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP INDEX IF EXISTS qi.job_events_created_at_idx;
RESET ROLE;
-- +goose StatementEnd
