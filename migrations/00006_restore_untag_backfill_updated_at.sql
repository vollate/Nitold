-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
-- Restore archives.updated_at clobbered when an earlier 00005 run inserted
-- system ':untag' on timestamp-only archives and fired archive_labels_reconcile.
UPDATE qi.archives a
SET updated_at = prev.ts
FROM (
  SELECT a2.id,
    greatest(
      (SELECT max(al2.created_at) FROM qi.archive_labels al2
        JOIN qi.labels l2 ON l2.id = al2.label_id
        WHERE al2.archive_id = a2.id AND NOT l2.is_system),
      (SELECT max(r.published_at) FROM qi.archive_revisions r
        WHERE r.archive_id = a2.id)
    ) AS ts
  FROM qi.archives a2
  JOIN qi.archive_labels al_u ON al_u.archive_id = a2.id AND al_u.source = 'system'
  JOIN qi.labels l_u ON l_u.id = al_u.label_id AND l_u.normalized_key = ':untag'
  WHERE al_u.created_at = a2.updated_at
    AND EXISTS (
      SELECT 1 FROM qi.archive_labels al_t
      JOIN qi.labels l_t ON l_t.id = al_t.label_id
      WHERE al_t.archive_id = a2.id
        AND l_t.namespace_key IN ('timestamp','date_added')
        AND al_t.created_at < a2.updated_at
    )
) prev
WHERE a.id = prev.id
  AND prev.ts IS NOT NULL
  AND prev.ts < a.updated_at;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd
