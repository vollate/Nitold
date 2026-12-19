package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog"
	"nitold/internal/config"
	"nitold/internal/jobs"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media"
	mc "nitold/internal/media/cache"
)

type cacheBytes struct{}

func (cacheBytes) Render(_ context.Context, b []byte, _ string, _ media.RenderSpec) ([]byte, int, int, string, error) {
	return b, 1, 1, "image/jpeg", nil
}

func TestMaintenanceRoutes(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{PublicBaseURL: "https://test.invalid", RecycleBinRetention: 24 * time.Hour, RateLimitKey: []byte("test"), SessionIdleTTL: time.Hour, SessionAbsoluteTTL: time.Hour, Argon2: config.Argon2Params{MemoryKiB: 32, Iterations: 1}}
	svc, err := auth.NewService(pool, cfg, nil)
	check(err)
	art, err := mc.NewStore(t.TempDir(), 1<<20, "test", nil)
	check(err)
	a := API{Config: cfg, Pool: pool, ACL: authz.NewLoader(pool), Cache: cache.NewAuthCache(time.Minute, nil), Limiter: cache.NewRateLimiter(nil, cfg.RateLimitKey), Auth: svc, Artifacts: art, Jobs: jobs.NewStore(pool, nil)}
	a.Catalog = catalog.NewService(pool, a.ACL, auth.ErrForbidden)
	router := a.Router()
	exec := func(sql string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, sql, args...); check(err) }
	type login struct {
		id          uuid.UUID
		token, csrf string
	}
	user := func(role, name string) login {
		t.Helper()
		id, sid := uuid.New(), uuid.New()
		token, hash, err := auth.GenerateToken()
		check(err)
		csrf, ch, err := auth.GenerateCSRF(sid)
		check(err)
		exec(`INSERT INTO qi.users(id,login_key,display_name,role) VALUES($1,$2,$2,$3)`, id, name, role)
		exec(`INSERT INTO qi.sessions(id,user_id,token_hash,csrf_hash,session_epoch,expires_at,idle_expires_at) VALUES($1,$2,$3,$4,1,now()+interval '1 hour',now()+interval '1 hour')`, sid, id, hash[:], ch[:])
		return login{id, token, csrf}
	}
	admin, manager, reader := user("admin", "admin"), user("manager", "manager"), user("user", "reader")
	lib, readonly := uuid.New(), uuid.New()
	exec(`INSERT INTO qi.libraries(id,name) VALUES($1,'Managed'),($2,'Other')`, lib, readonly)
	exec(`INSERT INTO qi.library_grants(library_id,user_id,can_manage) VALUES($1,$2,true),($1,$3,true),($4,$2,false)`, lib, manager.id, reader.id, readonly)
	call := func(u login, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		if u.token != "" {
			r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: u.token})
			r.Header.Set("Origin", cfg.PublicBaseURL)
			r.Header.Set("X-CSRF-Token", u.csrf)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s %s: got %d %s, want %d", method, path, body, w.Code, w.Body, status)
		}
		return w
	}
	for _, p := range []string{"/cache/stats", "/admin/backup/stats", "/admin/backup/export"} {
		call(login{}, "GET", p, "", 401)
		call(reader, "GET", p, "", 403)
	}
	for _, p := range []string{"/cache/clear", "/jobs/covers"} {
		call(login{}, "POST", p, "{}", 401)
		bad := admin
		bad.csrf = ""
		call(bad, "POST", p, "{}", 403)
	}
	call(manager, "GET", "/admin/backup/export", "", 403)
	call(manager, "GET", "/admin/backup/stats", "", 403)
	call(manager, "GET", "/cache/stats", "", 200)
	call(admin, "GET", "/cache/stats", "", 200)
	noGrant := user("manager", "no-grant")
	call(noGrant, "GET", "/cache/stats", "", 403)
	for _, tc := range []struct{ path, fields string }{{"/cache/clear", `"scope":"thumbs"`}, {"/jobs/covers", `"force":false`}} {
		body := func(id uuid.UUID) string { return `{` + tc.fields + `,"library_id":"` + id.String() + `"}` }
		call(manager, "POST", tc.path, `{`+tc.fields+`}`, 403)
		call(manager, "POST", tc.path, body(uuid.New()), 404)
		call(manager, "POST", tc.path, body(readonly), 403)
		call(reader, "POST", tc.path, body(lib), 403)
	}
	call(manager, "POST", "/cache/clear", `{"scope":"all","library_id":"`+lib.String()+`"}`, 403)
	body := `{"library_id":"` + lib.String() + `"}`
	v := call(manager, "POST", "/jobs/covers", body, 202)
	again := call(manager, "POST", "/jobs/covers", body, 202)
	if v.Body.String() != again.Body.String() {
		t.Fatal("not deduped")
	}
	call(manager, "POST", "/jobs/covers", `{"library_id":"`+lib.String()+`","force":true}`, 202)
	call(admin, "POST", "/jobs/covers", `{}`, 202)
	seed := func(id uuid.UUID) media.RenderSpec {
		t.Helper()
		aid, rev := uuid.New(), uuid.New()
		exec(`INSERT INTO qi.archives(id,library_id,title,title_sort) VALUES($1,$2,'A','a')`, aid, id)
		exec(`INSERT INTO qi.archive_revisions(id,archive_id,revision_no,format,status,source_bytes,page_count,manifest_sha256,published_at,budget_checked) VALUES($1,$2,1,'zip','ready',1,1,decode(repeat('ab',32),'hex'),now(),true)`, rev, aid)
		exec(`UPDATE qi.archives SET active_revision_id=$1,status='ready' WHERE id=$2`, rev, aid)
		spec := media.CoverSpecs(rev, 1)[2]
		_, err := art.GetOrRender(ctx, spec, func(context.Context) ([]byte, string, error) { return []byte("shared"), "image/jpeg", nil }, cacheBytes{})
		check(err)
		return spec
	}
	one, two := seed(lib), seed(readonly)
	call(manager, "POST", "/cache/clear", `{"scope":"thumbs","library_id":"`+lib.String()+`"}`, 200)
	if art.Has(one) || !art.Has(two) {
		t.Fatal("wrong library cleared")
	}
	call(admin, "POST", "/cache/clear", `{"scope":"thumbs"}`, 200)
	if art.Has(two) {
		t.Fatal("cover survived clear")
	}
	call(admin, "POST", "/cache/clear", `{"scope":"bad"}`, 400)
	call(admin, "POST", "/cache/clear", `{"scope":"all"}`, 200)
	stats := call(admin, "GET", "/admin/backup/stats", "", 200)
	var counts map[string]int
	check(json.Unmarshal(stats.Body.Bytes(), &counts))
	if counts["libraries"] != 2 || counts["archives"] != 2 || counts["users"] != 4 {
		t.Fatal(counts)
	}
	for _, format := range []string{"nitold", "lrr"} {
		w := call(admin, "GET", "/admin/backup/export?format="+format+"&library_id="+lib.String(), "", 200)
		h := w.Header()
		if h.Get("Content-Type") != "application/json; charset=utf-8" || !strings.HasPrefix(h.Get("Content-Disposition"), `attachment; filename="`+format+`-backup-`) || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal(h)
		}
		var out struct {
			Archives []any           `json:"archives"`
			Personal json.RawMessage `json:"personal"`
		}
		check(json.Unmarshal(w.Body.Bytes(), &out))
		if len(out.Archives) != 1 || out.Personal != nil {
			t.Fatal(w.Body)
		}
	}
	call(admin, "GET", "/admin/backup/export?format=xml", "", 400)
	call(admin, "GET", "/admin/backup/export?library_id=oops", "", 400)
	t.Run("recycle bin", func(t *testing.T) {
		// Exercise this route group with its own API rate-limit budget.
		previous := a.Limiter
		a.Limiter = cache.NewRateLimiter(nil, cfg.RateLimitKey)
		defer func() { a.Limiter = previous }()
		const path = "/archives/trash"
		var mine, theirs uuid.UUID
		check(pool.QueryRow(ctx, `SELECT id FROM qi.archives WHERE library_id=$1`, lib).Scan(&mine))
		check(pool.QueryRow(ctx, `SELECT id FROM qi.archives WHERE library_id=$1`, readonly).Scan(&theirs))
		single := "/archives/" + mine.String()
		mineBody := `{"archive_ids":["` + mine.String() + `"]}`
		both := `{"archive_ids":["` + mine.String() + `","` + theirs.String() + `"]}`
		call(login{}, "GET", path, "", 401)
		call(reader, "GET", path, "", 403)
		call(manager, "GET", path+"?library_id="+readonly.String(), "", 403)
		call(admin, "GET", path+"?limit=0", "", 400)
		call(admin, "POST", path, `{"archive_ids":[]}`, 400)
		call(reader, "DELETE", single, "", 403)
		call(reader, "DELETE", "/archives/"+theirs.String(), "", 404)
		call(manager, "POST", path, both, 403)
		bad := manager
		bad.csrf = ""
		call(bad, "DELETE", single, "", 403)
		exec(`INSERT INTO qi.jobs(kind,library_id,archive_id,status,lease_owner,lease_until) VALUES('test',$1,$2,'running',gen_random_uuid(),now()+interval '1 minute')`, lib, mine)
		if w := call(manager, "DELETE", single, "", 409); !strings.Contains(w.Body.String(), `"code":"archive_busy"`) {
			t.Fatal(w.Body)
		}
		exec(`DELETE FROM qi.jobs WHERE archive_id=$1`, mine)
		a.locations.entries = map[locationKey]location{{archive: mine}: {}}
		gen := a.Cache.Generation()
		if w := call(manager, "DELETE", single, "", 200); !strings.Contains(w.Body.String(), `"trashed":1`) || a.locations.entries != nil || a.Cache.Generation() == gen {
			t.Fatal(w.Body)
		}
		call(manager, "GET", single, "", 404)
		call(admin, "DELETE", single, "", 404)
		call(admin, "POST", path, `{"archive_ids":["`+theirs.String()+`"]}`, 200)
		var page struct {
			Items   []catalog.TrashedArchive
			Total   int
			Seconds int `json:"retention_seconds"`
		}
		check(json.Unmarshal(call(manager, "GET", path+"?q=a&limit=1", "", 200).Body.Bytes(), &page))
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != mine || page.Items[0].ExpiresAt == nil || page.Seconds != 86400 {
			t.Fatal(page)
		}
		call(manager, "POST", path+"/restore", both, 403)
		call(manager, "POST", path+"/delete", both, 403)
		call(manager, "POST", path+"/empty", "{}", 403)
		call(admin, "POST", path+"/empty", "null", 400)
		if w := call(manager, "POST", path+"/restore", mineBody, 200); !strings.Contains(w.Body.String(), `"restored":1`) {
			t.Fatal(w.Body)
		}
		call(manager, "POST", path, mineBody, 200)
		if w := call(manager, "POST", path+"/delete", mineBody, 200); !strings.Contains(w.Body.String(), `"deleted":1`) {
			t.Fatal(w.Body)
		}
		if w := call(admin, "POST", path+"/empty", "{}", 200); !strings.Contains(w.Body.String(), `"deleted":1`) {
			t.Fatal(w.Body)
		}
	})
	t.Run("missing archive management", func(t *testing.T) {
		const path = "/archives/missing"
		mine, theirs := uuid.New(), uuid.New()
		exec(`insert into qi.archives(id,library_id,title,title_sort,status) values($1,$2,'Mine','mine','missing'),($3,$4,'Other','other','missing')`, mine, lib, theirs, readonly)
		call(reader, "GET", path, "", 403)
		call(noGrant, "GET", path, "", 403)
		call(manager, "GET", path+"?library_id="+readonly.String(), "", 403)
		call(admin, "GET", path+"?limit=0", "", 400)
		call(admin, "GET", path+"?library_id=bad", "", 400)
		page := func(u login, query string, total, count int) {
			t.Helper()
			v := call(u, "GET", path+query, "", 200)
			var out struct {
				Items []catalog.MissingArchive
				Total int
			}
			check(json.Unmarshal(v.Body.Bytes(), &out))
			if out.Total != total || len(out.Items) != count || u == manager && count > 0 && out.Items[0].ID != mine {
				t.Fatal(out)
			}
		}
		page(manager, "?q=MiN", 1, 1)
		page(admin, "?limit=1&offset=5", 2, 0)
		page(admin, "", 2, 2)
		both := `{"archive_ids":["` + mine.String() + `","` + theirs.String() + `"]}`
		call(reader, "POST", path+"/delete", both, 403)
		call(manager, "POST", path+"/delete", both, 403)
		call(admin, "POST", path+"/delete", `{"archive_ids":[]}`, 400)
		call(manager, "POST", path+"/clear", "{}", 403)
		call(reader, "POST", path+"/clear", body, 403)
		call(admin, "POST", path+"/clear", "null", 400)
		call(manager, "POST", path+"/clear", `{"library_id":"`+readonly.String()+`"}`, 403)
		page(manager, "", 1, 1)
		v := call(manager, "POST", path+"/delete", `{"archive_ids":["`+mine.String()+`"]}`, 200)
		if !strings.Contains(v.Body.String(), `"deleted":1`) {
			t.Fatal(v.Body)
		}
		page(manager, "", 0, 0)
		call(manager, "POST", path+"/clear", body, 200)
		call(admin, "POST", path+"/clear", "{}", 200)
		page(admin, "", 0, 0)
	})
}
