-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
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
    -- Archive, revision and page number were checked above.
    RETURN NEW;
  END IF;
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;

CREATE FUNCTION qi.delete_missing_archives(p_archive_ids uuid[]) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE v_ids uuid[];
BEGIN
  SELECT array_agg(id) INTO v_ids FROM (
    SELECT id FROM qi.archives WHERE id = ANY(p_archive_ids) AND status = 'missing' ORDER BY id FOR UPDATE
  ) locked;
  IF v_ids IS NULL OR cardinality(v_ids) = 0 THEN RETURN 0; END IF;
  PERFORM 1 FROM qi.jobs WHERE archive_id = ANY(v_ids) ORDER BY id FOR UPDATE;
  IF EXISTS (SELECT 1 FROM qi.jobs WHERE archive_id = ANY(v_ids) AND status = 'running') THEN
    RAISE EXCEPTION 'archive has active running jobs' USING ERRCODE = '55006';
  END IF;
  PERFORM set_config('qi.deleting_missing_archives', 'on', true);
  UPDATE qi.archives SET status = 'deleted', active_revision_id = NULL, cover_page_no = NULL WHERE id = ANY(v_ids);
  DELETE FROM qi.import_archive_mappings WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_locations WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_pages WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archive_revisions WHERE archive_id = ANY(v_ids);
  DELETE FROM qi.archives WHERE id = ANY(v_ids);
  PERFORM set_config('qi.deleting_missing_archives', '', true);
  RETURN cardinality(v_ids);
END $$;

REVOKE ALL ON FUNCTION qi.delete_missing_archives(uuid[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION qi.delete_missing_archives(uuid[]) TO qi_app;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP FUNCTION qi.delete_missing_archives(uuid[]);

CREATE OR REPLACE FUNCTION qi.guard_ready_revision() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'migrator' AND pg_trigger_depth() = 1 AND EXISTS (
    SELECT 1 FROM qi.archives a WHERE a.id = OLD.archive_id
      AND a.library_id::text = current_setting('qi.deleting_library_id', true)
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
      AND a.library_id::text = current_setting('qi.deleting_library_id', true)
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
    -- Archive, revision and page number were checked above.
    RETURN NEW;
  END IF;
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;
RESET ROLE;
-- +goose StatementEnd
