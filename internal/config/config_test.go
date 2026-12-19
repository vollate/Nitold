package config

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	// Keep Phase 2's media resampler and other dependencies in the tidy module
	// graph before their production call sites land, without linking them into config.
	_ "github.com/go-chi/chi/v5"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/image/draw"
	_ "golang.org/x/sync/singleflight"
)

func cleanEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTP_ADDR", "PUBLIC_BASE_URL", "ALLOWED_ORIGINS", "TLS_CERT_FILE", "TLS_KEY_FILE", "DATABASE_URL", "MIGRATOR_DATABASE_URL", "REDIS_URL", "DEPLOYMENT_ID", "RATE_LIMIT_KEY", "COOKIE_SECURE", "SESSION_ABSOLUTE_TTL", "SESSION_IDLE_TTL", "AUTH_CACHE_TTL", "REDIS_OP_TIMEOUT", "ARGON2_MEMORY_KIB", "ARGON2_ITERATIONS", "ARGON2_PARALLELISM", "ARGON2_MAX_CONCURRENT_HASHES",
		"NITOLD_WATCH_ENABLED", "NITOLD_WATCH_DEBOUNCE", "NITOLD_WATCH_SYNC_INTERVAL", "NITOLD_LIBRARY_ROOT", "NITOLD_CACHE_DIR", "MEDIA_ENDPOINT", "NITOLD_NODE_ID", "NITOLD_CACHE_QUOTA_BYTES",
		"NITOLD_SCRATCH_DIR", "NITOLD_SCRATCH_QUOTA_BYTES", "NITOLD_POPPLER_BIN_DIR", "NITOLD_JOB_WORKERS", "NITOLD_LOG_RETENTION", "NITOLD_RECYCLE_BIN_RETENTION", "CURSOR_KEY", "PLUGINS_ENABLED", "PLUGIN_ENDPOINT", "NITOLD_PLUGINS_DEV_DIR", "NITOLD_DENO_BIN", "VAULT_KEK"} {
		for _, key := range []string{k, k + "_FILE"} {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("DATABASE_URL", "postgres://qi_app@localhost/test")
}

func TestTLSSettings(t *testing.T) {
	for _, tc := range []struct{ cert, key string }{{"", ""}, {"cert", "key"}, {"cert", ""}, {"", "key"}} {
		t.Run(tc.cert+"/"+tc.key, func(t *testing.T) {
			cleanEnv(t)
			t.Setenv("TLS_CERT_FILE", tc.cert)
			t.Setenv("TLS_KEY_FILE", tc.key)
			c, err := Load()
			if (tc.cert == "") != (tc.key == "") {
				if err == nil || err.Error() != "TLS_CERT_FILE and TLS_KEY_FILE must both be set" {
					t.Fatal(err)
				}
			} else if err != nil || c.TLSCertFile != tc.cert || c.TLSKeyFile != tc.key {
				t.Fatal("TLS pair", err)
			}
		})
	}
	for _, k := range []string{"TLS_CERT_FILE", "TLS_KEY_FILE"} {
		t.Run(k+" conflict", func(t *testing.T) {
			cleanEnv(t)
			t.Setenv(k, "")
			t.Setenv(k+"_FILE", "path")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "set only one") {
				t.Fatal(err)
			}
		})
	}
}

func TestDefaults(t *testing.T) {
	cleanEnv(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.LibraryRoot != "" || c.CacheDir != filepath.Join(os.TempDir(), "nitold-cache") || c.MediaEndpoint != "" || c.NodeID != "local" || c.CacheQuotaBytes != 20<<30 {
		t.Error("incorrect media defaults")
	}
	if c.ScratchDir != filepath.Join(os.TempDir(), "nitold-scratch") || c.ScratchQuotaBytes != 8<<30 || c.PopplerBinDir != "" || c.JobWorkers != 2 {
		t.Error("incorrect M2 defaults")
	}
	if c.HTTPAddr != ":8080" || !c.CookieSecure || c.MigratorDatabaseURL != c.DatabaseURL || c.SessionIdleTTL != 7*24*time.Hour || c.SessionAbsoluteTTL != 30*24*time.Hour || c.AuthCacheTTL != time.Minute || c.RedisOpTimeout != 25*time.Millisecond || c.Argon2 != (Argon2Params{65536, 3, 1, 4}) || len(c.RateLimitKey) == 0 {
		t.Error("incorrect defaults")
	}
}

func TestLogRetention(t *testing.T) {
	cleanEnv(t)
	if c, err := Load(); err != nil || c.LogRetention != 720*time.Hour {
		t.Fatal("retention default", c.LogRetention, err)
	}
	for raw, want := range map[string]time.Duration{
		"30d": 720 * time.Hour, "7d": 168 * time.Hour, "24h": 24 * time.Hour,
		"1h30m": 90 * time.Minute, "0": 0, "0s": 0,
	} {
		t.Setenv("NITOLD_LOG_RETENTION", raw)
		if c, err := Load(); err != nil || c.LogRetention != want {
			t.Errorf("%q: %v, %v", raw, c.LogRetention, err)
		}
	}
	for _, raw := range []string{"", "-1h", "-7d", "0d", "1.5d", "106752d", "999999999999999999999d", "bad"} {
		t.Setenv("NITOLD_LOG_RETENTION", raw)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "NITOLD_LOG_RETENTION") {
			t.Errorf("%q: expected retention error, got %v", raw, err)
		}
	}
}

func TestRecycleBinRetention(t *testing.T) {
	cleanEnv(t)
	if c, err := Load(); err != nil || c.RecycleBinRetention != 720*time.Hour {
		t.Fatal(c.RecycleBinRetention, err)
	}
	const key = "NITOLD_RECYCLE_BIN_RETENTION"
	t.Setenv("NITOLD_LOG_RETENTION", "1d")
	for raw, want := range map[string]time.Duration{"720h": 720 * time.Hour, "30d": 720 * time.Hour, "7d": 168 * time.Hour, "0": 0} {
		t.Setenv(key, raw)
		if c, err := Load(); err != nil || c.RecycleBinRetention != want || c.LogRetention != 24*time.Hour {
			t.Errorf("%q: %v, %v", raw, c.RecycleBinRetention, err)
		}
	}
	for _, raw := range []string{"", "-1h", "-7d", "0d", "106752d", "bad"} {
		t.Setenv(key, raw)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%q: %v", raw, err)
		}
	}
}

func TestWatchSettings(t *testing.T) {
	cleanEnv(t)
	c, err := Load()
	if err != nil || !c.WatchEnabled || c.WatchDebounce != 2*time.Second || c.WatchSyncInterval != 30*time.Second {
		t.Fatal("watch defaults", err)
	}
	t.Setenv("NITOLD_WATCH_ENABLED", "false")
	t.Setenv("NITOLD_WATCH_DEBOUNCE", "500ms")
	t.Setenv("NITOLD_WATCH_SYNC_INTERVAL", "1m")
	c, err = Load()
	if err != nil || c.WatchEnabled || c.WatchDebounce != 500*time.Millisecond || c.WatchSyncInterval != time.Minute {
		t.Fatal("watch overrides", err)
	}
	t.Setenv("NITOLD_WATCH_DEBOUNCE", "0s")
	if _, err = Load(); err == nil {
		t.Fatal("zero debounce")
	}
}
func TestPluginSettings(t *testing.T) {
	cleanEnv(t)
	c, err := Load()
	if err != nil || !c.PluginsEnabled || c.PluginEndpoint != "" || c.PluginsDevDir != "" || c.DenoBin != "deno" || len(c.VaultKEK) != 32 {
		t.Fatal("plugin defaults", err)
	}
	t.Setenv("RATE_LIMIT_KEY", "changed")
	next, err := Load()
	mac := hmac.New(sha256.New, []byte("changed"))
	mac.Write([]byte("nitold/vault-kek/v1"))
	if err != nil || bytes.Equal(c.VaultKEK, next.VaultKEK) || !hmac.Equal(next.VaultKEK, mac.Sum(nil)) {
		t.Fatal("dev KEK", err)
	}
	t.Setenv("PLUGINS_ENABLED", "false")
	t.Setenv("PLUGIN_ENDPOINT", "unix:///run/p.sock")
	t.Setenv("NITOLD_PLUGINS_DEV_DIR", "plugins")
	t.Setenv("NITOLD_DENO_BIN", "/bin/deno")
	path := filepath.Join(t.TempDir(), "kek")
	key := strings.Repeat("x", 30) + "\x00\n"
	if err = os.WriteFile(path, []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAULT_KEK_FILE", path)
	c, err = Load()
	if err != nil || c.PluginsEnabled || c.PluginEndpoint != "unix:///run/p.sock" || c.PluginsDevDir != "plugins" || c.DenoBin != "/bin/deno" || string(c.VaultKEK) != key {
		t.Fatal("plugin overrides", err)
	}
	if err = os.Unsetenv("VAULT_KEK_FILE"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAULT_KEK", "short")
	c, err = Load()
	sum := sha256.Sum256([]byte("short"))
	if err != nil || !bytes.Equal(c.VaultKEK, sum[:]) {
		t.Fatal("normalized KEK", err)
	}
}
func TestOverrides(t *testing.T) {
	cleanEnv(t)
	if err := os.Unsetenv("DATABASE_URL"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for k, v := range map[string]string{"DATABASE_URL": "postgres://runtime@db/nitold", "MIGRATOR_DATABASE_URL": "postgres://admin@db/nitold", "REDIS_URL": "redis://cache:6379/1", "RATE_LIMIT_KEY": " key ", "CURSOR_KEY": " cursor key "} {
		p := filepath.Join(dir, k)
		if err := os.WriteFile(p, []byte(v+"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k+"_FILE", p)
	}
	t.Setenv("NITOLD_SCRATCH_DIR", dir)
	t.Setenv("NITOLD_SCRATCH_QUOTA_BYTES", "5368709120")
	t.Setenv("NITOLD_JOB_WORKERS", "16")
	t.Setenv("NITOLD_POPPLER_BIN_DIR", "/opt/poppler/bin")
	t.Setenv("NITOLD_LIBRARY_ROOT", "/library")
	t.Setenv("NITOLD_CACHE_DIR", dir)
	t.Setenv("MEDIA_ENDPOINT", "unix:///run/nitold-media/media.sock")
	t.Setenv("NITOLD_NODE_ID", "node-a")
	t.Setenv("NITOLD_CACHE_QUOTA_BYTES", "4294967296")
	t.Setenv("COOKIE_SECURE", "false")
	t.Setenv("SESSION_IDLE_TTL", "3h")
	t.Setenv("ARGON2_ITERATIONS", "2")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.LibraryRoot != "/library" || c.CacheDir != dir || c.MediaEndpoint != "unix:///run/nitold-media/media.sock" || c.NodeID != "node-a" || c.CacheQuotaBytes != 4<<30 {
		t.Error("media overrides not applied")
	}
	if c.ScratchDir != dir || c.ScratchQuotaBytes != 5<<30 || c.PopplerBinDir != "/opt/poppler/bin" || c.JobWorkers != 16 || string(c.CursorKey) != " cursor key " {
		t.Error("M2 overrides not applied")
	}
	if c.DatabaseURL != "postgres://runtime@db/nitold" || c.MigratorDatabaseURL != "postgres://admin@db/nitold" || c.RedisURL != "redis://cache:6379/1" || string(c.RateLimitKey) != " key " || c.CookieSecure || c.SessionIdleTTL != 3*time.Hour || c.Argon2.Iterations != 2 {
		t.Error("overrides not applied")
	}
}
func TestAllowedOrigins(t *testing.T) {
	for _, key := range []string{"ALLOWED_ORIGINS", "ALLOWED_ORIGINS_FILE"} {
		t.Run(key, func(t *testing.T) {
			cleanEnv(t)
			v := " https://a.test , ,http://[::1]:8080,https://a.test,https://A.TEST:443,"
			if strings.HasSuffix(key, "_FILE") {
				p := filepath.Join(t.TempDir(), "origins")
				if err := os.WriteFile(p, []byte(v+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				v = p
			}
			t.Setenv(key, v)
			c, err := Load()
			if err != nil || !slices.Equal(c.AllowedOrigins, []string{"https://a.test", "http://[::1]:8080"}) {
				t.Fatal(c.AllowedOrigins, err)
			}
		})
	}
}

func TestInvalidAllowedOrigins(t *testing.T) {
	cleanEnv(t)
	for _, v := range []string{"*", "https://*.test", "null", "ftp://a.test", "http://", "https://user@a.test", "https://a.test/", "https://a.test?", "https://a.test#", "https://a. test", "https://a.\ntest", "https://a.test\r", "https://a.test:", "https://a.test:65536", "https://[bad]"} {
		t.Setenv("ALLOWED_ORIGINS", "https://ok.test,"+v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ALLOWED_ORIGINS") {
			t.Errorf("%q: expected ALLOWED_ORIGINS error, got %v", v, err)
		}
	}
}

func TestBadSettings(t *testing.T) {
	cleanEnv(t)
	for k, v := range map[string]string{"DATABASE_URL_FILE": "conflict", "RATE_LIMIT_KEY_FILE": filepath.Join(t.TempDir(), "missing"), "COOKIE_SECURE": "perhaps", "PUBLIC_BASE_URL": "example.org", "DEPLOYMENT_ID": "not a uuid", "SESSION_ABSOLUTE_TTL": "1h", "SESSION_IDLE_TTL": "0s", "ARGON2_PARALLELISM": "256", "ARGON2_ITERATIONS": "0", "REDIS_OP_TIMEOUT": "1s", "REDIS_URL": "https://bad", "NITOLD_CACHE_QUOTA_BYTES": "9223372036854775808", "NITOLD_SCRATCH_QUOTA_BYTES": "9223372036854775808", "NITOLD_JOB_WORKERS": "17", "MEDIA_ENDPOINT": "http://example.org/worker", "PLUGINS_ENABLED": "typo", "PLUGIN_ENDPOINT": "http://example.org/plugin"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := Load(); err == nil {
				t.Error("invalid configuration accepted")
			}
		})
	}
}

func TestExplicitEmptyMediaSettings(t *testing.T) {
	cleanEnv(t)
	t.Setenv("NITOLD_LIBRARY_ROOT", "")
	t.Setenv("MEDIA_ENDPOINT", "")
	t.Setenv("NITOLD_POPPLER_BIN_DIR", "")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestM2WorkerAndQuotaLowerBounds(t *testing.T) {
	cleanEnv(t)
	t.Setenv("NITOLD_JOB_WORKERS", "0")
	if _, err := Load(); err == nil {
		t.Fatal("accepted zero workers")
	}
	t.Setenv("NITOLD_JOB_WORKERS", "1")
	if c, err := Load(); err != nil || c.JobWorkers != 1 {
		t.Fatal("one worker should be valid", err)
	}
	t.Setenv("NITOLD_SCRATCH_QUOTA_BYTES", "0")
	if _, err := Load(); err == nil {
		t.Fatal("accepted zero scratch quota")
	}
}

func TestCursorKey(t *testing.T) {
	cleanEnv(t)
	load := func() Config {
		t.Helper()
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load()
	if len(c.CursorKey) == 0 || bytes.Equal(c.CursorKey, c.RateLimitKey) || !bytes.Equal(c.CursorKey, load().CursorKey) {
		t.Fatal("expected a distinct, stable cursor key")
	}
	t.Setenv("RATE_LIMIT_KEY", "another secret")
	if bytes.Equal(c.CursorKey, load().CursorKey) {
		t.Fatal("cursor key not derived from rate key")
	}
	t.Setenv("CURSOR_KEY", "explicit")
	if string(load().CursorKey) != "explicit" {
		t.Fatal("explicit cursor key ignored")
	}
	t.Setenv("CURSOR_KEY_FILE", "conflict")
	if _, err := Load(); err == nil {
		t.Fatal("accepted conflicting cursor keys")
	}
}
