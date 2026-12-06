package integration

import (
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"nitold/internal/app"
)

// Exercise the real middleware (session, CSRF and rate limiter), primary ACL
// loader and FORCE RLS under the runtime login, in a disposable database.
func TestArchiveBatchAPI(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("requires integration PostgreSQL and Redis")
	}
	ctx := t.Context()
	cfg, _ := database(t, owner, redis)
	a, err := app.New(ctx, cfg)
	check(t, err)
	defer a.Close()
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	_, err = a.Auth.BootstrapAdmin(ctx, "admin", "Admin", "secret")
	check(t, err)
	boss := h.login("admin")
	uid := h.post("admin/users", 201, obj{"login": "mgr", "name": "Manager", "role": "manager", "password": "secret"}, boss)["id"].(string)
	mgr := h.login("mgr")
	lib := h.post("admin/libraries", 201, obj{"name": "First"}, boss)["id"].(string)
	other := h.post("admin/libraries", 201, obj{"name": "Other"}, boss)["id"].(string)
	grant := func(lib string, manage bool) {
		h.post("admin/libraries/"+lib+"/grants", 204, obj{"user_id": uid, "can_manage": manage}, boss)
	}
	grant(lib, true)
	rid := h.post("admin/users", 201, obj{"login": "reader", "name": "Reader", "role": "user", "password": "secret"}, boss)["id"]
	h.post("admin/libraries/"+lib+"/grants", 204, obj{"user_id": rid}, boss)
	reader := h.login("reader")
	ids := make([]uuid.UUID, 200)
	for i := range ids {
		ids[i] = publishSample(t, a.Pool, uuid.MustParse(lib))
	}
	outside := publishSample(t, a.Pool, uuid.MustParse(other))
	pair := ids[:2]
	mixed := []uuid.UUID{ids[0], outside}
	total := func(q string, s session, want float64) {
		t.Helper()
		assertFields(t, h.get("archives?q="+url.QueryEscape(q), s), obj{"total": want})
	}
	labels := func(sel []uuid.UUID, add, remove []string, status int) {
		t.Helper()
		v := h.post("archives/batch-labels", status, obj{"archive_ids": sel, "add_labels": add, "remove_labels": remove}, mgr)
		if status == 200 {
			assertFields(t, v, obj{"updated": float64(len(sel))})
		}
	}
	labels(mixed, []string{"artist:wont-commit"}, nil, 404)
	grant(other, false)
	labels(mixed, []string{"artist:wont-commit"}, nil, 403)
	labels(pair, []string{"artist:wont-commit", ":untag"}, nil, 400)
	total("artist:wont-commit", boss, 0)
	// A cached manage grant must not survive revocation on the primary.
	h.get("archives", mgr)
	_, err = a.Pool.Exec(ctx, `UPDATE qi.library_grants SET can_manage=false WHERE library_id=$1 AND user_id=$2`, lib, uid)
	check(t, err)
	labels(pair, []string{"artist:wont-commit"}, nil, 403)
	grant(lib, true)
	labels(pair, []string{"old"}, nil, 200)
	labels(pair, []string{"artist:a_b", "parody:touhou project"}, []string{"old"}, 200)
	total(":old", boss, 0)
	var audits int
	check(t, a.Pool.QueryRow(ctx, `SELECT count(*) FROM qi.audit_events WHERE actor_user_id=$1 AND action='archive.batch_update'`, uid).Scan(&audits))
	if audits != 2 {
		t.Fatalf("got %d batch audits for 2 successful calls", audits)
	}
	total(`artist:a_?, "parody:touhou project"$, pages:>=1, -(read:>0 OR pages:<1)`, mgr, 2)

	set := func(route, key string, value any, sel []uuid.UUID, status int) {
		t.Helper()
		v := h.mutate("PUT", "archives/batch-"+route, status, obj{"archive_ids": sel, key: value}, reader)
		if status == 200 {
			assertFields(t, v, obj{"updated": float64(len(sel))})
		}
	}
	set("favorite", "is_favorite", true, ids, 200)
	total("favorite:true", reader, 200)
	total("favorite:true", boss, 0)
	set("favorite", "is_favorite", false, ids, 200)
	set("read-status", "read_status", "in_progress", pair, 200)
	assertFields(t, h.get("archives/"+ids[0].String(), reader), obj{"read_status": "in_progress"})
	set("read-status", "read_status", "unread", pair, 200)
	set("favorite", "is_favorite", true, append(append([]uuid.UUID(nil), ids...), outside), 400)
	h.call("PUT", "/api/v1/archives/batch-favorite", 403, obj{"archive_ids": pair, "is_favorite": true}, session{reader.cookie, ""}, h.origin)

	category := func(name, kind, vis, q string, enabled bool, s session) obj {
		return h.post("categories", 201, obj{"library_id": lib, "kind": kind, "visibility": vis, "name": name, "enabled": enabled, "query": q}, s)
	}
	cat := category("Series", "static", "shared", "", true, boss)["id"].(string)
	items := "categories/" + cat + "/archives"
	sel := obj{"archive_ids": pair}
	h.post(items, 200, sel, mgr)
	for _, c := range []obj{category("Private", "static", "personal", "", true, boss), category("Disabled", "static", "global", "", false, boss)} {
		h.post("categories/"+c["id"].(string)+"/archives", 200, sel, boss)
	}
	counts := func(want float64) {
		t.Helper()
		v := h.post("categories/memberships", 200, sel, mgr)["counts"].(obj)
		if !reflect.DeepEqual(v, obj{cat: want}) {
			t.Fatal("membership scope", v)
		}
	}
	counts(2)
	h.post(items+"/remove", 404, sel, reader) // readable shared category, no edit grant
	h.post(items+"/remove", 404, obj{"archive_ids": mixed}, boss)
	counts(2)
	for i, want := range []float64{1, 0} {
		v := h.post(items+"/remove", 200, obj{"archive_ids": []uuid.UUID{ids[1], ids[2]}}, mgr)
		assertFields(t, v, obj{"removed": want})
		if i == 0 {
			counts(1)
		}
	}
	h.post(items, 200, sel, mgr)

	// Populate current_page (read_status alone must not affect read:).
	res := "archives/" + ids[0].String()
	opened := h.post(res+"/open", 200, nil, reader)
	h.mutate("PUT", res+"/progress", 200, obj{"revision_id": opened["revision_id"], "row_version": opened["row_version"], "current_page": 1}, reader)
	q := `pages:<=1, read:>0, "parody:touhou project"$`
	total(q, reader, 1)
	total(q, boss, 0)
	dyn := category("Started albums", "dynamic", "personal", q, true, reader)
	dpath := "categories/" + dyn["id"].(string)
	assertFields(t, dyn, obj{"archive_count": 1.})
	text := dyn["query_text"].(string)
	total(text, reader, 1)
	total("category:"+dyn["id"].(string), reader, 1)
	v := h.mutate("PATCH", dpath, 200, obj{"query": text, "row_version": dyn["row_version"]}, reader)
	if !reflect.DeepEqual(v["query_ast"], dyn["query_ast"]) || v["query_text"] != text {
		t.Fatal("edit changed predicate", v)
	}
	assertFields(t, h.get(dpath+"/archives", reader), obj{"total": 1.})
	found := false
	for _, row := range h.get("categories", reader)["items"].([]any) {
		c := row.(obj)
		if c["id"] == dyn["id"] {
			found = true
			assertFields(t, c, obj{"query_text": text, "archive_count": 1.})
		}
	}
	if !found {
		t.Fatal("missing dynamic category")
	}
	counts(2)

	// Hide one member using a label gate, without an API cache invalidation.
	h.post("archives/batch-labels", 200, obj{"archive_ids": ids[:1], "add_labels": []string{"restricted"}}, boss)
	_, err = a.Pool.Exec(ctx, `INSERT INTO qi.label_gates(library_id,label_id) SELECT $1,id FROM qi.labels WHERE normalized_key=':restricted'`, lib)
	check(t, err)
	counts(1)
	h.post(items+"/remove", 404, sel, mgr)
	counts(1)
	labels(pair, []string{"artist:wont-commit"}, nil, 404)
	set("favorite", "is_favorite", true, pair, 404)
	set("read-status", "read_status", "read", pair, 404)
	assertFields(t, h.get("archives/"+ids[1].String(), reader), obj{"read_status": "unread", "is_favorite": false})
	total("artist:wont-commit", boss, 0)
}
