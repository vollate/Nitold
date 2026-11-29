package config

import (
	"bytes"
	"os"
	"path/filepath"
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
	for _, k := range []string{"HTTP_ADDR", "PUBLIC_BASE_URL", "DATABASE_URL", "MIGRATOR_DATABASE_URL", "REDIS_URL", "DEPLOYMENT_ID", "RATE_LIMIT_KEY", "COOKIE_SECURE", "SESSION_ABSOLUTE_TTL", "SESSION_IDLE_TTL", "AUTH_CACHE_TTL", "REDIS_OP_TIMEOUT", "ARGON2_MEMORY_KIB", "ARGON2_ITERATIONS", "ARGON2_PARALLELISM", "ARGON2_MAX_CONCURRENT_HASHES",
		"QI_LIBRARY_ROOT", "QI_CACHE_DIR", "MEDIA_ENDPOINT", "QI_NODE_ID", "QI_CACHE_QUOTA_BYTES",
		"QI_SCRATCH_DIR", "QI_SCRATCH_QUOTA_BYTES", "QI_POPPLER_BIN_DIR", "QI_JOB_WORKERS", "CURSOR_KEY"} {
		for _, key := range []string{k, k + "_FILE"} {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("DATABASE_URL", "postgres://qi_app@localhost/test")
}

func TestDefaults(t *testing.T) {
	cleanEnv(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.LibraryRoot != "" || c.CacheDir != filepath.Join(os.TempDir(), "qi-cache") || c.MediaEndpoint != "" || c.NodeID != "local" || c.CacheQuotaBytes != 20<<30 {
		t.Error("incorrect media defaults")
	}
	if c.ScratchDir != filepath.Join(os.TempDir(), "qi-scratch") || c.ScratchQuotaBytes != 8<<30 || c.PopplerBinDir != "" || c.JobWorkers != 2 {
		t.Error("incorrect M2 defaults")
	}
	if c.HTTPAddr != ":8080" || !c.CookieSecure || c.MigratorDatabaseURL != c.DatabaseURL || c.SessionIdleTTL != 7*24*time.Hour || c.SessionAbsoluteTTL != 30*24*time.Hour || c.AuthCacheTTL != time.Minute || c.RedisOpTimeout != 25*time.Millisecond || c.Argon2 != (Argon2Params{65536, 3, 1, 4}) || len(c.RateLimitKey) == 0 {
		t.Error("incorrect defaults")
	}
}
func TestOverrides(t *testing.T) {
	cleanEnv(t)
	if err := os.Unsetenv("DATABASE_URL"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for k, v := range map[string]string{"DATABASE_URL": "postgres://runtime@db/qi", "MIGRATOR_DATABASE_URL": "postgres://admin@db/qi", "REDIS_URL": "redis://cache:6379/1", "RATE_LIMIT_KEY": " key ", "CURSOR_KEY": " cursor key "} {
		p := filepath.Join(dir, k)
		if err := os.WriteFile(p, []byte(v+"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k+"_FILE", p)
	}
	t.Setenv("QI_SCRATCH_DIR", dir)
	t.Setenv("QI_SCRATCH_QUOTA_BYTES", "5368709120")
	t.Setenv("QI_JOB_WORKERS", "16")
	t.Setenv("QI_POPPLER_BIN_DIR", "/opt/poppler/bin")
	t.Setenv("QI_LIBRARY_ROOT", "/library")
	t.Setenv("QI_CACHE_DIR", dir)
	t.Setenv("MEDIA_ENDPOINT", "unix:///run/qi-media/media.sock")
	t.Setenv("QI_NODE_ID", "node-a")
	t.Setenv("QI_CACHE_QUOTA_BYTES", "4294967296")
	t.Setenv("COOKIE_SECURE", "false")
	t.Setenv("SESSION_IDLE_TTL", "3h")
	t.Setenv("ARGON2_ITERATIONS", "2")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.LibraryRoot != "/library" || c.CacheDir != dir || c.MediaEndpoint != "unix:///run/qi-media/media.sock" || c.NodeID != "node-a" || c.CacheQuotaBytes != 4<<30 {
		t.Error("media overrides not applied")
	}
	if c.ScratchDir != dir || c.ScratchQuotaBytes != 5<<30 || c.PopplerBinDir != "/opt/poppler/bin" || c.JobWorkers != 16 || string(c.CursorKey) != " cursor key " {
		t.Error("M2 overrides not applied")
	}
	if c.DatabaseURL != "postgres://runtime@db/qi" || c.MigratorDatabaseURL != "postgres://admin@db/qi" || c.RedisURL != "redis://cache:6379/1" || string(c.RateLimitKey) != " key " || c.CookieSecure || c.SessionIdleTTL != 3*time.Hour || c.Argon2.Iterations != 2 {
		t.Error("overrides not applied")
	}
}
func TestBadSettings(t *testing.T) {
	cleanEnv(t)
	for k, v := range map[string]string{"DATABASE_URL_FILE": "conflict", "RATE_LIMIT_KEY_FILE": filepath.Join(t.TempDir(), "missing"), "COOKIE_SECURE": "perhaps", "PUBLIC_BASE_URL": "example.org", "DEPLOYMENT_ID": "not a uuid", "SESSION_ABSOLUTE_TTL": "1h", "SESSION_IDLE_TTL": "0s", "ARGON2_PARALLELISM": "256", "ARGON2_ITERATIONS": "0", "REDIS_OP_TIMEOUT": "1s", "REDIS_URL": "https://bad", "QI_CACHE_QUOTA_BYTES": "9223372036854775808", "QI_SCRATCH_QUOTA_BYTES": "9223372036854775808", "QI_JOB_WORKERS": "17", "MEDIA_ENDPOINT": "http://example.org/worker"} {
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
	t.Setenv("QI_LIBRARY_ROOT", "")
	t.Setenv("MEDIA_ENDPOINT", "")
	t.Setenv("QI_POPPLER_BIN_DIR", "")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestM2WorkerAndQuotaLowerBounds(t *testing.T) {
	cleanEnv(t)
	t.Setenv("QI_JOB_WORKERS", "0")
	if _, err := Load(); err == nil {
		t.Fatal("accepted zero workers")
	}
	t.Setenv("QI_JOB_WORKERS", "1")
	if c, err := Load(); err != nil || c.JobWorkers != 1 {
		t.Fatal("one worker should be valid", err)
	}
	t.Setenv("QI_SCRATCH_QUOTA_BYTES", "0")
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
