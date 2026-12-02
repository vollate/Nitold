package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"quic-image/internal/auth"
	"quic-image/internal/cache"
	"quic-image/internal/jobs/jobstest"
)

func adminRequest(t *testing.T, router http.Handler, admin uuid.UUID, method, path, body string, status int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, principalKey{}, auth.Principal{User: auth.User{ID: admin, Role: "admin"}})
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d %s, want %d (request %q)", method, path, w.Code, w.Body, status, body)
	}
	return w.Body.String()
}

// Exercise the HTTP transaction and cascade as the real runtime role. The
// published archive and another user's FORCE RLS rows are the regression case.
func TestAdminLibraryLifecycle(t *testing.T) {
	ctx := context.Background()
	a := API{Pool: jobstest.Pool(t), Cache: cache.NewAuthCache(0, nil)}
	var admin, lib uuid.UUID
	if err := a.Pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name,role) VALUES('admin','Admin','admin') RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	if err := a.Pool.QueryRow(ctx, `INSERT INTO qi.libraries(name) VALUES('Main') RETURNING id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	_, err := a.Pool.Exec(ctx, `DO $$ DECLARE l uuid; a uuid; r uuid; u uuid; c uuid; BEGIN
 SELECT id INTO STRICT l FROM qi.libraries;
 INSERT INTO qi.users(login_key,display_name) VALUES('reader','Reader') RETURNING id INTO u;
 PERFORM set_config('app.user_id',u::text,true);
 INSERT INTO qi.archives(library_id,title,title_sort) VALUES(l,'Archive','archive') RETURNING id INTO a;
 INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_bytes,page_count,budget_checked,manifest_sha256)
   VALUES(a,1,'folder',42,1,true,decode(repeat('ab',32),'hex')) RETURNING id INTO r;
 INSERT INTO qi.archive_pages(archive_id,revision_id,page_no,source_member_key,media_type,width,height) VALUES(a,r,1,'one.jpg','image/jpeg',2,2);
 PERFORM qi.publish_revision(a,r);
 UPDATE qi.archives SET cover_page_no=1 WHERE id=a;
 INSERT INTO qi.archive_locations(library_id,archive_id,revision_id,storage_root,object_key) VALUES(l,a,r,'root','archive');
 PERFORM qi.resume_revision_progress(a);
 UPDATE qi.user_revision_progress SET current_page=1,furthest_page=1 WHERE archive_id=a;
 INSERT INTO qi.user_bookmarks(user_id,archive_id,revision_id,page_no) VALUES(u,a,r,1);
 INSERT INTO qi.categories(library_id,owner_user_id,visibility,kind,name,name_key) VALUES(l,u,'personal','static','Private','private') RETURNING id INTO c;
 INSERT INTO qi.category_archives(category_id,library_id,archive_id) VALUES(c,l,a);
 INSERT INTO qi.jobs(library_id,kind,status,lease_owner,lease_until) VALUES(l,'scan','running',gen_random_uuid(),now()+interval '1 minute');
 END $$`)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"DELETE FROM qi.archive_pages", "DELETE FROM qi.archive_revisions"} {
		// A custom GUC is writable by qi_app. It must not grant the exception.
		tx, err := a.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `SELECT set_config('qi.deleting_library_id',$1,true)`, lib.String()); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, stmt)
		_ = tx.Rollback(ctx)
		if err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Fatalf("%s: expected immutability guard, got %v", stmt, err)
		}
	}
	router := chi.NewRouter()
	a.adminRoutes(router)
	call := func(method, body string, status int) string {
		t.Helper()
		return adminRequest(t, router, admin, method, "/libraries/"+lib.String(), body, status)
	}
	for _, body := range []string{`{"auto_timestamp_new_archives":null}`, `{"auto_timestamp_new_archives":"true"}`, `{"name":"  "}`, `{"name":null}`, `{"root_path":"/unsafe"}`, `{"root_path":"a/../b"}`, `{"root_path":"` + strings.Repeat("x", 1025) + `"}`} {
		call("PATCH", body, 400)
	}
	a.locations.entries = map[locationKey]location{{}: {}}
	// Archive inserts hold a foreign-key lock until the scan transaction commits.
	// Include root_path in the rename to exercise the explicit SELECT lock, too.
	scanTx, err := a.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer scanTx.Rollback(ctx)
	if _, err := scanTx.Exec(ctx, `SELECT id FROM qi.libraries WHERE id=$1 FOR KEY SHARE`, lib); err != nil {
		t.Fatal(err)
	}
	v := call("PATCH", `{"name":" Edited ","root_path":"relative","default_label_visible":false}`, 200)
	if err := scanTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var out struct {
		ID      uuid.UUID
		Name    string
		Root    string `json:"root_path"`
		Visible *bool  `json:"default_label_visible"`
	}
	if err = json.Unmarshal([]byte(v), &out); err != nil || out.ID != lib || out.Name != "Edited" || out.Root != "relative" || out.Visible == nil || *out.Visible {
		t.Fatal(v)
	}
	if len(a.locations.entries) != 0 {
		t.Fatal("root change left stale locations")
	}
	a.locations.entries = map[locationKey]location{{}: {}}
	gen := a.Cache.Generation()
	if v := call("DELETE", "", 409); strings.TrimSpace(v) != `{"code":"library_busy","message":"Conflict"}` {
		t.Fatal(v)
	}
	if a.Cache.Generation() != gen {
		t.Fatal("failed delete invalidated policies")
	}
	if _, err = a.Pool.Exec(ctx, `UPDATE qi.jobs SET status='queued',lease_owner=NULL,lease_until=NULL`); err != nil {
		t.Fatal(err)
	}
	if v := call("DELETE", "", 204); v != "" {
		t.Fatal(v)
	}
	if len(a.locations.entries) != 0 || a.Cache.Generation() == gen {
		t.Fatal("delete did not invalidate caches")
	}
	call("DELETE", "", 404)
	call("PATCH", `{"name":"Missing"}`, 404)
	var count int
	if err = a.Pool.QueryRow(ctx, `SELECT count(*) FROM qi.audit_events WHERE actor_user_id=$1 AND object_type='library' AND object_id=$2 AND library_id IS NULL AND action IN ('library.update','library.delete')`, admin, lib.String()).Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit count: %d, %v", count, err)
	}
	// Query as the owner of the personal rows, not the deleting admin.
	var reader uuid.UUID
	err = a.Pool.QueryRow(ctx, `SELECT id FROM qi.users WHERE login_key='reader'`).Scan(&reader)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT set_config('app.user_id',$1,true)`, reader.String()); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"libraries", "jobs", "archives", "archive_locations", "archive_revisions", "archive_pages", "user_archive_state", "user_revision_progress", "user_bookmarks", "categories", "category_archives"} {
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM qi.`+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count: %d, %v", table, count, err)
		}
	}
}

func TestAdminRename(t *testing.T) {
	ctx := context.Background()
	a := API{Pool: jobstest.Pool(t), Cache: cache.NewAuthCache(0, nil)}
	insert := func(stmt string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := a.Pool.QueryRow(ctx, stmt).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	admin := insert(`INSERT INTO qi.users(login_key,display_name,role) VALUES('admin','Admin','admin') RETURNING id`)
	router := chi.NewRouter()
	a.adminRoutes(router)
	patch := func(path, body string, status int) map[string]string {
		t.Helper()
		raw := adminRequest(t, router, admin, "PATCH", path, body, status)
		var out map[string]string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		if code, ok := map[int]string{400: "invalid_request", 404: "not_found", 409: "conflict"}[status]; ok && out["code"] != code {
			t.Fatalf("got %s, want %s", raw, code)
		}
		return out
	}
	invalid := []string{`{}`, `null`, `{"name":null}`, `{"name":""}`, `{"name":" \t "}`, `{"name":false}`, `{"name":"ok","extra":true}`, `{"name":"a\u0000b"}`, "{\"name\":\"\xff\"}", `{"name":"` + strings.Repeat("界", 201) + `"}`}
	user := insert(`INSERT INTO qi.users(login_key,display_name) VALUES('reader','Reader') RETURNING id`)
	path := "/users/" + user.String()
	token := [32]byte{1}
	end := time.Now().Add(time.Hour)
	a.Cache.PutSession(token, cache.SessionEntry{UserID: user, DisplayName: "Reader", ExpiresAt: end, IdleExpiresAt: end}, a.Cache.Generation())
	for _, body := range invalid {
		patch(path, body, 400)
	}
	patch("/users/"+uuid.NewString(), `{"name":"Missing"}`, 404)
	if _, ok := a.Cache.GetSession(token); !ok {
		t.Fatal("expected cached session before rename")
	}
	newName := strings.Repeat("界", 200)
	u := patch(path, `{"name":" `+newName+` "}`, 200)
	if u["id"] != user.String() || u["name"] != newName || u["login"] != "reader" || u["role"] != "user" || u["status"] != "active" {
		t.Fatal(u)
	}
	if _, ok := a.Cache.GetSession(token); ok {
		t.Fatal("renamed user's stale session is still cached")
	}
	group := insert(`INSERT INTO qi.groups(name_key,display_name) VALUES('old','Old') RETURNING id`)
	insert(`INSERT INTO qi.groups(name_key,display_name) VALUES('taken','Taken') RETURNING id`)
	path = "/groups/" + group.String()
	for _, body := range invalid {
		patch(path, body, 400)
	}
	// Case folding expands each sharp S to two runes in the normalized key.
	patch(path, `{"name":"`+strings.Repeat("ß", 65)+`"}`, 400)
	patch(path, `{"name":"ＴＡＫＥＮ"}`, 409)
	patch("/groups/"+uuid.NewString(), `{"name":"Missing"}`, 404)
	g := patch(path, `{"name":"  Straße  "}`, 200)
	if g["id"] != group.String() || g["display_name"] != "Straße" || g["name_key"] != "strasse" {
		t.Fatal(g)
	}
	for kind, id := range map[string]uuid.UUID{"user": user, "group": group} {
		var count int
		if err := a.Pool.QueryRow(ctx, `SELECT count(*) FROM qi.audit_events WHERE actor_user_id=$1 AND action=$2 AND object_type=$3 AND object_id=$4 AND outcome='allowed'`, admin, kind+".update", kind, id.String()).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s audit count: %d, %v", kind, count, err)
		}
	}
}
