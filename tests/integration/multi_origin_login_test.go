package integration

import (
	"net/http/httptest"
	"os"
	"testing"

	"nitold/internal/app"
)

func TestMultiOriginLogin(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("set NITOLD_TEST_DATABASE_URL and NITOLD_TEST_REDIS_URL for live login verification")
	}
	cfg, _ := database(t, owner, redis)
	cfg.PublicBaseURL = ""
	cfg.AllowedOrigins = []string{"https://a.test", "https://b.test"}
	a, err := app.New(t.Context(), cfg)
	check(t, err)
	defer a.Close()
	ts := httptest.NewTLSServer(a.Handler)
	defer ts.Close()
	_, err = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, err)
	h := apiTest{t, ts.URL, cfg.AllowedOrigins[0], ts.Client()}
	other := h
	other.origin = cfg.AllowedOrigins[1]
	one, two := h.login("admin"), other.login("admin")
	if one.cookie.Value == two.cookie.Value || one.csrf == two.csrf {
		t.Fatal("logins must create independent sessions")
	}
	rejected, _ := h.call("POST", "/api/v1/auth/login", 403, obj{"login": "admin", "password": "secret"}, session{}, "https://evil.test")
	assertFields(t, rejected, obj{"code": "csrf_invalid"})
	rejected, _ = h.call("POST", "/api/v1/admin/groups", 403, obj{"name": "Rejected"}, one, "https://evil.test")
	assertFields(t, rejected, obj{"code": "csrf_invalid"})
	t.Run("concurrent writes", func(t *testing.T) {
		for i, s := range []session{one, two} {
			name := []string{"First", "Second"}[i]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				client := apiTest{t, ts.URL, cfg.AllowedOrigins[i], ts.Client()}
				client.post("admin/groups", 201, obj{"name": name}, s)
			})
		}
	})
	for _, s := range []session{one, two} {
		assertFields(t, h.get("auth/me", s), obj{"login": "admin"})
	}
}
