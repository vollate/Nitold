// Set NITOLD_TEST_DATABASE_URL (offline admin) and NITOLD_TEST_REDIS_URL to disposable
// services. Only generated database names are migrated/dropped. Optionally pass
// NITOLD_TEST_APP_DATABASE_URL; otherwise we provision a temporary qi_app member.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/app"
	"nitold/internal/auth"
	"nitold/internal/config"
	"nitold/internal/storage/pg"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestM0(t *testing.T) {
	admin, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if admin == "" || redis == "" {
		t.Skip("set NITOLD_TEST_DATABASE_URL and NITOLD_TEST_REDIS_URL for live M0 verification")
	}
	t.Run("HTTP", func(t *testing.T) { cfg, _ := database(t, admin, redis); testHTTP(t, cfg) })
	t.Run("Baseline_ACL_RLS", func(t *testing.T) {
		cfg, owner := database(t, admin, redis)
		// psql sends the verifier's statements separately, so its final RLS
		// ROLLBACK does not also roll back the initial committed seed block.
		u, err := url.Parse(owner)
		check(t, err)
		pw, hasPassword := u.User.Password()
		u.User = url.User(u.User.Username())
		cmd := exec.CommandContext(t.Context(), "psql", "-X", "-d", u.String(), "-v", "ON_ERROR_STOP=1", "-f", "../sql/verify_baseline.sql")
		if hasPassword {
			cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("baseline: %v: %s", err, out)
		}
		pool, err := pg.NewPool(t.Context(), cfg.DatabaseURL)
		check(t, err)
		defer pool.Close()
		testACL(t, pool)
		testRLS(t, pool)
	})
	t.Run("Redis", func(t *testing.T) { testRedis(t, redis) })
}

func database(t *testing.T, admin, redis string) (config.Config, string) {
	t.Helper()
	ctx := t.Context()
	root, err := pg.NewPool(ctx, admin)
	check(t, err)
	t.Cleanup(root.Close)
	name := "nitold_m0_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = root.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0")
	check(t, err)
	cleanup := func(sql string) {
		t.Cleanup(func() {
			_, err := root.Exec(context.Background(), sql)
			if err != nil {
				t.Error(err)
			}
		})
	}
	cleanup("DROP DATABASE " + name)
	u, err := url.Parse(admin)
	check(t, err)
	u.Path = "/" + name
	check(t, pg.RunMigrations(ctx, u.String()))
	owner := u.String()
	if raw := os.Getenv("NITOLD_TEST_APP_DATABASE_URL"); raw != "" {
		u, err = url.Parse(raw)
		check(t, err)
		u.Path = "/" + name
	} else {
		role := name + "_app"
		pw := uuid.NewString()
		_, err = root.Exec(ctx, "CREATE ROLE "+role+" LOGIN IN ROLE qi_app PASSWORD '"+pw+"'")
		check(t, err)
		cleanup("DROP ROLE " + role)
		u.User = url.UserPassword(role, pw)
	}
	return config.Config{CacheDir: t.TempDir(), CacheQuotaBytes: 1 << 26, NodeID: "test", DatabaseURL: u.String(), RedisURL: redis, DeploymentID: uuid.New(), RateLimitKey: []byte(uuid.NewString()), AuthCacheTTL: time.Minute, RedisOpTimeout: 25 * time.Millisecond, SessionAbsoluteTTL: time.Hour, SessionIdleTTL: time.Hour, PublicBaseURL: "https://reader.test", CookieSecure: true, Argon2: config.Argon2Params{MemoryKiB: 1024, Iterations: 1}}, owner
}

type session struct {
	cookie *http.Cookie
	csrf   string
}

type apiTest struct {
	t            *testing.T
	base, origin string
	client       *http.Client
}

type obj = map[string]any

func (h apiTest) call(method, path string, status int, body obj, s session, origin string) (obj, []*http.Cookie) {
	h.t.Helper()
	var b bytes.Buffer
	if body != nil {
		check(h.t, json.NewEncoder(&b).Encode(body))
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.base+path, &b)
	check(h.t, err)
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if s.cookie != nil {
		req.AddCookie(s.cookie)
		req.Header.Set("X-CSRF-Token", s.csrf)
	}
	res, err := h.client.Do(req)
	check(h.t, err)
	defer res.Body.Close()
	var out obj
	if res.StatusCode != 204 {
		check(h.t, json.NewDecoder(res.Body).Decode(&out))
	}
	if res.StatusCode != status {
		h.t.Fatalf("%s %s: got %d, want %d (code %v)", method, path, res.StatusCode, status, out["code"])
	}
	if status >= 400 && (out["code"] == nil || out["message"] == nil) {
		h.t.Fatal("invalid error envelope")
	}
	return out, res.Cookies()
}

func (h apiTest) post(path string, status int, in obj, s session) obj {
	h.t.Helper()
	out, _ := h.call("POST", "/api/v1/"+path, status, in, s, h.origin)
	return out
}

func (h apiTest) login(login string) session {
	h.t.Helper()
	out, c := h.call("POST", "/api/v1/auth/login", 200, obj{"login": login, "password": "secret"}, session{}, h.origin)
	if len(c) != 1 || c[0].Name != "__Host-nitold_session" || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Domain != "" || c[0].Path != "/" {
		h.t.Fatal("session cookie attributes")
	}
	return session{c[0], out["csrf_token"].(string)}
}

func testHTTP(t *testing.T, c config.Config) {
	ctx := t.Context()
	a, err := app.New(ctx, c)
	check(t, err)
	defer a.Close()
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	h := apiTest{t, ts.URL, c.PublicBaseURL, ts.Client()}
	ready, _ := h.call("GET", "/readyz", 200, nil, session{}, "")
	if ready["redis"] != "ok" {
		t.Fatal(ready)
	}
	admin, err := a.Auth.BootstrapAdmin(ctx, "admin", "Admin", "secret")
	check(t, err)
	_, err = a.Auth.BootstrapAdmin(ctx, "other", "Other", "secret")
	if !errors.Is(err, auth.ErrBootstrapAlreadyDone) {
		t.Fatal("repeat bootstrap", err)
	}
	boss := h.login("admin")
	system, _ := h.call("GET", "/api/v1/admin/system", 200, nil, boss, "")
	if tls := system["tls"].(obj); len(tls) != 1 || tls["enabled"] != false {
		t.Fatal(tls)
	}
	assertFields(t, h.post("admin/system/tls-reload", 400, nil, boss), obj{"code": "invalid_request"})
	h.call("PATCH", "/api/v1/admin/users/"+admin.ID.String()+"/disable", 409, nil, boss, h.origin)
	group := h.post("admin/groups", 201, obj{"name": "Readers"}, boss)["id"].(string)
	lib := h.post("admin/libraries", 201, obj{"name": "A"}, boss)["id"].(string)
	reg := obj{"name": "Reader", "login": "reader", "password": "secret"}
	h.post("auth/register", 400, reg, session{})
	reg["token"] = h.post("admin/invitations", 201, obj{"role": "user", "group_id": group, "email_key": "reader", "expires_at": time.Now().Add(time.Hour)}, boss)["token"]
	uid := h.post("auth/register", 201, reg, session{})["id"].(string)
	h.post("auth/register", 400, reg, session{})
	reader := h.login("reader")
	me := func(status int, s session) { t.Helper(); h.call("GET", "/api/v1/auth/me", status, nil, s, "") }
	me(200, reader)
	h.post("admin/groups", 403, obj{"name": "X"}, reader)
	h.call("POST", "/api/v1/auth/logout", 403, nil, session{reader.cookie, ""}, h.origin)
	h.call("POST", "/api/v1/auth/logout", 403, nil, reader, "https://other.test")
	me(200, reader)
	list := "/api/v1/libraries/" + lib + "/archives"
	h.call("GET", list, 404, nil, reader, "")
	h.post("admin/libraries/"+lib+"/grants", 204, obj{"group_id": group}, boss)
	sample := publishSample(t, a.Pool, uuid.MustParse(lib))
	assertList := func(visible bool) {
		t.Helper()
		out, _ := h.call("GET", list, 200, nil, reader, "")
		items, ok := out["archives"].([]any)
		if !ok || (visible && (len(items) != 1 || items[0].(obj)["id"] != sample.String())) || (!visible && len(items) != 0) {
			t.Fatalf("unexpected archive list: %v", out)
		}
	}
	assertList(true)
	h.call("GET", "/api/v1/libraries/"+uuid.NewString()+"/archives", 404, nil, boss, "")
	var label int64
	check(t, a.Pool.QueryRow(ctx, `SELECT id FROM qi.labels WHERE is_system`).Scan(&label))
	h.post("admin/label-gates", 204, obj{"label_id": label}, boss)
	assertList(false)
	h.post("admin/label-rules", 204, obj{"group_id": group, "label_id": label, "effect": "allow"}, boss)
	assertList(true)
	mgr := h.post("admin/users", 201, obj{"login": "mgr", "name": "Manager", "role": "manager", "password": "secret"}, boss)["id"]
	h.post("admin/groups/"+group+"/members", 204, obj{"user_id": mgr}, boss)
	// Confirm the cookie still in the client no longer authenticates, without a TTL wait.
	me(200, reader)
	h.post("auth/logout", 204, nil, reader)
	me(401, reader)
	reader = h.login("reader")
	me(200, reader)
	h.call("PATCH", "/api/v1/admin/users/"+uid+"/disable", 204, nil, boss, h.origin)
	me(401, reader)
	// Out-of-band revocation deliberately sends no cache notification. An admin
	// POST must still refuse the session even though /me just warmed the cache.
	stale := h.login("admin")
	me(200, stale)
	hash := auth.TokenHash(stale.cookie.Value)
	_, err = a.Pool.Exec(ctx, `UPDATE qi.sessions SET revoked_at=now() WHERE token_hash=$1`, hash[:])
	check(t, err)
	h.post("admin/groups", 401, obj{"name": "must-not-exist"}, stale)
	me(200, boss)
	h.post("auth/logout-all", 204, nil, boss)
	me(401, boss)
}

func testRLS(t *testing.T, p *pgxpool.Pool) {
	ctx := t.Context()
	var mgr, user, arc, rev uuid.UUID
	var safe bool
	check(t, p.QueryRow(ctx, `SELECT NOT rolsuper AND NOT rolbypassrls AND pg_has_role(current_user,'qi_app','USAGE') AND NOT pg_has_role(current_user,'migrator','MEMBER') FROM pg_roles WHERE rolname=current_user`).Scan(&safe))
	if !safe {
		t.Fatal("unsafe RLS test login")
	}
	check(t, p.QueryRow(ctx, `SELECT id FROM qi.users WHERE login_key='mgr'`).Scan(&mgr))
	check(t, p.QueryRow(ctx, `SELECT id FROM qi.users WHERE login_key='alice'`).Scan(&user))
	check(t, pg.WithUserTx(ctx, p, mgr, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT archive_id,revision_id FROM qi.user_revision_progress WHERE user_id=$1 LIMIT 1`, mgr).Scan(&arc, &rev)
	}))
	check(t, pg.WithUserTx(ctx, p, user, func(tx pgx.Tx) error {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM qi.user_revision_progress WHERE user_id=$1`, mgr).Scan(&n)
		if n != 0 {
			t.Fatal("cross-user read")
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE qi.user_revision_progress SET row_version=row_version+1 WHERE user_id=$1`, mgr)
		if tag.RowsAffected() != 0 {
			t.Fatal("cross-user update")
		}
		return err
	}))
	err := pg.WithUserTx(ctx, p, user, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO qi.user_revision_progress(user_id,archive_id,revision_id) VALUES($1,$2,$3)`, mgr, arc, rev)
		return err
	})
	var db *pgconn.PgError
	if !errors.As(err, &db) || db.Code != "42501" {
		t.Fatalf("expected RLS rejection, got %v", err)
	}
}
