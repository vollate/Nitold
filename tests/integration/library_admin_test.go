package integration

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/app"
	"nitold/internal/storage/pg"
)

type libraryFixture struct{ lib, arc, file string }

// Use the offline observer for assertions only: an empty result on the app
// connection could simply mean that FORCE RLS hid another user's rows.
// Filter by the saved IDs, not joins to parents that are about to disappear.
func librarySnapshot(t *testing.T, observer *pgxpool.Pool, f libraryFixture, deleted bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, s := range []struct {
		table, column, id string
		count             int
	}{
		{"libraries", "id", f.lib, 1}, {"archives", "library_id", f.lib, 1},
		{"archive_revisions", "archive_id", f.arc, 1}, {"archive_pages", "archive_id", f.arc, 3},
		{"archive_locations", "library_id", f.lib, 1}, {"archive_labels", "archive_id", f.arc, 1},
		{"library_grants", "library_id", f.lib, 3}, {"label_gates", "library_id", f.lib, 1},
		{"label_rules", "library_id", f.lib, 2}, {"jobs", "library_id", f.lib, 1},
		{"categories", "library_id", f.lib, 3}, {"category_archives", "library_id", f.lib, 3},
		{"user_archive_state", "archive_id", f.arc, 2}, {"user_revision_progress", "archive_id", f.arc, 2},
		{"user_bookmarks", "archive_id", f.arc, 2}, {"user_favorites", "archive_id", f.arc, 2},
		{"user_notes", "archive_id", f.arc, 2},
	} {
		q := fmt.Sprintf(`SELECT count(*), coalesce(jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r)), '[]')::text FROM qi.%s r WHERE %s=$1`, s.table, s.column)
		var n int
		var rows string
		check(t, observer.QueryRow(t.Context(), q, s.id).Scan(&n, &rows))
		if deleted {
			s.count = 0
		}
		if n != s.count {
			t.Fatalf("%s %s=%s: got %d rows, want %d", s.table, s.column, s.id, n, s.count)
		}
		out[s.table] = rows
	}
	return out
}

func TestLibraryAdmin(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("run tests/integration/verify-docker.sh")
	}
	ctx := t.Context()
	cfg, observerURL := database(t, owner, redis)
	cfg.LibraryRoot = t.TempDir()
	observer, err := pg.NewPool(ctx, observerURL)
	check(t, err)
	defer observer.Close()
	a, err := app.New(ctx, cfg) // runtimePool rejects owner/superuser/BYPASSRLS logins
	check(t, err)
	defer a.Close()
	var forced bool
	check(t, a.Pool.QueryRow(ctx, `SELECT count(*)=7 AND bool_and(relrowsecurity AND relforcerowsecurity AND row_security_active(oid))
		FROM pg_class WHERE relnamespace='qi'::regnamespace AND relname IN ('user_archive_state','user_revision_progress','user_bookmarks','user_favorites','user_notes','categories','category_archives')`).Scan(&forced))
	if !forced {
		t.Fatal("expected active FORCE RLS on personal and category tables")
	}
	admin, err := a.Auth.BootstrapAdmin(ctx, "admin", "Admin", "secret")
	check(t, err)
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	ready, _ := h.call("GET", "/readyz", 200, nil, session{}, "")
	assertFields(t, ready, obj{"redis": "ok"})
	boss := h.login("admin")
	create := func(name, role string) (session, string) {
		id := h.post("admin/users", 201, obj{"name": name, "login": name, "role": role, "password": "secret"}, boss)["id"].(string)
		return h.login(name), id
	}
	alice, aliceID := create("alice", "user")
	mgr, mgrID := create("manager", "manager")
	_, cbz := comics(t, t.TempDir())
	untag := h.untagLabelID(boss)
	seed := func(name string) libraryFixture {
		t.Helper()
		dir := filepath.Join(cfg.LibraryRoot, name)
		check(t, os.Mkdir(dir, 0700))
		file := filepath.Join(dir, name+".cbz")
		check(t, os.WriteFile(file, cbz, 0600))
		created := h.post("admin/libraries", 201, obj{"name": name, "root_path": name, "auto_timestamp_new_archives": name == "B"}, boss)
		assertFields(t, created, obj{"auto_timestamp_new_archives": name == "B"})
		lib := created["id"].(string)
		if name == "B" {
			// Turn off automatic stamps before seeding the single-label ACL fixture.
			change := obj{"auto_timestamp_new_archives": false}
			assertFields(t, h.mutate("PATCH", "admin/libraries/"+lib, 200, change, boss), change)
		}
		for _, id := range []string{admin.ID.String(), aliceID, mgrID} {
			h.post("admin/libraries/"+lib+"/grants", 204, obj{"user_id": id, "can_manage": id == mgrID}, boss)
		}
		assertFields(t, h.post("libraries/"+lib+"/scan", 200, nil, boss), obj{"created": 1., "failed": 0.})
		var arc, rev string
		check(t, a.Pool.QueryRow(ctx, `SELECT a.id,r.id FROM qi.archives a JOIN qi.archive_revisions r ON r.id=a.active_revision_id
			WHERE a.library_id=$1 AND a.status='ready' AND r.status='ready'`, lib).Scan(&arc, &rev))
		res := "archives/" + arc
		assertUntagged(t, h.get(res, boss))
		// The assigned label deliberately has no explicit rule: its visibility
		// must track the PATCHed default, independent of the seeded :untag ACLs.
		h.mutate("PATCH", res, 200, obj{"add_labels": []string{"artist:test"}}, boss)
		h.post("admin/label-gates", 204, obj{"label_id": untag, "library_id": lib}, boss)
		for _, uid := range []uuid.UUID{admin.ID, uuid.MustParse(aliceID)} {
			h.post("admin/label-rules", 204, obj{"label_id": untag, "library_id": lib, "user_id": uid, "effect": "allow"}, boss)
			check(t, pg.WithUserTx(ctx, a.Pool, uid, func(tx pgx.Tx) error {
				// Seed under each actual RLS principal without flooding the HTTP rate limiter.
				var batch pgx.Batch
				batch.Queue(`INSERT INTO qi.user_archive_state(user_id,archive_id,seen_revision_id) VALUES($1,$2,$3)`, uid, arc, rev)
				batch.Queue(`INSERT INTO qi.user_revision_progress(user_id,archive_id,revision_id,current_page,furthest_page) VALUES($1,$2,$3,2,3)`, uid, arc, rev)
				batch.Queue(`INSERT INTO qi.user_bookmarks(user_id,archive_id,revision_id,page_no) VALUES($1,$2,$3,2)`, uid, arc, rev)
				batch.Queue(`INSERT INTO qi.user_favorites(user_id,archive_id) VALUES($1,$2)`, uid, arc)
				batch.Queue(`INSERT INTO qi.user_notes(user_id,archive_id,body) VALUES($1,$2,'test note')`, uid, arc)
				visibilities := []string{"personal"}
				if uid == admin.ID {
					visibilities = append(visibilities, "shared")
				}
				for _, visibility := range visibilities {
					cat := uuid.New()
					batch.Queue(`INSERT INTO qi.categories(id,library_id,owner_user_id,visibility,kind,name,name_key) VALUES($1,$2,$3,$4,'static','Books','books')`, cat, lib, uid, visibility)
					batch.Queue(`INSERT INTO qi.category_archives(category_id,library_id,archive_id) VALUES($1,$2,$3)`, cat, lib, arc)
				}
				return tx.SendBatch(ctx, &batch).Close()
			}))
		}
		return libraryFixture{lib, arc, file}
	}
	target, control := seed("A"), seed("B")
	_, err = a.Pool.Exec(ctx, `INSERT INTO qi.jobs(library_id,kind,status,finished_at) VALUES($1,'library.scan','succeeded',now())`, control.lib)
	check(t, err)
	before := librarySnapshot(t, observer, control, false)
	path := "admin/libraries/" + target.lib
	for _, s := range []session{mgr, alice} {
		h.mutate("PATCH", path, 403, obj{"name": "forbidden"}, s)
		h.mutate("DELETE", path, 403, nil, s)
	}
	h.get("archives/"+target.arc, alice) // warm the policy before the update
	patch := obj{"name": "Renamed A", "default_label_visible": false, "auto_timestamp_new_archives": true}
	assertFields(t, h.mutate("PATCH", path, 200, patch, boss), patch)
	for _, list := range []string{"admin/libraries", "libraries"} {
		var found bool
		for _, item := range h.get(list, boss)["items"].([]any) {
			if row := item.(obj); row["id"] == target.lib {
				found = true
				assertFields(t, row, patch)
			}
		}
		if !found {
			t.Fatalf("patched library missing from %s", list)
		}
	}
	h.fetch("/api/v1/archives/"+target.arc, alice, 404, "")
	h.get("archives/"+control.arc, alice)

	var job string
	check(t, a.Pool.QueryRow(ctx, `INSERT INTO qi.jobs(library_id,kind,status,lease_owner,lease_until) VALUES($1,'library.scan','running',gen_random_uuid(),now()+interval '1 hour') RETURNING id`, target.lib).Scan(&job))
	assertUnchanged := func(f libraryFixture, want map[string]string) {
		t.Helper()
		for table, rows := range librarySnapshot(t, observer, f, false) {
			if rows != want[table] {
				t.Errorf("unexpected change to %s rows for library %s", table, f.lib)
			}
		}
	}
	busy := librarySnapshot(t, observer, target, false)
	assertFields(t, h.mutate("DELETE", path, 409, nil, boss), obj{"code": "library_busy"})
	assertUnchanged(target, busy)
	_, err = a.Pool.Exec(ctx, `UPDATE qi.jobs SET status='succeeded',finished_at=now(),lease_owner=NULL,lease_until=NULL WHERE id=$1`, job)
	check(t, err)
	h.mutate("DELETE", path, 204, nil, boss)
	librarySnapshot(t, observer, target, true)
	assertUnchanged(control, before)
	h.get("archives/"+control.arc, alice)
	for _, f := range []libraryFixture{target, control} {
		got, err := os.ReadFile(f.file)
		check(t, err)
		if !bytes.Equal(got, cbz) {
			t.Errorf("original CBZ changed: %s", f.file)
		}
	}
}

func TestScanInvalidatesLabelDictionary(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("requires test PostgreSQL and Redis")
	}
	ctx := t.Context()
	cfg, _ := database(t, owner, redis)
	cfg.LibraryRoot = t.TempDir()
	comics(t, cfg.LibraryRoot)
	a, err := app.New(ctx, cfg)
	check(t, err)
	defer a.Close()
	_, err = a.Auth.BootstrapAdmin(ctx, "admin", "Admin", "secret")
	check(t, err)
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	boss := h.login("admin")
	lib := h.post("admin/libraries", 201, obj{"name": "Stamped", "root_path": "main/folder-b", "auto_timestamp_new_archives": true}, boss)["id"].(string)
	h.get("admin/labels", boss)
	var cached []obj
	check(t, a.Redis.GetJSON(ctx, a.Redis.LabelsDictKey(), &cached))
	for _, label := range cached {
		if label["namespace"] == "date_added" {
			t.Fatal("timestamp already present before scan")
		}
	}
	assertFields(t, h.post("libraries/"+lib+"/scan", 200, nil, boss), obj{"created": 1., "failed": 0.})
	for _, item := range h.get("admin/labels", boss)["items"].([]any) {
		if strings.HasPrefix(item.(obj)["normalized_key"].(string), "date_added:") {
			return
		}
	}
	t.Fatal("admin dictionary missing new timestamp after scan")
}

func TestAdminPeopleRename(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("run tests/integration/verify-docker.sh")
	}
	cfg, _ := database(t, owner, redis)
	a, err := app.New(t.Context(), cfg)
	check(t, err)
	defer a.Close()
	_, err = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, err)
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	boss := h.login("admin")
	uid := h.post("admin/users", 201, obj{"login": "alice", "name": "Alice", "role": "user", "password": "secret"}, boss)["id"].(string)
	alice := h.login("alice")
	users := "admin/users/" + uid
	h.mutate("PATCH", users, 403, obj{"name": "Not allowed"}, alice)
	// Warm the read cache; immediately reuse this exact cookie after the admin write.
	assertFields(t, h.get("auth/me", alice), obj{"id": uid, "name": "Alice"})
	want := obj{"id": uid, "login": "alice", "name": "Reader Alice", "role": "user", "status": "active"}
	assertFields(t, h.mutate("PATCH", users, 200, obj{"name": "Reader Alice"}, boss), want)
	assertFields(t, h.get("auth/me", alice), want)

	gid := h.post("admin/groups", 201, obj{"name": "Readers"}, boss)["id"].(string)
	other := h.post("admin/groups", 201, obj{"name": "Authors"}, boss)["id"].(string)
	groups := "admin/groups/" + gid
	h.mutate("PATCH", groups, 403, obj{"name": "Editors"}, alice)
	assertFields(t, h.mutate("PATCH", groups, 200, obj{"name": "Editors"}, boss), obj{"id": gid, "display_name": "Editors", "name_key": "editors"})
	assertFields(t, h.mutate("PATCH", "admin/groups/"+other, 409, obj{"name": "EDITORS"}, boss), obj{"code": "conflict"})
}
