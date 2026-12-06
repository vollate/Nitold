package integration

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"nitold/internal/app"
	"nitold/internal/tlsutil/tlstest"
)

func TestTLSSystem(t *testing.T) {
	db, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if db == "" || redis == "" {
		t.Skip("requires PostgreSQL and Redis")
	}
	cfg, _ := database(t, db, redis)
	dir := t.TempDir()
	cfg.TLSCertFile = filepath.Join(dir, "chain.pem")
	cfg.TLSKeyFile = filepath.Join(dir, "key.pem")
	roots := x509.NewCertPool()
	roots.AddCert(tlstest.WritePair(t, cfg.TLSCertFile, cfg.TLSKeyFile, "first", 1))
	roots.AddCert(tlstest.WritePair(t, cfg.TLSCertFile+".new", cfg.TLSKeyFile+".new", "second", 2))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	defer ln.Close()
	cfg.HTTPAddr = ln.Addr().String()
	cfg.PublicBaseURL = "https://" + cfg.HTTPAddr
	cfg.AllowedOrigins = []string{"https://localhost"}
	a, err := app.New(t.Context(), cfg)
	check(t, err)
	defer a.Close()
	_, err = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, err)
	srv := &http.Server{Handler: a.Handler, TLSConfig: a.TLS.TLSConfig()}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(ln, "", "") }()
	defer func() {
		check(t, srv.Close())
		if err := <-done; err != http.ErrServerClosed {
			t.Error(err)
		}
	}()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	h := apiTest{t, cfg.PublicBaseURL, cfg.PublicBaseURL, client}
	boss := h.login("admin")
	h.post("admin/users", 201, obj{"name": "Reader", "login": "reader", "password": "secret", "role": "user"}, boss)
	reader := h.login("reader")
	const path = "/api/v1/admin/system"
	h.call("GET", path, 403, nil, reader, "")
	h.call("POST", path+"/tls-reload", 403, nil, reader, h.origin)
	h.call("POST", path+"/tls-reload", 403, nil, session{boss.cookie, ""}, h.origin)
	h.call("POST", path+"/tls-reload", 403, nil, boss, "https://other.test")
	getStatus := func() obj {
		t.Helper()
		out, _ := h.call("GET", path, 200, nil, boss, "")
		if out["http_addr"] != cfg.HTTPAddr || out["public_base_url"] != cfg.PublicBaseURL || out["cookie_secure"] != true || out["allowed_origins"].([]any)[0] != cfg.AllowedOrigins[0] {
			t.Fatal(out)
		}
		return out["tls"].(obj)
	}
	if s := getStatus(); s["enabled"] != true || s["key_file"] != cfg.TLSKeyFile || s["subject"] != "CN=first" {
		t.Fatal(s)
	}
	served := func(serial int64) {
		t.Helper()
		res, err := client.Get(h.base + "/healthz")
		check(t, err)
		defer res.Body.Close()
		if res.TLS.PeerCertificates[0].SerialNumber.Int64() != serial {
			t.Fatal("unexpected certificate")
		}
	}
	served(1)
	for _, p := range []string{cfg.TLSCertFile, cfg.TLSKeyFile} {
		check(t, os.Rename(p+".new", p))
	}
	out := h.post("admin/system/tls-reload", 200, nil, boss)
	if out["tls"].(obj)["subject"] != "CN=second" {
		t.Fatal(out)
	}
	served(2)
	check(t, os.WriteFile(cfg.TLSCertFile, nil, 0600))
	out = h.post("admin/system/tls-reload", 503, nil, boss)
	if out["code"] != "tls_reload_failed" || getStatus()["last_error"] == "" {
		t.Fatal(out)
	}
	served(2)
}
