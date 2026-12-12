-- +goose Up
SET LOCAL ROLE migrator;
-- A v10 scan may have published only the UTF-8, forward-slash, non-alias
-- subset of a book. Recheck manifests once even if size and mtime match.
UPDATE qi.archive_locations SET container_probed = false WHERE container_probed;
RESET ROLE;

-- +goose Down
-- Rechecking a manifest is safe; do not mark unverified locations as probed.
SELECT 1;
