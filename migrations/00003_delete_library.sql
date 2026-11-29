-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;

-- Let PostgreSQL's referential actions clean up *all* owners' rows, without
-- disabling FORCE RLS or granting the application cross-user DML rights.
ALTER TABLE qi.user_archive_state
  DROP CONSTRAINT user_archive_state_archive_id_seen_revision_id_fkey,
  ADD FOREIGN KEY (archive_id, seen_revision_id) REFERENCES qi.archive_revisions (archive_id, id) ON DELETE CASCADE;

ALTER TABLE qi.user_revision_progress
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_fkey,
  ADD FOREIGN KEY (archive_id, revision_id) REFERENCES qi.archive_revisions (archive_id, id) ON DELETE CASCADE,
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_current_page_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, current_page) REFERENCES qi.archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE,
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_furthest_pag_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, furthest_page) REFERENCES qi.archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE,
  DROP CONSTRAINT user_revision_progress_archive_id_inherited_from_revision__fkey,
  ADD FOREIGN KEY (archive_id, inherited_from_revision_id) REFERENCES qi.archive_revisions (archive_id, id) ON DELETE CASCADE;

ALTER TABLE qi.user_bookmarks
  DROP CONSTRAINT user_bookmarks_archive_id_revision_id_page_no_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, page_no) REFERENCES qi.archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE;

-- Both guards must see the invoking role, not the trigger function owner.
-- Allow only direct child deletes, never a nested RI trigger running as owner.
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
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;

CREATE FUNCTION qi.delete_library(p_library_id uuid) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
BEGIN
  PERFORM 1 FROM qi.libraries WHERE id = p_library_id FOR UPDATE;
  IF NOT FOUND THEN RETURN false; END IF;

  -- The library lock excludes new jobs (FK); lock existing jobs so a worker
  -- cannot claim one between the busy check and the cascade.
  PERFORM 1 FROM qi.jobs WHERE library_id = p_library_id ORDER BY id FOR UPDATE;
  IF EXISTS (SELECT 1 FROM qi.jobs WHERE library_id = p_library_id AND status = 'running') THEN
    RAISE EXCEPTION 'library has active running jobs' USING ERRCODE = '55006';
  END IF;
  PERFORM set_config('qi.deleting_library_id', p_library_id::text, true);

  -- Exclude new revision/location FKs while deleting in dependency order.
  PERFORM 1 FROM qi.archives WHERE library_id = p_library_id ORDER BY id FOR UPDATE;

  -- active_revision_state is GENERATED. Clearing active_revision_id disables
  -- the composite FK; the ready check requires changing archive status too.
  UPDATE qi.archives SET status = 'deleted', active_revision_id = NULL, cover_page_no = NULL
    WHERE library_id = p_library_id;

  -- Remove non-cascading revision references before the explicit deletes.
  -- Removing import sources first also removes import runs and category mappings.
  DELETE FROM qi.import_sources WHERE library_id = p_library_id;
  DELETE FROM qi.archive_locations WHERE library_id = p_library_id;
  -- Keep the archive visible while the guards verify the scoped exception.
  DELETE FROM qi.archive_pages p USING qi.archives a
    WHERE p.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.archive_revisions r USING qi.archives a
    WHERE r.archive_id = a.id AND a.library_id = p_library_id;
  DELETE FROM qi.libraries WHERE id = p_library_id;

  PERFORM set_config('qi.deleting_library_id', '', true);
  RETURN true;
END $$;

REVOKE DELETE ON qi.libraries FROM qi_app;
REVOKE ALL ON FUNCTION qi.delete_library(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION qi.delete_library(uuid) TO qi_app;
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DROP FUNCTION qi.delete_library(uuid);
GRANT DELETE ON qi.libraries TO qi_app;

CREATE OR REPLACE FUNCTION qi.guard_ready_revision() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF OLD.status = 'ready' THEN RAISE EXCEPTION 'published revision is immutable'; END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  IF (NEW.id, NEW.archive_id, NEW.revision_no) IS DISTINCT FROM (OLD.id, OLD.archive_id, OLD.revision_no) THEN
    RAISE EXCEPTION 'revision identity is immutable';
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION qi.guard_pages() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE
  s qi.revision_status;
BEGIN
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
  IF s <> 'building' THEN RAISE EXCEPTION 'pages require building revision'; END IF;
  RETURN NEW;
END $$;

ALTER TABLE qi.user_archive_state
  DROP CONSTRAINT user_archive_state_archive_id_seen_revision_id_fkey,
  ADD FOREIGN KEY (archive_id, seen_revision_id) REFERENCES qi.archive_revisions (archive_id, id);

ALTER TABLE qi.user_revision_progress
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_fkey,
  ADD FOREIGN KEY (archive_id, revision_id) REFERENCES qi.archive_revisions (archive_id, id),
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_current_page_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, current_page) REFERENCES qi.archive_pages (archive_id, revision_id, page_no),
  DROP CONSTRAINT user_revision_progress_archive_id_revision_id_furthest_pag_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, furthest_page) REFERENCES qi.archive_pages (archive_id, revision_id, page_no),
  DROP CONSTRAINT user_revision_progress_archive_id_inherited_from_revision__fkey,
  ADD FOREIGN KEY (archive_id, inherited_from_revision_id) REFERENCES qi.archive_revisions (archive_id, id);

ALTER TABLE qi.user_bookmarks
  DROP CONSTRAINT user_bookmarks_archive_id_revision_id_page_no_fkey,
  ADD FOREIGN KEY (archive_id, revision_id, page_no) REFERENCES qi.archive_pages (archive_id, revision_id, page_no);
RESET ROLE;
-- +goose StatementEnd
