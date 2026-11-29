-- Reproducible PostgreSQL baseline verification script for docs/architecture/schema.postgres.sql
-- Usage:
--   psql -v ON_ERROR_STOP=1 -f docs/architecture/schema.postgres.sql
--   psql -v ON_ERROR_STOP=1 -f tests/sql/verify_baseline.sql

SET search_path = qi, public;

DO $$
DECLARE
  v_admin uuid;
  v_mgr uuid;
  v_user uuid;
  v_grp uuid;
  v_lib uuid;
  v_ns_rating bigint;
  v_lbl_r18 bigint;
  v_lbl_comedy bigint;
  v_lbl_untag bigint;
  v_arc uuid;
  v_rev1 uuid;
  v_rev2 uuid;
  v_cnt integer;
  v_prog qi.user_revision_progress;
  v_err boolean;
BEGIN
  -- 1. Seed users (admin, manager, user) and verify last-admin guard
  INSERT INTO users (login_key, display_name, role) VALUES ('admin', 'Admin', 'admin') RETURNING id INTO v_admin;
  INSERT INTO users (login_key, display_name, role) VALUES ('mgr', 'Manager', 'manager') RETURNING id INTO v_mgr;
  INSERT INTO users (login_key, display_name, role) VALUES ('alice', 'Alice', 'user') RETURNING id INTO v_user;

  v_err := false;
  BEGIN
    UPDATE users SET status = 'disabled' WHERE id = v_admin;
  EXCEPTION WHEN OTHERS THEN
    v_err := true;
  END;
  IF NOT v_err THEN RAISE EXCEPTION 'last active admin disable should have failed'; END IF;

  -- 2. Verify system ':untag' label exists and cannot be deleted
  SELECT id INTO STRICT v_lbl_untag FROM labels WHERE normalized_key = ':untag' AND is_system;
  v_err := false;
  BEGIN
    DELETE FROM labels WHERE id = v_lbl_untag;
  EXCEPTION WHEN OTHERS THEN
    v_err := true;
  END;
  IF NOT v_err THEN RAISE EXCEPTION 'system untag label deletion should have failed'; END IF;

  -- 3. Groups, Library, Grants, Labels, Gates & Rules
  INSERT INTO groups (name_key, display_name) VALUES ('readers', 'Readers') RETURNING id INTO v_grp;
  INSERT INTO group_members (group_id, user_id) VALUES (v_grp, v_user);

  INSERT INTO libraries (name, created_by) VALUES ('Main Library', v_admin) RETURNING id INTO v_lib;
  INSERT INTO library_grants (library_id, group_id, can_manage) VALUES (v_lib, v_grp, false);
  INSERT INTO library_grants (library_id, user_id, can_manage) VALUES (v_lib, v_mgr, true);

  INSERT INTO namespaces (name, name_key) VALUES ('rating', 'rating') RETURNING id INTO v_ns_rating;
  INSERT INTO labels (namespace_id, namespace_key, name, name_key)
    VALUES (v_ns_rating, 'rating', 'R18', 'r18') RETURNING id INTO v_lbl_r18;
  INSERT INTO labels (namespace_id, namespace_key, name, name_key)
    SELECT id, name_key, 'Comedy', 'comedy' FROM namespaces WHERE name_key = '' RETURNING id INTO v_lbl_comedy;

  -- Cross-table canonical/alias collision check
  v_err := false;
  BEGIN
    INSERT INTO label_aliases (label_id, namespace_key, name_key) VALUES (v_lbl_comedy, 'rating', 'r18');
  EXCEPTION WHEN unique_violation THEN
    v_err := true;
  END;
  IF NOT v_err THEN RAISE EXCEPTION 'alias colliding with canonical key should have failed'; END IF;

  -- Gate R18 globally; allow manager, deny nothing extra
  INSERT INTO label_gates (label_id, created_by) VALUES (v_lbl_r18, v_admin);
  INSERT INTO label_rules (user_id, label_id, effect, created_by) VALUES (v_mgr, v_lbl_r18, 'allow', v_admin);

  -- 4. Archive creation -> automatic ':untag' label, publish rev1 (including tall 1200x60000 webtoon!)
  INSERT INTO archives (library_id, title, title_sort) VALUES (v_lib, 'Demo Manga', 'demo manga') RETURNING id INTO v_arc;
  INSERT INTO archive_revisions (archive_id, revision_no, format, manifest_sha256, source_bytes, page_count, budget_checked)
    VALUES (v_arc, 1, 'zip', decode(repeat('ab', 32), 'hex'), 1024, 2, true) RETURNING id INTO v_rev1;
  INSERT INTO archive_pages (archive_id, revision_id, page_no, source_member_key, source_member_index, media_type, width, height, content_sha256)
    VALUES
      (v_arc, v_rev1, 1, '001.jpg', 0, 'image/jpeg', 1200, 60000, decode(repeat('11', 32), 'hex')),
      (v_arc, v_rev1, 2, '002.jpg', 1, 'image/jpeg', 1200, 1800, decode(repeat('22', 32), 'hex'));
  PERFORM publish_revision(v_arc, v_rev1);

  -- Confirm ':untag' is automatically attached
  SELECT count(*) INTO v_cnt FROM archive_labels WHERE archive_id = v_arc AND label_id = v_lbl_untag;
  IF v_cnt <> 1 THEN RAISE EXCEPTION 'new archive must automatically have :untag label'; END IF;

  -- 5. Adding a real label automatically removes ':untag'
  INSERT INTO archive_labels (archive_id, label_id, added_by) VALUES (v_arc, v_lbl_comedy, v_mgr);
  SET CONSTRAINTS archive_labels_reconcile IMMEDIATE;
  SELECT count(*) INTO v_cnt FROM archive_labels WHERE archive_id = v_arc AND label_id = v_lbl_untag;
  IF v_cnt <> 0 THEN RAISE EXCEPTION ':untag must be automatically removed once a real label is added'; END IF;

  -- Removing the last real label automatically restores ':untag'
  DELETE FROM archive_labels WHERE archive_id = v_arc AND label_id = v_lbl_comedy;
  SET CONSTRAINTS archive_labels_reconcile IMMEDIATE;
  SELECT count(*) INTO v_cnt FROM archive_labels WHERE archive_id = v_arc AND label_id = v_lbl_untag;
  IF v_cnt <> 1 THEN RAISE EXCEPTION ':untag must be automatically restored when all real labels are removed'; END IF;

  -- Re-add real label + R18 to verify visibility semantics
  INSERT INTO archive_labels (archive_id, label_id, added_by) VALUES (v_arc, v_lbl_comedy, v_mgr), (v_arc, v_lbl_r18, v_mgr);
  SET CONSTRAINTS archive_labels_reconcile IMMEDIATE;

  -- 6. Verify per-user 'new' + progress carry-over on rev2 append (without locking users)
  PERFORM set_config('app.user_id', v_mgr::text, true);
  v_prog := resume_revision_progress(v_arc);
  UPDATE user_revision_progress SET current_page = 2, furthest_page = 2, row_version = row_version + 1
    WHERE user_id = v_mgr AND archive_id = v_arc AND revision_id = v_rev1;

  -- Publish rev2 with an appended 3rd page
  INSERT INTO archive_revisions (archive_id, revision_no, format, manifest_sha256, source_bytes, page_count, budget_checked)
    VALUES (v_arc, 2, 'zip', decode(repeat('cd', 32), 'hex'), 2048, 3, true) RETURNING id INTO v_rev2;
  INSERT INTO archive_pages (archive_id, revision_id, page_no, source_member_key, source_member_index, media_type, width, height, content_sha256)
    VALUES
      (v_arc, v_rev2, 1, '001.jpg', 0, 'image/jpeg', 1200, 60000, decode(repeat('11', 32), 'hex')),
      (v_arc, v_rev2, 2, '002.jpg', 1, 'image/jpeg', 1200, 1800, decode(repeat('22', 32), 'hex')),
      (v_arc, v_rev2, 3, '003.jpg', 2, 'image/jpeg', 1200, 1800, decode(repeat('33', 32), 'hex'));
  PERFORM publish_revision(v_arc, v_rev2);

  -- Manager's 'new' flag should now be true (seen rev1 != active rev2), and alice has never seen it
  IF NOT EXISTS (
    SELECT 1 FROM archives a
    LEFT JOIN user_archive_state s ON s.archive_id = a.id AND s.user_id = v_mgr
    WHERE a.id = v_arc AND s.seen_revision_id IS DISTINCT FROM a.active_revision_id
  ) THEN RAISE EXCEPTION 'per-user new indicator must trigger on new revision'; END IF;

  -- Open rev2 as manager -> inherits page 2 via hash & clears per-user new
  v_prog := resume_revision_progress(v_arc);
  IF v_prog.current_page <> 2 OR v_prog.continuity <> 'hash' THEN
    RAISE EXCEPTION 'expected progress carry-over to page 2 via hash, got page=%, continuity=%', v_prog.current_page, v_prog.continuity;
  END IF;

  RAISE NOTICE 'Core schema, untag automation, webtoon 1200x60000, last-admin guard, and progress carry-over passed.';
END $$;

-- 7. Verify non-owner FORCE RLS using qi_app role
BEGIN;
SET LOCAL ROLE qi_app;

-- Missing app.user_id must fail closed (0 rows visible)
DO $$
DECLARE v_cnt integer;
BEGIN
  PERFORM set_config('app.user_id', '', true);
  SELECT count(*) INTO v_cnt FROM qi.user_revision_progress;
  IF v_cnt <> 0 THEN RAISE EXCEPTION 'RLS failed: unset app.user_id saw % rows', v_cnt; END IF;
END $$;

-- Alice must not see Manager's progress
DO $$
DECLARE v_alice uuid; v_mgr uuid; v_cnt integer;
BEGIN
  SELECT id INTO STRICT v_alice FROM qi.users WHERE login_key = 'alice';
  SELECT id INTO STRICT v_mgr FROM qi.users WHERE login_key = 'mgr';

  PERFORM set_config('app.user_id', v_alice::text, true);
  SELECT count(*) INTO v_cnt FROM qi.user_revision_progress;
  IF v_cnt <> 0 THEN RAISE EXCEPTION 'RLS failed: alice saw % rows of manager progress', v_cnt; END IF;

  PERFORM set_config('app.user_id', v_mgr::text, true);
  SELECT count(*) INTO v_cnt FROM qi.user_revision_progress;
  IF v_cnt <> 2 THEN RAISE EXCEPTION 'RLS failed: manager expected 2 progress rows, saw %', v_cnt; END IF;

  RAISE NOTICE 'Non-owner qi_app FORCE RLS verification passed.';
END $$;
ROLLBACK;
