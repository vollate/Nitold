-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.archives ADD COLUMN is_untagged boolean NOT NULL DEFAULT true;

-- The default already covers empty and date-only archives. Leave updated_at,
-- metadata versions and the existing Gate associations untouched.
UPDATE qi.archives a SET is_untagged = false
WHERE EXISTS (
  SELECT 1 FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id
  WHERE al.archive_id = a.id AND NOT l.is_system
    AND l.namespace_key NOT IN ('timestamp', 'date_added')
);
CREATE INDEX archives_untagged_idx ON qi.archives (library_id, id) WHERE is_untagged;

CREATE OR REPLACE FUNCTION qi.reconcile_archive_untag(p_archive uuid) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE
  untag_id bigint;
  untagged boolean;
BEGIN
  -- Serialize concurrent edits before reading the archive's final label set.
  PERFORM FROM qi.archives WHERE id = p_archive FOR NO KEY UPDATE;
  IF NOT FOUND THEN RETURN; END IF;
  SELECT NOT EXISTS (
    SELECT 1 FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id
    WHERE al.archive_id = p_archive AND NOT l.is_system
      AND l.namespace_key NOT IN ('timestamp', 'date_added')
  ) INTO untagged;
  UPDATE qi.archives SET is_untagged = untagged
    WHERE id = p_archive AND is_untagged <> untagged;

  -- Existing label and namespace Gates still evaluate this internal association.
  SELECT id INTO STRICT untag_id FROM qi.labels WHERE normalized_key = ':untag';
  IF untagged THEN
    INSERT INTO qi.archive_labels (archive_id, label_id, source)
    VALUES (p_archive, untag_id, 'system') ON CONFLICT DO NOTHING;
  ELSE
    DELETE FROM qi.archive_labels WHERE archive_id = p_archive AND label_id = untag_id;
  END IF;
END $$;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
CREATE OR REPLACE FUNCTION qi.reconcile_archive_untag(p_archive uuid) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE untag_id bigint;
BEGIN
  IF NOT EXISTS (SELECT FROM qi.archives WHERE id = p_archive) THEN RETURN; END IF;
  SELECT id INTO STRICT untag_id FROM qi.labels WHERE normalized_key = ':untag';
  IF EXISTS (SELECT FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id
    WHERE al.archive_id = p_archive AND NOT l.is_system AND l.namespace_key NOT IN ('timestamp','date_added')) THEN
    DELETE FROM qi.archive_labels WHERE archive_id = p_archive AND label_id = untag_id;
  ELSE
    INSERT INTO qi.archive_labels(archive_id,label_id,source) VALUES(p_archive,untag_id,'system') ON CONFLICT DO NOTHING;
  END IF;
END $$;
DROP INDEX qi.archives_untagged_idx;
ALTER TABLE qi.archives DROP COLUMN is_untagged;
RESET ROLE;
-- +goose StatementEnd
