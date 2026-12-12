-- +goose Up
SET LOCAL ROLE migrator;
-- Existing locations must pass the new probe before using the stat shortcut.
-- Keep size/mtime intact: dimension probes and legacy imports also verify them.
ALTER TABLE qi.archive_locations ADD COLUMN container_probed boolean NOT NULL DEFAULT false;
RESET ROLE;

-- +goose Down
SET LOCAL ROLE migrator;
ALTER TABLE qi.archive_locations DROP COLUMN container_probed;
RESET ROLE;
