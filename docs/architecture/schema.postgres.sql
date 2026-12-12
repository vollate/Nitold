-- Nitold canonical PostgreSQL 16/17+ baseline schema.
-- Run ONCE in an empty database: psql -v ON_ERROR_STOP=1 -f schema.postgres.sql
--
-- Roles:
--   migrator : schema owner (offline migrations & maintenance, never used by HTTP app)
--   qi_app   : runtime role (no superuser, no BYPASSRLS; personal/category tables enforce FORCE RLS)
--
-- Auth & ACL model (3-tier):
--   user    : read-only within granted libraries & visible labels
--   manager : read + manage within granted libraries (can_manage=true) & visible labels
--   admin   : full control (unrestricted content access & system administration)
--
-- Untagged state:
--   archives.is_untagged is true when no non-system labels other than timestamp/date_added
--   are attached. The internal ':untag' association mirrors it for existing ACLs only.
--   Per-user 'new' state is separate: user_archive_state.seen_revision_id IS DISTINCT FROM active_revision_id.

BEGIN;

CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

DO $$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'migrator') THEN
    CREATE ROLE migrator NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'qi_app') THEN
    CREATE ROLE qi_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
  IF EXISTS (
    SELECT FROM pg_roles
    WHERE rolname IN ('migrator', 'qi_app')
      AND (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication)
  ) OR pg_has_role('qi_app', 'migrator', 'MEMBER') THEN
    RAISE EXCEPTION 'unsafe deployment roles';
  END IF;
END $$;

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA qi AUTHORIZATION migrator;
SET LOCAL ROLE migrator;
ALTER DEFAULT PRIVILEGES IN SCHEMA qi REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
SET LOCAL search_path = qi, public;

-- ============================================================================
-- 1. Enums & Helpers
-- ============================================================================

CREATE TYPE user_role AS ENUM ('user', 'manager', 'admin');
CREATE TYPE user_status AS ENUM ('active', 'disabled');
CREATE TYPE acl_effect AS ENUM ('allow', 'deny');
CREATE TYPE archive_status AS ENUM ('indexing', 'ready', 'failed', 'deleted', 'missing');
CREATE TYPE media_format AS ENUM ('zip', 'rar', 'seven_zip', 'tar', 'pdf', 'folder');
CREATE TYPE revision_status AS ENUM ('building', 'ready', 'failed');
CREATE TYPE read_status AS ENUM ('unread', 'in_progress', 'read');
CREATE TYPE category_visibility AS ENUM ('personal', 'shared', 'global');
CREATE TYPE category_kind AS ENUM ('static', 'dynamic');
CREATE TYPE job_status AS ENUM ('queued', 'running', 'succeeded', 'failed', 'cancelled');
CREATE TYPE plugin_run_status AS ENUM ('running', 'succeeded', 'failed', 'cancelled');

CREATE FUNCTION current_user_id() RETURNS uuid LANGUAGE sql STABLE
  SET search_path = pg_catalog AS $$
  SELECT NULLIF(current_setting('app.user_id', true), '')::uuid
$$;

-- ============================================================================
-- 2. Identity, Groups, Sessions & Audit
-- ============================================================================

CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  login_key text COLLATE "C" NOT NULL UNIQUE CHECK (length(login_key) BETWEEN 1 AND 254),
  display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 200),
  password_hash text, -- Argon2id PHC; NULL allowed for OIDC-only accounts
  role user_role NOT NULL DEFAULT 'user',
  status user_status NOT NULL DEFAULT 'active',
  session_epoch bigint NOT NULL DEFAULT 1 CHECK (session_epoch > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE FUNCTION guard_user_security() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW.session_epoch < OLD.session_epoch THEN
      RAISE EXCEPTION 'session epoch cannot decrease';
    END IF;
    IF (NEW.password_hash, NEW.status, NEW.role) IS DISTINCT FROM (OLD.password_hash, OLD.status, OLD.role) THEN
      NEW.session_epoch := greatest(NEW.session_epoch, OLD.session_epoch + 1);
    END IF;
    -- Prevent disabling or demoting the last active admin.
    IF OLD.role = 'admin' AND OLD.status = 'active'
       AND (NEW.role <> 'admin' OR NEW.status <> 'active') THEN
      IF NOT EXISTS (
        SELECT 1 FROM qi.users WHERE role = 'admin' AND status = 'active' AND id <> OLD.id
      ) THEN
        RAISE EXCEPTION 'cannot disable or demote the last active admin';
      END IF;
    END IF;
    NEW.updated_at := now();
    RETURN NEW;
  ELSIF TG_OP = 'DELETE' THEN
    IF OLD.role = 'admin' AND OLD.status = 'active' THEN
      IF NOT EXISTS (
        SELECT 1 FROM qi.users WHERE role = 'admin' AND status = 'active' AND id <> OLD.id
      ) THEN
        RAISE EXCEPTION 'cannot delete the last active admin';
      END IF;
    END IF;
    RETURN OLD;
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER users_security_guard BEFORE UPDATE OR DELETE ON users
  FOR EACH ROW EXECUTE FUNCTION guard_user_security();

CREATE TABLE groups (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name_key text COLLATE "C" NOT NULL UNIQUE CHECK (length(name_key) BETWEEN 1 AND 128),
  display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 200),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE group_members (
  group_id uuid NOT NULL REFERENCES groups ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX group_members_user_idx ON group_members (user_id, group_id);

CREATE TABLE sessions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  csrf_hash bytea NOT NULL CHECK (octet_length(csrf_hash) = 32),
  session_epoch bigint NOT NULL CHECK (session_epoch > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  idle_expires_at timestamptz NOT NULL,
  revoked_at timestamptz,
  device_label text,
  user_agent text,
  ip_address inet,
  CHECK (expires_at > created_at AND idle_expires_at > created_at AND idle_expires_at <= expires_at)
);
CREATE INDEX sessions_user_idx ON sessions (user_id, created_at DESC);
CREATE INDEX sessions_expiry_idx ON sessions (expires_at) WHERE revoked_at IS NULL;

CREATE TABLE invitations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  email_key text COLLATE "C",
  role user_role NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'manager')),
  group_id uuid REFERENCES groups ON DELETE SET NULL,
  created_by uuid NOT NULL REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  accepted_by uuid REFERENCES users,
  accepted_at timestamptz,
  revoked_at timestamptz,
  CHECK (expires_at > created_at),
  CHECK ((accepted_by IS NULL) = (accepted_at IS NULL))
);

CREATE TABLE password_reset_tokens (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  session_epoch bigint NOT NULL CHECK (session_epoch > 0),
  expires_at timestamptz NOT NULL,
  consumed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (expires_at > created_at)
);

CREATE TABLE oidc_identities (
  issuer text NOT NULL,
  subject text NOT NULL,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  PRIMARY KEY (issuer, subject)
);
CREATE INDEX oidc_identities_user_idx ON oidc_identities (user_id);

CREATE TABLE login_backoffs (
  principal_hash bytea PRIMARY KEY CHECK (octet_length(principal_hash) = 32),
  failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
  blocked_until timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_events (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  actor_user_id uuid REFERENCES users ON DELETE SET NULL,
  session_id uuid REFERENCES sessions ON DELETE SET NULL,
  library_id uuid, -- FK added after libraries table
  request_id uuid,
  action text NOT NULL,
  object_type text NOT NULL,
  object_id text,
  reason text,
  outcome text NOT NULL CHECK (outcome IN ('allowed', 'denied', 'error')),
  ip_address inet,
  details jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(details) = 'object' AND octet_length(details::text) <= 65536)
);
CREATE INDEX audit_events_time_idx ON audit_events (occurred_at DESC, id DESC);
CREATE INDEX audit_events_actor_idx ON audit_events (actor_user_id, occurred_at DESC);
CREATE INDEX audit_events_library_idx ON audit_events (library_id, occurred_at DESC);

-- ============================================================================
-- 3. Libraries, Labels, Aliases & Scope ACL
-- ============================================================================

CREATE TABLE libraries (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 300),
  default_label_visible boolean NOT NULL DEFAULT true,
  created_by uuid REFERENCES users ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE audit_events
  ADD CONSTRAINT audit_events_library_fk FOREIGN KEY (library_id) REFERENCES libraries ON DELETE SET NULL;

-- Grants library access to a user or group.
-- can_manage=true applies only when the user's role is 'manager' (admin always has full access; user is always read-only).
CREATE TABLE library_grants (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid NOT NULL REFERENCES libraries ON DELETE CASCADE,
  user_id uuid REFERENCES users ON DELETE CASCADE,
  group_id uuid REFERENCES groups ON DELETE CASCADE,
  can_manage boolean NOT NULL DEFAULT false,
  created_by uuid REFERENCES users ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(user_id, group_id) = 1),
  UNIQUE NULLS NOT DISTINCT (library_id, user_id, group_id)
);
CREATE INDEX library_grants_user_idx ON library_grants (user_id, library_id) WHERE user_id IS NOT NULL;
CREATE INDEX library_grants_group_idx ON library_grants (group_id, library_id) WHERE group_id IS NOT NULL;

-- Namespaces & canonical labels. Empty namespace '' is a real row.
CREATE TABLE namespaces (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name text NOT NULL CHECK (length(name) <= 128),
  name_key text COLLATE "C" NOT NULL UNIQUE CHECK (length(name_key) <= 128 AND position(':' IN name_key) = 0),
  UNIQUE (id, name_key)
);
INSERT INTO namespaces (name, name_key) VALUES ('', '');

CREATE TABLE labels (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  namespace_id bigint NOT NULL,
  namespace_key text COLLATE "C" NOT NULL,
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 500),
  name_key text COLLATE "C" NOT NULL CHECK (length(name_key) BETWEEN 1 AND 500),
  normalized_key text COLLATE "C" GENERATED ALWAYS AS (namespace_key || ':' || name_key) STORED,
  is_system boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (namespace_id, namespace_key) REFERENCES namespaces (id, name_key) ON UPDATE CASCADE,
  UNIQUE (namespace_id, name_key),
  UNIQUE (normalized_key)
);

-- Seed canonical system 'untag' label (normalized_key = ':untag').
INSERT INTO labels (namespace_id, namespace_key, name, name_key, is_system)
SELECT id, name_key, 'untag', 'untag', true FROM namespaces WHERE name_key = '';

CREATE FUNCTION guard_system_label() RETURNS trigger LANGUAGE plpgsql
  SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'DELETE' AND OLD.is_system THEN
    RAISE EXCEPTION 'system label cannot be deleted';
  END IF;
  IF TG_OP = 'UPDATE' AND OLD.is_system AND
     (NEW.normalized_key, NEW.is_system) IS DISTINCT FROM (OLD.normalized_key, OLD.is_system) THEN
    RAISE EXCEPTION 'system label identity is immutable';
  END IF;
  RETURN COALESCE(NEW, OLD);
END $$;

CREATE TRIGGER labels_system_guard BEFORE UPDATE OR DELETE ON labels
  FOR EACH ROW EXECUTE FUNCTION guard_system_label();

CREATE TABLE label_aliases (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  label_id bigint NOT NULL REFERENCES labels ON DELETE CASCADE,
  namespace_key text COLLATE "C" NOT NULL CHECK (length(namespace_key) <= 128 AND position(':' IN namespace_key) = 0),
  name_key text COLLATE "C" NOT NULL CHECK (length(name_key) BETWEEN 1 AND 500),
  normalized_key text COLLATE "C" GENERATED ALWAYS AS (namespace_key || ':' || name_key) STORED,
  display_name text,
  UNIQUE (normalized_key),
  UNIQUE (label_id, normalized_key)
);

-- Cross-table uniqueness arbiter preventing canonical/alias collisions under concurrency.
CREATE TABLE label_key_registry (
  normalized_key text COLLATE "C" PRIMARY KEY,
  label_id bigint NOT NULL REFERENCES labels ON DELETE CASCADE,
  alias_id uuid UNIQUE
);
CREATE UNIQUE INDEX label_key_registry_canonical_idx
  ON label_key_registry (label_id) WHERE alias_id IS NULL;

INSERT INTO label_key_registry (normalized_key, label_id)
SELECT normalized_key, id FROM labels;

CREATE FUNCTION sync_label_key_registry() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF TG_TABLE_NAME = 'labels' THEN
      IF NEW.normalized_key = OLD.normalized_key THEN RETURN NULL; END IF;
    ELSE
      IF (NEW.normalized_key, NEW.label_id) IS NOT DISTINCT FROM (OLD.normalized_key, OLD.label_id) THEN RETURN NULL; END IF;
    END IF;
  END IF;
  IF TG_OP <> 'INSERT' THEN
    IF TG_TABLE_NAME = 'labels' THEN
      DELETE FROM qi.label_key_registry WHERE label_id = OLD.id AND alias_id IS NULL;
    ELSE
      DELETE FROM qi.label_key_registry WHERE alias_id = OLD.id;
    END IF;
  END IF;
  IF TG_OP <> 'DELETE' THEN
    IF TG_TABLE_NAME = 'labels' THEN
      INSERT INTO qi.label_key_registry (normalized_key, label_id) VALUES (NEW.normalized_key, NEW.id);
    ELSE
      INSERT INTO qi.label_key_registry (normalized_key, label_id, alias_id) VALUES (NEW.normalized_key, NEW.label_id, NEW.id);
    END IF;
  END IF;
  RETURN NULL;
END $$;

CREATE TRIGGER labels_key_registry AFTER INSERT OR UPDATE OR DELETE ON labels
  FOR EACH ROW EXECUTE FUNCTION sync_label_key_registry();
CREATE TRIGGER aliases_key_registry AFTER INSERT OR UPDATE OR DELETE ON label_aliases
  FOR EACH ROW EXECUTE FUNCTION sync_label_key_registry();

CREATE INDEX label_aliases_label_idx ON label_aliases (label_id);
CREATE INDEX labels_name_trgm_idx ON labels USING gin (name_key public.gin_trgm_ops);
CREATE INDEX labels_key_trgm_idx ON labels USING gin (normalized_key public.gin_trgm_ops);
CREATE INDEX labels_name_prefix_idx ON labels (name_key text_pattern_ops, id);
CREATE INDEX label_aliases_key_trgm_idx ON label_aliases USING gin (normalized_key public.gin_trgm_ops);
CREATE INDEX label_aliases_prefix_idx ON label_aliases (normalized_key text_pattern_ops);

-- Restricted labels (Gates): any label/namespace listed here is hidden from user/manager
-- unless explicitly allowed via label_rules. library_id=NULL applies globally.
CREATE TABLE label_gates (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid REFERENCES libraries ON DELETE CASCADE,
  label_id bigint REFERENCES labels ON DELETE CASCADE,
  namespace_id bigint REFERENCES namespaces ON DELETE CASCADE,
  created_by uuid REFERENCES users ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(label_id, namespace_id) = 1),
  UNIQUE NULLS NOT DISTINCT (library_id, label_id, namespace_id)
);
CREATE INDEX label_gates_label_idx ON label_gates (label_id, library_id) WHERE label_id IS NOT NULL;
CREATE INDEX label_gates_namespace_idx ON label_gates (namespace_id, library_id) WHERE namespace_id IS NOT NULL;

-- Label visibility rules (allow/deny) scoped to user or group, global or per-library.
-- Deny always overrides Allow.
CREATE TABLE label_rules (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid REFERENCES users ON DELETE CASCADE,
  group_id uuid REFERENCES groups ON DELETE CASCADE,
  library_id uuid REFERENCES libraries ON DELETE CASCADE,
  label_id bigint REFERENCES labels ON DELETE CASCADE,
  namespace_id bigint REFERENCES namespaces ON DELETE CASCADE,
  effect acl_effect NOT NULL,
  created_by uuid REFERENCES users ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(user_id, group_id) = 1),
  CHECK (num_nonnulls(label_id, namespace_id) = 1),
  UNIQUE NULLS NOT DISTINCT (user_id, group_id, library_id, label_id, namespace_id, effect)
);
CREATE INDEX label_rules_user_idx ON label_rules (user_id, library_id) WHERE user_id IS NOT NULL;
CREATE INDEX label_rules_group_idx ON label_rules (group_id, library_id) WHERE group_id IS NOT NULL;
CREATE INDEX label_rules_label_idx ON label_rules (label_id, library_id) WHERE label_id IS NOT NULL;
CREATE INDEX label_rules_namespace_idx ON label_rules (namespace_id, library_id) WHERE namespace_id IS NOT NULL;

-- ============================================================================
-- 4. Catalog, Revisions, Pages & Automatic 'untag' Maintenance
-- ============================================================================

CREATE TABLE archives (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid NOT NULL REFERENCES libraries ON DELETE CASCADE,
  title text NOT NULL CHECK (length(title) BETWEEN 1 AND 2000),
  title_sort text COLLATE "C" NOT NULL CHECK (length(title_sort) BETWEEN 1 AND 2000),
  description text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 262144),
  source_url text CHECK (source_url IS NULL OR octet_length(source_url) <= 4096),
  status archive_status NOT NULL DEFAULT 'indexing',
  active_revision_id uuid,
  active_revision_state revision_status GENERATED ALWAYS AS ('ready'::revision_status) STORED,
  cover_page_no integer CHECK (cover_page_no > 0),
  is_untagged boolean NOT NULL DEFAULT true,
  labels_version bigint NOT NULL DEFAULT 1 CHECK (labels_version > 0),
  metadata_version bigint NOT NULL DEFAULT 1 CHECK (metadata_version > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  search_document tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('simple'::regconfig, title), 'A') ||
    setweight(to_tsvector('simple'::regconfig, description), 'B')
  ) STORED,
  CHECK (status <> 'ready' OR active_revision_id IS NOT NULL),
  CHECK (cover_page_no IS NULL OR active_revision_id IS NOT NULL),
  UNIQUE (library_id, id)
);

CREATE TABLE archive_revisions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  revision_no bigint NOT NULL CHECK (revision_no > 0),
  format media_format NOT NULL,
  status revision_status NOT NULL DEFAULT 'building',
  source_sha256 bytea CHECK (source_sha256 IS NULL OR octet_length(source_sha256) = 32),
  source_fingerprint jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(source_fingerprint) = 'object' AND octet_length(source_fingerprint::text) <= 65536),
  manifest_sha256 bytea CHECK (manifest_sha256 IS NULL OR octet_length(manifest_sha256) = 32),
  source_bytes bigint NOT NULL CHECK (source_bytes >= 0),
  expanded_bytes bigint CHECK (expanded_bytes >= 0),
  page_count integer CHECK (page_count BETWEEN 1 AND 20000),
  decoder_name text,
  decoder_version text,
  budget_checked boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  published_at timestamptz,
  error_code text,
  CHECK (status <> 'ready' OR (page_count IS NOT NULL AND manifest_sha256 IS NOT NULL AND published_at IS NOT NULL AND budget_checked)),
  UNIQUE (archive_id, revision_no),
  UNIQUE (archive_id, id),
  UNIQUE (archive_id, id, status)
);

ALTER TABLE archives
  ADD CONSTRAINT archives_active_revision_fk
  FOREIGN KEY (id, active_revision_id, active_revision_state)
  REFERENCES archive_revisions (archive_id, id, status) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE archive_pages (
  archive_id uuid NOT NULL,
  revision_id uuid NOT NULL,
  page_no integer NOT NULL CHECK (page_no BETWEEN 1 AND 20000), -- 1-based everywhere
  source_member_key text NOT NULL CHECK (octet_length(source_member_key) BETWEEN 1 AND 4096),
  source_member_index integer CHECK (source_member_index >= 0),
  locator jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(locator) = 'object' AND octet_length(locator::text) <= 16384),
  media_type text NOT NULL,
  width integer NOT NULL CHECK (width BETWEEN 1 AND 65536),
  height integer NOT NULL CHECK (height BETWEEN 1 AND 262144), -- supports tall webtoon strips
  source_bytes bigint CHECK (source_bytes >= 0),
  content_sha256 bytea CHECK (content_sha256 IS NULL OR octet_length(content_sha256) = 32),
  PRIMARY KEY (archive_id, revision_id, page_no),
  FOREIGN KEY (archive_id, revision_id) REFERENCES archive_revisions (archive_id, id) ON DELETE CASCADE,
  CHECK (width::bigint * height::bigint <= 128000000)
);
CREATE INDEX archive_pages_content_idx ON archive_pages (archive_id, revision_id, content_sha256, page_no)
  WHERE content_sha256 IS NOT NULL;

ALTER TABLE archives
  ADD CONSTRAINT archives_cover_page_fk
  FOREIGN KEY (id, active_revision_id, cover_page_no)
  REFERENCES archive_pages (archive_id, revision_id, page_no) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE archive_locations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  archive_id uuid NOT NULL,
  library_id uuid NOT NULL,
  revision_id uuid,
  storage_backend text NOT NULL DEFAULT 'local' CHECK (storage_backend = 'local'),
  storage_root text NOT NULL,
  object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 4096),
  is_primary boolean NOT NULL DEFAULT false,
  available boolean NOT NULL DEFAULT true,
  source_size bigint CHECK (source_size >= 0),
  source_mtime_ns bigint,
  last_verified_at timestamptz,
  FOREIGN KEY (library_id, archive_id) REFERENCES archives (library_id, id) ON DELETE CASCADE,
  FOREIGN KEY (archive_id, revision_id) REFERENCES archive_revisions (archive_id, id),
  UNIQUE (library_id, storage_backend, storage_root, object_key)
);
CREATE UNIQUE INDEX archive_locations_primary_idx ON archive_locations (archive_id) WHERE is_primary;
CREATE INDEX archive_locations_revision_idx ON archive_locations (archive_id, revision_id);

CREATE TABLE archive_labels (
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  label_id bigint NOT NULL REFERENCES labels ON DELETE CASCADE,
  added_by uuid REFERENCES users ON DELETE SET NULL,
  source text NOT NULL DEFAULT 'manual',
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (archive_id, label_id)
);
CREATE INDEX archive_labels_label_archive_idx ON archive_labels (label_id, archive_id);

CREATE INDEX archives_library_title_idx ON archives (library_id, title_sort, id) WHERE status = 'ready';
CREATE INDEX archives_library_created_idx ON archives (library_id, created_at DESC, id DESC) WHERE status = 'ready';
CREATE INDEX archives_untagged_idx ON archives (library_id, id) WHERE is_untagged;
CREATE INDEX archives_title_trgm_idx ON archives USING gin (title_sort public.gin_trgm_ops);
CREATE INDEX archives_search_idx ON archives USING gin (search_document);
CREATE INDEX archive_revisions_archive_created_idx ON archive_revisions (archive_id, created_at DESC);
CREATE INDEX archive_revisions_source_hash_idx ON archive_revisions (source_sha256) WHERE source_sha256 IS NOT NULL;

CREATE FUNCTION reconcile_archive_untag(p_archive uuid) RETURNS void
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

CREATE FUNCTION archive_inserted_untag() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
BEGIN
  PERFORM qi.reconcile_archive_untag(NEW.id);
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER archives_init_untag AFTER INSERT ON archives
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION archive_inserted_untag();

CREATE FUNCTION archive_labels_changed() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE
  a uuid;
BEGIN
  IF pg_trigger_depth() > 1 THEN
    RETURN NULL;
  END IF;
  IF TG_OP = 'UPDATE' AND (OLD.archive_id, OLD.label_id) IS NOT DISTINCT FROM (NEW.archive_id, NEW.label_id) THEN
    RETURN NULL;
  END IF;
  FOR a IN
    SELECT DISTINCT v FROM unnest(ARRAY[
      CASE WHEN TG_OP <> 'INSERT' THEN OLD.archive_id END,
      CASE WHEN TG_OP <> 'DELETE' THEN NEW.archive_id END
    ]) AS t(v) WHERE v IS NOT NULL ORDER BY v
  LOOP
    PERFORM qi.reconcile_archive_untag(a);
    UPDATE qi.archives
      SET labels_version = labels_version + 1,
          metadata_version = metadata_version + 1,
          updated_at = now()
      WHERE id = a;
  END LOOP;
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER archive_labels_reconcile AFTER INSERT OR UPDATE OR DELETE ON archive_labels
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION archive_labels_changed();

-- Atomic revision publication
CREATE FUNCTION publish_revision(p_archive uuid, p_revision uuid) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE
  a qi.archives;
  r qi.archive_revisions;
  n bigint;
  lo integer;
  hi integer;
BEGIN
  SELECT * INTO STRICT a FROM qi.archives WHERE id = p_archive FOR UPDATE;
  IF a.status = 'deleted' THEN
    RAISE EXCEPTION 'archive deleted';
  END IF;
  SELECT * INTO STRICT r FROM qi.archive_revisions WHERE id = p_revision AND archive_id = p_archive FOR UPDATE;
  IF r.status <> 'building' OR NOT r.budget_checked OR r.manifest_sha256 IS NULL OR r.page_count IS NULL THEN
    RAISE EXCEPTION 'revision not validated';
  END IF;
  IF a.active_revision_id IS NOT NULL AND EXISTS (
    SELECT 1 FROM qi.archive_revisions WHERE id = a.active_revision_id AND revision_no >= r.revision_no
  ) THEN
    RAISE EXCEPTION 'publication must advance revision';
  END IF;
  SELECT count(*), min(page_no), max(page_no) INTO n, lo, hi
    FROM qi.archive_pages WHERE archive_id = p_archive AND revision_id = p_revision;
  IF n = 0 OR n IS DISTINCT FROM r.page_count::bigint OR lo <> 1 OR hi <> r.page_count THEN
    RAISE EXCEPTION 'non-contiguous manifest';
  END IF;

  UPDATE qi.archive_revisions SET status = 'ready', published_at = statement_timestamp() WHERE id = p_revision;
  UPDATE qi.archives
    SET active_revision_id = p_revision,
        status = 'ready',
        cover_page_no = CASE WHEN a.cover_page_no BETWEEN 1 AND r.page_count THEN a.cover_page_no ELSE NULL END,
        metadata_version = metadata_version + 1,
        updated_at = now()
    WHERE id = p_archive;
  PERFORM qi.reconcile_archive_untag(p_archive);
END $$;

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

CREATE TRIGGER immutable_revision BEFORE UPDATE OR DELETE ON archive_revisions
  FOR EACH ROW EXECUTE FUNCTION guard_ready_revision();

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

CREATE TRIGGER immutable_pages BEFORE INSERT OR UPDATE OR DELETE ON archive_pages
  FOR EACH ROW EXECUTE FUNCTION guard_pages();

-- ============================================================================
-- 5. Per-User Personal Space (Cloud Progress, 'new', Bookmarks, Categories) + FORCE RLS
-- ============================================================================

-- Per-user 'new' = (seen_revision_id IS DISTINCT FROM archives.active_revision_id).
CREATE TABLE user_archive_state (
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  seen_revision_id uuid,
  read_status read_status NOT NULL DEFAULT 'unread',
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  last_read_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, archive_id),
  FOREIGN KEY (archive_id, seen_revision_id) REFERENCES archive_revisions (archive_id, id) ON DELETE CASCADE
);
CREATE INDEX user_archive_state_status_idx ON user_archive_state (user_id, read_status, archive_id);
CREATE INDEX user_archive_state_recent_idx ON user_archive_state (user_id, last_read_at DESC, archive_id);
CREATE INDEX user_archive_state_archive_idx ON user_archive_state (archive_id);

-- No users FOR UPDATE lock on page turn; concurrency is protected by row_version CAS.
CREATE TABLE user_revision_progress (
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL,
  revision_id uuid NOT NULL,
  inherited_from_revision_id uuid,
  continuity text NOT NULL DEFAULT 'native' CHECK (continuity IN ('native', 'hash', 'position', 'unmapped')),
  current_page integer,
  furthest_page integer,
  page_offset double precision NOT NULL DEFAULT 0 CHECK (page_offset >= 0 AND page_offset <= 1),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, archive_id, revision_id),
  FOREIGN KEY (archive_id, revision_id) REFERENCES archive_revisions (archive_id, id) ON DELETE CASCADE,
  FOREIGN KEY (archive_id, revision_id, current_page) REFERENCES archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE,
  FOREIGN KEY (archive_id, revision_id, furthest_page) REFERENCES archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE,
  FOREIGN KEY (archive_id, inherited_from_revision_id) REFERENCES archive_revisions (archive_id, id) ON DELETE CASCADE,
  CHECK (inherited_from_revision_id IS NULL OR inherited_from_revision_id <> revision_id),
  CHECK ((current_page IS NULL) = (furthest_page IS NULL)),
  CHECK (furthest_page >= current_page)
);
CREATE INDEX user_revision_progress_revision_idx ON user_revision_progress (archive_id, revision_id);

CREATE TABLE user_bookmarks (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL,
  revision_id uuid NOT NULL,
  page_no integer NOT NULL,
  note text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 16384),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (archive_id, revision_id, page_no) REFERENCES archive_pages (archive_id, revision_id, page_no) ON DELETE CASCADE,
  UNIQUE (user_id, archive_id, revision_id, page_no)
);
CREATE INDEX user_bookmarks_page_idx ON user_bookmarks (archive_id, revision_id, page_no);

CREATE TABLE user_favorites (
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, archive_id)
);
CREATE INDEX user_favorites_recent_idx ON user_favorites (user_id, created_at DESC, archive_id);
CREATE INDEX user_favorites_archive_idx ON user_favorites (archive_id);

CREATE TABLE user_notes (
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  body text NOT NULL DEFAULT '' CHECK (octet_length(body) <= 65536),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, archive_id)
);
CREATE INDEX user_notes_archive_idx ON user_notes (archive_id);

CREATE TABLE user_preferences (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  reader_settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(reader_settings) = 'object' AND octet_length(reader_settings::text) <= 32768),
  ui_settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(ui_settings) = 'object' AND octet_length(ui_settings::text) <= 32768),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE user_archive_reader_settings (
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  archive_id uuid NOT NULL REFERENCES archives ON DELETE CASCADE,
  settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 32768),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  PRIMARY KEY (user_id, archive_id)
);
CREATE INDEX user_archive_reader_settings_archive_idx ON user_archive_reader_settings (archive_id);

CREATE TABLE categories (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid NOT NULL REFERENCES libraries ON DELETE CASCADE,
  owner_user_id uuid REFERENCES users ON DELETE CASCADE,
  visibility category_visibility NOT NULL,
  kind category_kind NOT NULL,
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 300),
  name_key text COLLATE "C" NOT NULL,
  enabled boolean NOT NULL DEFAULT true,
  query_ast jsonb,
  query_schema_version integer,
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((visibility = 'global' AND owner_user_id IS NULL) OR (visibility IN ('personal', 'shared') AND owner_user_id IS NOT NULL)),
  CHECK ((kind = 'static' AND query_ast IS NULL AND query_schema_version IS NULL) OR
         (kind = 'dynamic' AND query_ast IS NOT NULL AND jsonb_typeof(query_ast) = 'object' AND query_schema_version > 0)),
  CHECK (query_ast IS NULL OR octet_length(query_ast::text) <= 65536),
  UNIQUE (id, library_id, kind),
  UNIQUE NULLS NOT DISTINCT (library_id, owner_user_id, visibility, name_key)
);
CREATE INDEX categories_owner_idx ON categories (owner_user_id, library_id);
CREATE INDEX categories_library_idx ON categories (library_id, visibility);

CREATE TABLE category_archives (
  category_id uuid NOT NULL,
  library_id uuid NOT NULL,
  category_kind category_kind NOT NULL DEFAULT 'static' CHECK (category_kind = 'static'),
  archive_id uuid NOT NULL,
  position integer NOT NULL DEFAULT 0, -- supports ordered series/collections
  PRIMARY KEY (category_id, archive_id),
  FOREIGN KEY (category_id, library_id, category_kind) REFERENCES categories (id, library_id, kind) ON DELETE CASCADE,
  FOREIGN KEY (library_id, archive_id) REFERENCES archives (library_id, id) ON DELETE CASCADE
);
CREATE INDEX category_archives_archive_idx ON category_archives (archive_id, category_id);

-- Enforce FORCE RLS on all personal & category tables (fail closed when app.user_id is unset).
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY[
    'user_archive_state', 'user_revision_progress', 'user_bookmarks', 'user_favorites',
    'user_notes', 'user_preferences', 'user_archive_reader_settings'
  ] LOOP
    EXECUTE format('ALTER TABLE qi.%I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE qi.%I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY personal_owner ON qi.%I USING (user_id = qi.current_user_id()) WITH CHECK (user_id = qi.current_user_id())', t);
  END LOOP;
END $$;

ALTER TABLE categories ENABLE ROW LEVEL SECURITY;
ALTER TABLE categories FORCE ROW LEVEL SECURITY;
CREATE POLICY category_read ON categories FOR SELECT
  USING (visibility <> 'personal' OR owner_user_id = qi.current_user_id());
CREATE POLICY category_insert ON categories FOR INSERT
  WITH CHECK (visibility = 'global' OR owner_user_id = qi.current_user_id());
CREATE POLICY category_update ON categories FOR UPDATE
  USING (visibility <> 'personal' OR owner_user_id = qi.current_user_id())
  WITH CHECK (visibility = 'global' OR owner_user_id = qi.current_user_id());
CREATE POLICY category_delete ON categories FOR DELETE
  USING (visibility <> 'personal' OR owner_user_id = qi.current_user_id());

ALTER TABLE category_archives ENABLE ROW LEVEL SECURITY;
ALTER TABLE category_archives FORCE ROW LEVEL SECURITY;
CREATE POLICY category_items_visible ON category_archives
  USING (EXISTS (SELECT 1 FROM qi.categories c WHERE c.id = category_id))
  WITH CHECK (EXISTS (SELECT 1 FROM qi.categories c WHERE c.id = category_id));

-- Safe progress carry-over on first open of a new revision.
CREATE FUNCTION unique_hash_page(p_archive uuid, p_old uuid, p_new uuid, p_page integer)
  RETURNS integer LANGUAGE sql STABLE SET search_path = pg_catalog, qi AS $$
  SELECT min(np.page_no)
  FROM qi.archive_pages op
  JOIN qi.archive_pages np ON np.archive_id = op.archive_id AND np.content_sha256 = op.content_sha256
  WHERE op.archive_id = p_archive AND op.revision_id = p_old AND op.page_no = p_page
    AND op.content_sha256 IS NOT NULL AND np.revision_id = p_new
    AND (SELECT count(*) FROM qi.archive_pages x WHERE x.archive_id = p_archive AND x.revision_id = p_old AND x.content_sha256 = op.content_sha256) = 1
  HAVING count(*) = 1
$$;

CREATE FUNCTION resume_revision_progress(p_archive uuid) RETURNS qi.user_revision_progress
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, qi AS $$
DECLARE
  u uuid := qi.current_user_id();
  a qi.archives;
  nr qi.archive_revisions;
  oldp qi.user_revision_progress;
  result qi.user_revision_progress;
  old_count integer;
  cp integer;
  fp integer;
  safe_position boolean := false;
  method text := 'native';
  offset_value double precision := 0;
  old_revision uuid;
BEGIN
  IF u IS NULL THEN RAISE EXCEPTION 'missing personal actor'; END IF;
  IF NOT EXISTS (SELECT 1 FROM qi.users WHERE id = u AND status = 'active') THEN
    RAISE EXCEPTION 'inactive actor';
  END IF;
  SELECT * INTO STRICT a FROM qi.archives WHERE id = p_archive FOR SHARE;
  IF a.status <> 'ready' THEN RAISE EXCEPTION 'archive not published'; END IF;
  SELECT * INTO STRICT nr FROM qi.archive_revisions WHERE archive_id = p_archive AND id = a.active_revision_id;

  -- Serialize concurrent first-open for the same (user, archive) via advisory xact lock (not locking users row).
  PERFORM pg_advisory_xact_lock(hashtextextended(u::text || ':' || p_archive::text, 1));

  SELECT * INTO result FROM qi.user_revision_progress p
    WHERE p.user_id = u AND p.archive_id = p_archive AND p.revision_id = nr.id;
  IF NOT FOUND THEN
    SELECT p.* INTO oldp
      FROM qi.user_revision_progress p
      JOIN qi.archive_revisions r ON r.archive_id = p.archive_id AND r.id = p.revision_id
      WHERE p.user_id = u AND p.archive_id = p_archive AND p.current_page IS NOT NULL AND r.revision_no < nr.revision_no
      ORDER BY r.revision_no DESC LIMIT 1;
    IF FOUND THEN
      old_revision := oldp.revision_id;
      SELECT page_count INTO STRICT old_count FROM qi.archive_revisions WHERE archive_id = p_archive AND id = old_revision;
      SELECT NOT EXISTS (
        SELECT 1 FROM qi.archive_pages op
        JOIN qi.archive_pages np ON np.archive_id = op.archive_id AND np.page_no = op.page_no
        WHERE op.archive_id = p_archive AND op.revision_id = old_revision AND np.revision_id = nr.id
          AND op.page_no <= least(old_count, nr.page_count)
          AND (op.content_sha256 IS NULL OR np.content_sha256 IS NULL OR op.content_sha256 <> np.content_sha256)
      ) INTO safe_position;

      cp := qi.unique_hash_page(p_archive, old_revision, nr.id, oldp.current_page);
      IF cp IS NOT NULL THEN
        method := 'hash';
      ELSIF safe_position THEN
        cp := least(oldp.current_page, nr.page_count);
        method := 'position';
      ELSE
        method := 'unmapped';
      END IF;

      IF cp IS NOT NULL THEN
        fp := CASE WHEN safe_position THEN greatest(cp, least(oldp.furthest_page, nr.page_count)) ELSE cp END;
        IF EXISTS (
          SELECT 1 FROM qi.archive_pages op
          JOIN qi.archive_pages np ON np.archive_id = op.archive_id AND np.content_sha256 = op.content_sha256
          WHERE op.archive_id = p_archive AND op.revision_id = old_revision AND op.page_no = oldp.current_page
            AND np.revision_id = nr.id AND np.page_no = cp AND op.content_sha256 IS NOT NULL
        ) THEN
          offset_value := oldp.page_offset;
        END IF;
      END IF;
    END IF;

    INSERT INTO qi.user_revision_progress (
      user_id, archive_id, revision_id, current_page, furthest_page, page_offset,
      inherited_from_revision_id, continuity
    ) VALUES (u, p_archive, nr.id, cp, fp, offset_value, old_revision, method)
    RETURNING * INTO result;
  END IF;

  INSERT INTO qi.user_archive_state (user_id, archive_id, seen_revision_id, last_read_at)
  VALUES (u, p_archive, nr.id, now())
  ON CONFLICT (user_id, archive_id) DO UPDATE
    SET seen_revision_id = EXCLUDED.seen_revision_id,
        last_read_at = EXCLUDED.last_read_at,
        row_version = qi.user_archive_state.row_version + 1,
        updated_at = now();
  RETURN result;
END $$;

-- ============================================================================
-- 6. Durable Jobs, JS Plugins (4 Tables) & LRR Importer
-- ============================================================================

CREATE TABLE jobs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid REFERENCES libraries ON DELETE CASCADE,
  archive_id uuid,
  requested_by uuid REFERENCES users ON DELETE SET NULL,
  kind text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 65536),
  status job_status NOT NULL DEFAULT 'queued',
  priority smallint NOT NULL DEFAULT 0,
  run_after timestamptz NOT NULL DEFAULT now(),
  attempt integer NOT NULL DEFAULT 0,
  max_attempts integer NOT NULL DEFAULT 5,
  lease_owner uuid,
  lease_until timestamptz,
  lease_token bigint NOT NULL DEFAULT 0 CHECK (lease_token >= 0),
  dedupe_key text,
  cancel_requested boolean NOT NULL DEFAULT false,
  progress double precision NOT NULL DEFAULT 0 CHECK (progress >= 0 AND progress <= 1),
  event_seq bigint NOT NULL DEFAULT 0 CHECK (event_seq >= 0),
  result jsonb,
  error_code text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  FOREIGN KEY (library_id, archive_id) REFERENCES archives (library_id, id) ON DELETE CASCADE,
  CHECK (archive_id IS NULL OR library_id IS NOT NULL),
  CHECK (attempt >= 0 AND max_attempts BETWEEN 1 AND 100 AND attempt <= max_attempts),
  CHECK ((status = 'running' AND lease_owner IS NOT NULL AND lease_until IS NOT NULL) OR
         (status <> 'running' AND lease_owner IS NULL AND lease_until IS NULL)),
  CHECK ((status IN ('succeeded', 'failed', 'cancelled')) = (finished_at IS NOT NULL)),
  CHECK (result IS NULL OR octet_length(result::text) <= 262144)
);
CREATE INDEX jobs_claim_idx ON jobs (priority DESC, run_after, id) WHERE status = 'queued';
CREATE INDEX jobs_expired_lease_idx ON jobs (lease_until) WHERE status = 'running';
CREATE INDEX jobs_archive_idx ON jobs (archive_id, created_at DESC);
CREATE INDEX jobs_library_idx ON jobs (library_id, created_at DESC);
CREATE UNIQUE INDEX jobs_active_dedupe_idx ON jobs (library_id, kind, dedupe_key) NULLS NOT DISTINCT
  WHERE dedupe_key IS NOT NULL AND status IN ('queued', 'running');

CREATE TABLE job_events (
  job_id uuid NOT NULL REFERENCES jobs ON DELETE CASCADE,
  seq bigint NOT NULL CHECK (seq > 0),
  event_type text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 16384),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (job_id, seq)
);

-- 4 clean JS plugin tables (Deno sidecar; external-site tag scraping & custom scripts).
CREATE TABLE js_plugins (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_key text COLLATE "C" NOT NULL,
  version text NOT NULL,
  display_name text NOT NULL,
  runtime text NOT NULL DEFAULT 'deno' CHECK (runtime = 'deno'),
  entry_source text NOT NULL CHECK (octet_length(entry_source) BETWEEN 1 AND 2097152),
  source_sha256 bytea GENERATED ALWAYS AS (public.digest(entry_source, 'sha256')) STORED,
  manifest jsonb NOT NULL CHECK (jsonb_typeof(manifest) = 'object' AND octet_length(manifest::text) <= 65536),
  package_sha256 bytea NOT NULL CHECK (octet_length(package_sha256) = 32),
  installed_by uuid REFERENCES users ON DELETE SET NULL,
  installed_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (plugin_key, version),
  UNIQUE (package_sha256)
);

CREATE TABLE plugin_configs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_id uuid NOT NULL REFERENCES js_plugins,
  library_id uuid REFERENCES libraries ON DELETE CASCADE, -- NULL = global config
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  enabled boolean NOT NULL DEFAULT false,
  config jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(config) = 'object' AND octet_length(config::text) <= 65536),
  grants jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(grants) = 'object' AND octet_length(grants::text) <= 65536),
  hook_events text[] NOT NULL DEFAULT '{}' CHECK (
    hook_events <@ ARRAY['archive.imported', 'archive.metadataUpdated']::text[]
    AND cardinality(hook_events) <= 2 AND array_position(hook_events, NULL) IS NULL
  ),
  run_as_user_id uuid REFERENCES users,
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  grant_version bigint NOT NULL DEFAULT 1 CHECK (grant_version > 0),
  credential_version bigint NOT NULL DEFAULT 1 CHECK (credential_version > 0),
  created_by uuid REFERENCES users ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  login_config_id uuid REFERENCES plugin_configs(id) ON DELETE SET NULL,
  CONSTRAINT plugin_configs_login_not_self CHECK (login_config_id IS NULL OR login_config_id <> id),
  CHECK (cardinality(hook_events) = 0 OR run_as_user_id IS NOT NULL),
  UNIQUE NULLS NOT DISTINCT (plugin_id, library_id)
);

CREATE TABLE plugin_secrets (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  config_id uuid NOT NULL REFERENCES plugin_configs ON DELETE CASCADE,
  secret_name text COLLATE "C" NOT NULL CHECK (length(secret_name) BETWEEN 1 AND 200),
  algorithm text NOT NULL DEFAULT 'aes-256-gcm' CHECK (algorithm = 'aes-256-gcm'),
  key_id text NOT NULL,
  wrapped_dek bytea NOT NULL CHECK (octet_length(wrapped_dek) = 48),
  wrap_nonce bytea NOT NULL CHECK (octet_length(wrap_nonce) = 12),
  nonce bytea NOT NULL CHECK (octet_length(nonce) = 12),
  ciphertext bytea NOT NULL CHECK (octet_length(ciphertext) BETWEEN 16 AND 65536),
  row_version bigint NOT NULL DEFAULT 1 CHECK (row_version > 0),
  revoked_at timestamptz,
  rotated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (config_id, secret_name),
  UNIQUE (key_id, wrap_nonce)
);

CREATE TABLE plugin_runs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  config_id uuid NOT NULL REFERENCES plugin_configs ON DELETE CASCADE,
  plugin_id uuid NOT NULL REFERENCES js_plugins,
  job_id uuid NOT NULL REFERENCES jobs ON DELETE CASCADE,
  apply_job_id uuid REFERENCES jobs,
  archive_id uuid NOT NULL,
  revision_id uuid NOT NULL,
  requested_by uuid NOT NULL REFERENCES users,
  idempotency_key bytea NOT NULL UNIQUE CHECK (octet_length(idempotency_key) = 32),
  apply_idempotency_key bytea UNIQUE CHECK (octet_length(apply_idempotency_key) = 32),
  config_version bigint NOT NULL CHECK (config_version > 0),
  grant_version bigint NOT NULL CHECK (grant_version > 0),
  credential_version bigint NOT NULL CHECK (credential_version > 0),
  metadata_version bigint NOT NULL CHECK (metadata_version > 0),
  labels_version bigint NOT NULL CHECK (labels_version > 0),
  status plugin_run_status NOT NULL DEFAULT 'running',
  dry_run boolean NOT NULL DEFAULT true,
  apply_status text NOT NULL DEFAULT 'none' CHECK (apply_status IN ('none', 'preview', 'applied', 'rejected')),
  patch_diff jsonb CHECK (patch_diff IS NULL OR (jsonb_typeof(patch_diff) = 'object' AND octet_length(patch_diff::text) <= 262144)),
  applied_at timestamptz,
  applied_by uuid REFERENCES users,
  audit_event_id bigint REFERENCES audit_events,
  started_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  cpu_ms bigint CHECK (cpu_ms >= 0),
  peak_memory_bytes bigint CHECK (peak_memory_bytes >= 0),
  error_code text,
  FOREIGN KEY (archive_id, revision_id) REFERENCES archive_revisions (archive_id, id) ON DELETE CASCADE,
  CHECK ((status = 'running') = (finished_at IS NULL)),
  CHECK ((apply_status = 'applied') = (applied_at IS NOT NULL)),
  CHECK (apply_status NOT IN ('preview', 'applied') OR (status = 'succeeded' AND patch_diff IS NOT NULL)),
  CHECK (apply_status <> 'applied' OR (NOT dry_run AND audit_event_id IS NOT NULL AND applied_by IS NOT NULL AND apply_idempotency_key IS NOT NULL))
);
CREATE INDEX plugin_runs_archive_idx ON plugin_runs (archive_id, started_at DESC);
CREATE INDEX plugin_runs_config_idx ON plugin_runs (config_id, started_at DESC);

-- LANraragi labels & categories-only importer
CREATE TABLE import_sources (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  library_id uuid NOT NULL REFERENCES libraries ON DELETE CASCADE,
  name text NOT NULL,
  UNIQUE (id, library_id)
);

CREATE TABLE import_runs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  source_id uuid NOT NULL REFERENCES import_sources ON DELETE CASCADE,
  job_id uuid REFERENCES jobs,
  requested_by uuid NOT NULL REFERENCES users,
  input_digest bytea NOT NULL CHECK (octet_length(input_digest) = 32),
  mapping_digest bytea NOT NULL CHECK (octet_length(mapping_digest) = 32),
  status text NOT NULL CHECK (status IN ('preview', 'confirmed', 'running', 'succeeded', 'failed', 'cancelled')),
  report jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(report) = 'object' AND octet_length(report::text) <= 262144),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE import_archive_mappings (
  source_id uuid NOT NULL,
  library_id uuid NOT NULL,
  legacy_id text NOT NULL,
  archive_id uuid NOT NULL,
  confirmed_revision_id uuid NOT NULL,
  match_method text NOT NULL CHECK (match_method IN ('prefix_sha1', 'filename', 'manual')),
  confirmed_by uuid NOT NULL REFERENCES users,
  PRIMARY KEY (source_id, legacy_id),
  FOREIGN KEY (source_id, library_id) REFERENCES import_sources (id, library_id) ON DELETE CASCADE,
  FOREIGN KEY (library_id, archive_id) REFERENCES archives (library_id, id) ON DELETE CASCADE,
  FOREIGN KEY (archive_id, confirmed_revision_id) REFERENCES archive_revisions (archive_id, id)
);

CREATE TABLE import_label_mappings (
  source_id uuid NOT NULL REFERENCES import_sources ON DELETE CASCADE,
  legacy_key text NOT NULL CHECK (octet_length(legacy_key) <= 4096),
  label_id bigint NOT NULL REFERENCES labels ON DELETE CASCADE,
  PRIMARY KEY (source_id, legacy_key)
);

CREATE TABLE import_category_mappings (
  source_id uuid NOT NULL,
  library_id uuid NOT NULL,
  legacy_id text NOT NULL,
  category_id uuid,
  category_kind category_kind,
  legacy_query text CHECK (legacy_query IS NULL OR octet_length(legacy_query) <= 65536),
  needs_review boolean NOT NULL DEFAULT true,
  PRIMARY KEY (source_id, legacy_id),
  FOREIGN KEY (source_id, library_id) REFERENCES import_sources (id, library_id) ON DELETE CASCADE,
  FOREIGN KEY (category_id, library_id, category_kind) REFERENCES categories (id, library_id, kind) ON DELETE SET NULL,
  CHECK ((category_id IS NULL) = (category_kind IS NULL)),
  CHECK (category_id IS NOT NULL OR needs_review)
);

-- ============================================================================
-- 7. Grants (2-Role Model: migrator owner, qi_app runtime)
-- ============================================================================

REVOKE ALL ON SCHEMA qi FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA qi FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA qi FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA qi FROM PUBLIC;

GRANT USAGE ON SCHEMA qi TO qi_app;
DO $$ DECLARE t record; BEGIN
  FOR t IN SELECT typname FROM pg_type WHERE typnamespace = 'qi'::regnamespace AND typtype IN ('e', 'd') LOOP
    EXECUTE format('GRANT USAGE ON TYPE qi.%I TO qi_app', t.typname);
  END LOOP;
END $$;

GRANT SELECT ON ALL TABLES IN SCHEMA qi TO qi_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA qi TO qi_app;
REVOKE ALL ON label_key_registry FROM qi_app;

DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY[
    'users', 'groups', 'group_members', 'sessions', 'invitations', 'password_reset_tokens',
    'oidc_identities', 'login_backoffs', 'libraries', 'library_grants', 'namespaces',
    'labels', 'label_aliases', 'label_gates', 'label_rules', 'archives', 'archive_revisions',
    'archive_pages', 'archive_locations', 'archive_labels', 'user_archive_state',
    'user_revision_progress', 'user_bookmarks', 'user_favorites', 'user_notes',
    'user_preferences', 'user_archive_reader_settings', 'categories', 'category_archives',
    'jobs', 'job_events', 'js_plugins', 'plugin_configs', 'plugin_secrets', 'plugin_runs',
    'import_sources', 'import_runs', 'import_archive_mappings', 'import_label_mappings',
    'import_category_mappings'
  ] LOOP
    EXECUTE format('GRANT INSERT, UPDATE, DELETE ON qi.%I TO qi_app', t);
  END LOOP;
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

GRANT INSERT ON audit_events TO qi_app;
GRANT EXECUTE ON FUNCTION current_user_id(), publish_revision(uuid, uuid), resume_revision_progress(uuid) TO qi_app;

COMMIT;
