-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.archives
  ADD COLUMN trashed_at timestamptz,
  ADD COLUMN trashed_by uuid REFERENCES qi.users ON DELETE SET NULL,
  ADD CONSTRAINT archives_trashed_at_check CHECK ((status = 'trashed') = (trashed_at IS NOT NULL));
CREATE INDEX archives_trashed_idx ON qi.archives (trashed_at, id) WHERE status = 'trashed';
-- Prefix checks also protect archives nested inside folders or indexed by
-- overlapping libraries. Avoid scanning the whole catalog per expired item.
CREATE INDEX archive_locations_purge_path_idx ON qi.archive_locations USING spgist
  (regexp_replace('/' || storage_root || '/' || object_key || '/', '/([.]?/)+', '/', 'g'));

CREATE OR REPLACE FUNCTION qi.guard_ready_revision() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'migrator' AND pg_trigger_depth() = 1 AND EXISTS (
    SELECT 1 FROM qi.archives a WHERE a.id = OLD.archive_id
      AND (a.library_id::text = current_setting('qi.deleting_library_id', true)
        OR (current_setting('qi.deleting_missing_archives', true) = 'on' AND a.status = 'deleted')
        OR (current_setting('qi.purging_trashed_archives', true) = 'on' AND a.status = 'deleted'))
  ) THEN RETURN OLD; END IF;
  IF OLD.status = 'ready' THEN RAISE EXCEPTION 'published revision is immutable'; END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  IF (NEW.id, NEW.archive_id, NEW.revision_no) IS DISTINCT FROM (OLD.id, OLD.archive_id, OLD.revision_no) THEN
    RAISE EXCEPTION 'revision identity is immutable';
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION qi.guard_pages() RETURNS trigger
  LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, qi AS $$
DECLARE
  s qi.revision_status;
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'migrator' AND pg_trigger_depth() = 1 AND EXISTS (
    SELECT 1 FROM qi.archives a WHERE a.id = OLD.archive_id
      AND (a.library_id::text = current_setting('qi.deleting_library_id', true)
        OR (current_setting('qi.deleting_missing_archives', true) = 'on' AND a.status = 'deleted')
        OR (current_setting('qi.purging_trashed_archives', true) = 'on' AND a.status = 'deleted'))
  ) THEN RETURN OLD; END IF;
  IF TG_OP = 'UPDATE' AND (NEW.archive_id, NEW.revision_id, NEW.page_no)
     IS DISTINCT FROM (OLD.archive_id, OLD.revision_id, OLD.page_no) THEN
    RAISE EXCEPTION 'page identity is immutable';
  END IF;
  IF TG_OP = 'DELETE' THEN
    SELECT status INTO s FROM qi.archive_revisions WHERE archive_id = OLD.archive_id AND id = OLD.revision_id FOR UPDATE;
    IF s = 'ready' THEN RAISE EXCEPTION 'published pages are immutable'; END IF;
    RETURN OLD;
  END IF;
  SELECT status INTO STRICT s FROM qi.archive_revisions WHERE archive_id = NEW.archive_id AND id = NEW.revision_id FOR UPDATE;
  IF s = 'ready' AND TG_OP = 'UPDATE' AND OLD.width = 0 AND OLD.height = 0
     AND NEW.width > 0 AND NEW.height > 0
     AND (OLD.source_member_key, OLD.source_member_index, OLD.locator, OLD.source_bytes, OLD.content_sha256)
       IS NOT DISTINCT FROM
         (NEW.source_member_key, NEW.source_member_index, NEW.locator, NEW.source_bytes, NEW.content_sha256) THEN
    RETURN NEW;
  END IF;
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION qi.delete_library(p_library_id uuid) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
BEGIN
  PERFORM 1 FROM qi.libraries WHERE id = p_library_id FOR UPDATE;
  IF NOT FOUND THEN RETURN false; END IF;
  PERFORM 1 FROM qi.jobs WHERE library_id = p_library_id ORDER BY id FOR UPDATE;
  IF EXISTS (SELECT 1 FROM qi.jobs WHERE library_id = p_library_id AND status = 'running') THEN
    RAISE EXCEPTION 'library has active running jobs' USING ERRCODE = '55006';
  END IF;
  PERFORM set_config('qi.deleting_library_id', p_library_id::text, true);
  PERFORM 1 FROM qi.archives WHERE library_id = p_library_id ORDER BY id FOR UPDATE;
  UPDATE qi.archives SET status = 'deleted', active_revision_id = NULL, cover_page_no = NULL,
    trashed_at = NULL, trashed_by = NULL WHERE library_id = p_library_id;
  DELETE FROM qi.import_sources WHERE library_id = p_library_id;
  DELETE FROM qi.archive_locations WHERE library_id = p_library_id;
  DELETE FROM qi.archive_pages p USING qi.archives a
    WHERE p.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.archive_revisions r USING qi.archives a
    WHERE r.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.libraries WHERE id = p_library_id;
  PERFORM set_config('qi.deleting_library_id', '', true);
  RETURN true;
END $$;

CREATE FUNCTION qi.purge_trashed_archives(p_archive_ids uuid[]) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE v_ids uuid[];
BEGIN
  SELECT array_agg(id) INTO v_ids FROM (
    SELECT id FROM qi.archives WHERE id = ANY(p_archive_ids) AND status = 'trashed' ORDER BY id FOR UPDATE
  ) locked;
  IF v_ids IS NULL THEN RETURN 0; END IF;
  PERFORM 1 FROM qi.jobs WHERE archive_id = ANY(v_ids) ORDER BY id FOR UPDATE;
  IF EXISTS (SELECT 1 FROM qi.jobs WHERE archive_id = ANY(v_ids) AND status = 'running') THEN
    RAISE EXCEPTION 'archive has active running jobs' USING ERRCODE = '55006';
  END IF;
  PERFORM set_config('qi.purging_trashed_archives', 'on', true);
  UPDATE qi.archives SET status = 'deleted', active_revision_id = NULL, cover_page_no = NULL,
    trashed_at = NULL, trashed_by = NULL WHERE id = ANY(v_ids);
  DELETE FROM qi.import_archive_mappings WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_locations WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_pages WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_revisions WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archives WHERE id = ANY(v_ids);
  PERFORM set_config('qi.purging_trashed_archives', '', true);
  RETURN cardinality(v_ids);
END $$;
REVOKE ALL ON FUNCTION qi.purge_trashed_archives(uuid[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION qi.purge_trashed_archives(uuid[]) TO qi_app;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP FUNCTION qi.purge_trashed_archives(uuid[]);

CREATE OR REPLACE FUNCTION qi.guard_ready_revision() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'migrator' AND pg_trigger_depth() = 1 AND EXISTS (
    SELECT 1 FROM qi.archives a WHERE a.id = OLD.archive_id
      AND (a.library_id::text = current_setting('qi.deleting_library_id', true)
        OR (current_setting('qi.deleting_missing_archives', true) = 'on' AND a.status = 'deleted'))
  ) THEN RETURN OLD; END IF;
  IF OLD.status = 'ready' THEN RAISE EXCEPTION 'published revision is immutable'; END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  IF (NEW.id, NEW.archive_id, NEW.revision_no) IS DISTINCT FROM (OLD.id, OLD.archive_id, OLD.revision_no) THEN
    RAISE EXCEPTION 'revision identity is immutable';
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION qi.guard_pages() RETURNS trigger
  LANGUAGE plpgsql SECURITY INVOKER SET search_path = pg_catalog, qi AS $$
DECLARE
  s qi.revision_status;
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'migrator' AND pg_trigger_depth() = 1 AND EXISTS (
    SELECT 1 FROM qi.archives a WHERE a.id = OLD.archive_id
      AND (a.library_id::text = current_setting('qi.deleting_library_id', true)
        OR (current_setting('qi.deleting_missing_archives', true) = 'on' AND a.status = 'deleted'))
  ) THEN RETURN OLD; END IF;
  IF TG_OP = 'UPDATE' AND (NEW.archive_id, NEW.revision_id, NEW.page_no)
     IS DISTINCT FROM (OLD.archive_id, OLD.revision_id, OLD.page_no) THEN
    RAISE EXCEPTION 'page identity is immutable';
  END IF;
  IF TG_OP = 'DELETE' THEN
    SELECT status INTO s FROM qi.archive_revisions WHERE archive_id = OLD.archive_id AND id = OLD.revision_id FOR UPDATE;
    IF s = 'ready' THEN RAISE EXCEPTION 'published pages are immutable'; END IF;
    RETURN OLD;
  END IF;
  SELECT status INTO STRICT s FROM qi.archive_revisions WHERE archive_id = NEW.archive_id AND id = NEW.revision_id FOR UPDATE;
  IF s = 'ready' AND TG_OP = 'UPDATE' AND OLD.width = 0 AND OLD.height = 0
     AND NEW.width > 0 AND NEW.height > 0
     AND (OLD.source_member_key, OLD.source_member_index, OLD.locator, OLD.source_bytes, OLD.content_sha256)
       IS NOT DISTINCT FROM
         (NEW.source_member_key, NEW.source_member_index, NEW.locator, NEW.source_bytes, NEW.content_sha256) THEN
    RETURN NEW;
  END IF;
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION qi.delete_library(p_library_id uuid) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
BEGIN
  PERFORM 1 FROM qi.libraries WHERE id = p_library_id FOR UPDATE;
  IF NOT FOUND THEN RETURN false; END IF;
  PERFORM 1 FROM qi.jobs WHERE library_id = p_library_id ORDER BY id FOR UPDATE;
  IF EXISTS (SELECT 1 FROM qi.jobs WHERE library_id = p_library_id AND status = 'running') THEN
    RAISE EXCEPTION 'library has active running jobs' USING ERRCODE = '55006';
  END IF;
  PERFORM set_config('qi.deleting_library_id', p_library_id::text, true);
  PERFORM 1 FROM qi.archives WHERE library_id = p_library_id ORDER BY id FOR UPDATE;
  UPDATE qi.archives SET status = 'deleted', active_revision_id = NULL, cover_page_no = NULL
    WHERE library_id = p_library_id;
  DELETE FROM qi.import_sources WHERE library_id = p_library_id;
  DELETE FROM qi.archive_locations WHERE library_id = p_library_id;
  DELETE FROM qi.archive_pages p USING qi.archives a
    WHERE p.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.archive_revisions r USING qi.archives a
    WHERE r.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.libraries WHERE id = p_library_id;
  PERFORM set_config('qi.deleting_library_id', '', true);
  RETURN true;
END $$;

-- Older binaries cannot restore trashed rows. Preserve their published data.
UPDATE qi.archives SET status = CASE WHEN active_revision_id IS NULL THEN 'missing'::qi.archive_status
                                    ELSE 'ready'::qi.archive_status END,
  trashed_at = NULL, trashed_by = NULL WHERE status = 'trashed';
DROP INDEX qi.archive_locations_purge_path_idx;
DROP INDEX qi.archives_trashed_idx;
ALTER TABLE qi.archives DROP CONSTRAINT archives_trashed_at_check, DROP COLUMN trashed_by, DROP COLUMN trashed_at;
RESET ROLE;
-- +goose StatementEnd
