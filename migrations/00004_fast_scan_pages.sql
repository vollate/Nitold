-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
DO $$ DECLARE item record; BEGIN
  FOR item IN SELECT conname FROM pg_constraint c
    WHERE c.conrelid = 'qi.archive_pages'::regclass AND c.contype = 'c'
      AND EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = c.conrelid
                  AND a.attnum = ANY(c.conkey) AND a.attname IN ('width','height'))
  LOOP
    EXECUTE format('ALTER TABLE qi.archive_pages DROP CONSTRAINT %I', item.conname);
  END LOOP;
END $$;
ALTER TABLE qi.archive_pages
  ADD CONSTRAINT archive_pages_width_check CHECK (width BETWEEN 0 AND 65536),
  ADD CONSTRAINT archive_pages_height_check CHECK (height BETWEEN 0 AND 262144),
  ADD CONSTRAINT archive_pages_dims_pair_check CHECK ((width = 0) = (height = 0)),
  ADD CONSTRAINT archive_pages_pixels_check CHECK (width::bigint * height::bigint <= 128000000);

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

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
-- Refuse rollback if unprobed pages remain, rather than inventing dimensions.
ALTER TABLE qi.archive_pages
  DROP CONSTRAINT archive_pages_dims_pair_check,
  DROP CONSTRAINT archive_pages_width_check,
  DROP CONSTRAINT archive_pages_height_check,
  ADD CONSTRAINT archive_pages_width_check CHECK (width BETWEEN 1 AND 65536),
  ADD CONSTRAINT archive_pages_height_check CHECK (height BETWEEN 1 AND 262144);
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
RESET ROLE;
-- +goose StatementEnd
