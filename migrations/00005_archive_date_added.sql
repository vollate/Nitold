-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.libraries ADD COLUMN auto_timestamp_new_archives boolean NOT NULL DEFAULT false;

-- Limit seconds to JSON/RFC 3339 representable years. Check the digits before
-- casting, so malformed tags (including very large integers) never abort a write.
CREATE FUNCTION qi.unix_tag_time(raw text) RETURNS timestamptz
  LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog AS $$
  SELECT CASE WHEN raw ~ '^[0-9]{13}$' AND n <> '' THEN to_timestamp(n::bigint / 1000.0)
              WHEN n ~ '^[1-9][0-9]{0,11}$' THEN
                CASE WHEN n::bigint <= 253402300799 THEN to_timestamp(n::bigint) END
         END FROM (SELECT ltrim(raw, '0') AS n) s
$$;

CREATE FUNCTION qi.refresh_archive_date(p_archive uuid) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE chosen timestamptz;
BEGIN
  -- Serialize tag and location changes, then read a fresh snapshot.
  PERFORM FROM qi.archives WHERE id = p_archive FOR NO KEY UPDATE;
  IF NOT FOUND THEN RETURN; END IF;
  SELECT coalesce((
    SELECT qi.unix_tag_time(l.name_key) FROM qi.archive_labels al
    JOIN qi.labels l ON l.id = al.label_id
    WHERE al.archive_id = p_archive AND l.namespace_key IN ('timestamp','date_added')
      AND qi.unix_tag_time(l.name_key) IS NOT NULL
    ORDER BY (l.namespace_key = 'timestamp') DESC, qi.unix_tag_time(l.name_key) LIMIT 1
  ), (
    SELECT to_timestamp(x.source_mtime_ns / 1000000000)
         + (x.source_mtime_ns % 1000000000 / 1000) * interval '1 microsecond' FROM qi.archive_locations x
    WHERE x.archive_id = p_archive AND x.source_mtime_ns IS NOT NULL
    ORDER BY x.is_primary DESC, x.available DESC, x.id LIMIT 1
  )) INTO chosen;
  UPDATE qi.archives SET created_at = chosen
    WHERE id = p_archive AND chosen IS NOT NULL AND created_at <> chosen;
END $$;

CREATE FUNCTION qi.archive_date_changed() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE deleting_lib text;
BEGIN
  IF TG_OP = 'DELETE' THEN
    deleting_lib := nullif(current_setting('qi.deleting_library_id', true), '');
    -- delete_library marks the library's archives deleted before removing
    -- locations; the parents no longer exist at the archive_labels cascade.
    -- A custom GUC alone (also writable by qi_app) must not skip live rows.
    IF deleting_lib IS NOT NULL AND NOT EXISTS (SELECT FROM qi.archives a
      WHERE a.id = OLD.archive_id AND (a.status <> 'deleted' OR a.library_id::text <> deleting_lib)) THEN
      RETURN NULL;
    END IF;
  END IF;
  IF TG_TABLE_NAME = 'archive_labels' AND TG_OP <> 'DELETE' THEN
    -- Skip ordinary tag additions. On a cascading deletion the old dictionary
    -- row can already be gone, so do not rely on looking it up by ID.
    IF NOT EXISTS (SELECT FROM qi.labels WHERE namespace_key IN ('timestamp','date_added')
      AND id IN (OLD.label_id, NEW.label_id)) THEN RETURN NULL; END IF;
  END IF;
  IF TG_OP <> 'INSERT' AND OLD.archive_id IS DISTINCT FROM NEW.archive_id THEN
    PERFORM qi.refresh_archive_date(OLD.archive_id);
  END IF;
  IF TG_OP <> 'DELETE' THEN PERFORM qi.refresh_archive_date(NEW.archive_id); END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER archive_date_location AFTER INSERT OR UPDATE OF source_mtime_ns,is_primary,available,archive_id OR DELETE
  ON qi.archive_locations FOR EACH ROW EXECUTE FUNCTION qi.archive_date_changed();
CREATE TRIGGER archive_date_label AFTER INSERT OR UPDATE OF label_id,archive_id OR DELETE
  ON qi.archive_labels FOR EACH ROW EXECUTE FUNCTION qi.archive_date_changed();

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
REVOKE ALL ON FUNCTION qi.refresh_archive_date(uuid), qi.archive_date_changed(), qi.unix_tag_time(text) FROM PUBLIC;
SELECT qi.refresh_archive_date(id) FROM qi.archives;
DO $$
DECLARE
  ids uuid[];
  saved timestamptz[];
BEGIN
  SELECT array_agg(a.id ORDER BY a.id), array_agg(a.updated_at ORDER BY a.id)
    INTO ids, saved
    FROM qi.archives a
    WHERE EXISTS (
      SELECT 1 FROM qi.archive_labels al
      JOIN qi.labels l ON l.id = al.label_id
      WHERE al.archive_id = a.id AND l.namespace_key IN ('timestamp','date_added')
    );
  IF ids IS NOT NULL THEN
    PERFORM qi.reconcile_archive_untag(id) FROM unnest(ids) AS t(id);
    SET CONSTRAINTS qi.archive_labels_reconcile IMMEDIATE;
    UPDATE qi.archives a
      SET updated_at = s.updated_at
      FROM unnest(ids, saved) AS s(id, updated_at)
      WHERE a.id = s.id AND a.updated_at IS DISTINCT FROM s.updated_at;
    SET CONSTRAINTS qi.archive_labels_reconcile DEFERRED;
  END IF;
END $$;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP TRIGGER archive_date_location ON qi.archive_locations;
DROP TRIGGER archive_date_label ON qi.archive_labels;
DROP FUNCTION qi.archive_date_changed(), qi.refresh_archive_date(uuid), qi.unix_tag_time(text);
ALTER TABLE qi.libraries DROP COLUMN auto_timestamp_new_archives;
CREATE OR REPLACE FUNCTION qi.reconcile_archive_untag(p_archive uuid) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE untag_id bigint;
BEGIN
  IF NOT EXISTS (SELECT FROM qi.archives WHERE id = p_archive) THEN RETURN; END IF;
  SELECT id INTO STRICT untag_id FROM qi.labels WHERE normalized_key = ':untag';
  IF EXISTS (SELECT FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id
    WHERE al.archive_id = p_archive AND NOT l.is_system) THEN
    DELETE FROM qi.archive_labels WHERE archive_id = p_archive AND label_id = untag_id;
  ELSE
    INSERT INTO qi.archive_labels(archive_id,label_id,source) VALUES(p_archive,untag_id,'system') ON CONFLICT DO NOTHING;
  END IF;
END $$;
DO $$
DECLARE
  ids uuid[];
  saved timestamptz[];
BEGIN
  SELECT array_agg(a.id ORDER BY a.id), array_agg(a.updated_at ORDER BY a.id)
    INTO ids, saved
    FROM qi.archives a
    WHERE EXISTS (
      SELECT 1 FROM qi.archive_labels al
      JOIN qi.labels l ON l.id = al.label_id
      WHERE al.archive_id = a.id AND l.namespace_key IN ('timestamp','date_added')
    );
  IF ids IS NOT NULL THEN
    PERFORM qi.reconcile_archive_untag(id) FROM unnest(ids) AS t(id);
    SET CONSTRAINTS qi.archive_labels_reconcile IMMEDIATE;
    UPDATE qi.archives a
      SET updated_at = s.updated_at
      FROM unnest(ids, saved) AS s(id, updated_at)
      WHERE a.id = s.id AND a.updated_at IS DISTINCT FROM s.updated_at;
    SET CONSTRAINTS qi.archive_labels_reconcile DEFERRED;
  END IF;
END $$;
RESET ROLE;
-- +goose StatementEnd
