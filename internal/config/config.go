// Package config loads startup settings. Each variable also accepts a _FILE
// variant; specifying both is an error. Never log the entire Config.
package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nitold/internal/origin"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Config struct {
	LibraryRoot, CacheDir, MediaEndpoint, NodeID string
	CacheQuotaBytes                              int64
	HTTPAddr, PublicBaseURL                      string
	TLSCertFile, TLSKeyFile                      string
	AllowedOrigins                               []string
	CookieSecure                                 bool
	DeploymentID                                 uuid.UUID
	DatabaseURL, MigratorDatabaseURL, RedisURL   string
	RateLimitKey                                 []byte
	SessionAbsoluteTTL, SessionIdleTTL           time.Duration
	Argon2                                       Argon2Params
	AuthCacheTTL, RedisOpTimeout                 time.Duration

	ScratchDir                             string
	ScratchQuotaBytes                      int64
	PopplerBinDir                          string // Empty means resolve Poppler commands on PATH.
	WatchEnabled                           bool
	WatchDebounce, WatchSyncInterval       time.Duration
	JobWorkers                             int
	LogRetention, RecycleBinRetention      time.Duration
	CursorKey                              []byte
	PluginsEnabled                         bool
	PluginEndpoint, PluginsDevDir, DenoBin string
	VaultKEK                               []byte
}

type Argon2Params struct {
	MemoryKiB, Iterations uint32
	Parallelism           uint8
	MaxConcurrentHashes   int
}

// setting returns the default only when neither input is present. Strip only
// the line ending from mounted secrets: spaces can be part of an HMAC key.
func setting(key, fallback string) (string, error) {
	return readSetting(key, fallback, false)
}

func readSetting(key, fallback string, allowEmpty bool) (string, error) {
	v, direct := os.LookupEnv(key)
	path, file := os.LookupEnv(key + "_FILE")
	switch {
	case direct && file:
		return "", fmt.Errorf("set only one of %s and %s_FILE", key, key)
	case file:
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", key, err)
		}
		// A raw AES-256 key may itself end in CR/LF. Preserve an exact
		// 32-byte KEK file; longer text secrets retain the mounted-file convention.
		if key == "VAULT_KEK" && len(b) == sha256.Size {
			v = string(b)
		} else {
			v = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
		}
	case !direct:
		return fallback, nil
	}
	if !allowEmpty && v == "" {
		return "", fmt.Errorf("empty %s", key)
	}
	return v, nil
}

// Load reads the environment without connecting to either backing service.
func Load() (Config, error) {
	var c Config
	var err error
	for _, s := range []struct {
		k, def string
		dst    *string
	}{
		{"NITOLD_SCRATCH_DIR", filepath.Join(os.TempDir(), "nitold-scratch"), &c.ScratchDir},
		{"NITOLD_CACHE_DIR", filepath.Join(os.TempDir(), "nitold-cache"), &c.CacheDir}, {"NITOLD_NODE_ID", "local", &c.NodeID},
		{"HTTP_ADDR", ":8080", &c.HTTPAddr}, {"PUBLIC_BASE_URL", "", &c.PublicBaseURL},
		{"DATABASE_URL", "", &c.DatabaseURL}, {"REDIS_URL", "redis://localhost:6379/0", &c.RedisURL},
	} {
		*s.dst, err = setting(s.k, s.def)
		if err != nil {
			return Config{}, err
		}
	}
	if c.TLSCertFile, err = readSetting("TLS_CERT_FILE", "", true); err != nil {
		return Config{}, err
	}
	if c.TLSKeyFile, err = readSetting("TLS_KEY_FILE", "", true); err != nil {
		return Config{}, err
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return Config{}, errors.New("TLS_CERT_FILE and TLS_KEY_FILE must both be set")
	}
	if c.PopplerBinDir, err = readSetting("NITOLD_POPPLER_BIN_DIR", "", true); err != nil {
		return Config{}, err
	}
	if c.LibraryRoot, err = readSetting("NITOLD_LIBRARY_ROOT", "", true); err != nil {
		return Config{}, err
	}
	if c.MediaEndpoint, err = readSetting("MEDIA_ENDPOINT", "", true); err != nil {
		return Config{}, err
	}
	if c.PluginEndpoint, err = readSetting("PLUGIN_ENDPOINT", "", true); err != nil {
		return Config{}, err
	}
	for key, endpoint := range map[string]string{"MEDIA_ENDPOINT": c.MediaEndpoint, "PLUGIN_ENDPOINT": c.PluginEndpoint} {
		if endpoint == "" {
			continue
		}
		u, err := url.Parse(endpoint)
		if err != nil || !strings.HasPrefix(endpoint, "unix:///") || u.Host != "" || u.Path == "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return Config{}, fmt.Errorf("invalid %s: expected unix:///path/to/socket", key)
		}
	}
	if c.PluginsDevDir, err = readSetting("NITOLD_PLUGINS_DEV_DIR", "", true); err != nil {
		return Config{}, err
	}
	if c.DenoBin, err = setting("NITOLD_DENO_BIN", "deno"); err != nil {
		return Config{}, err
	}
	enabled, err := setting("PLUGINS_ENABLED", "true")
	if err != nil {
		return Config{}, err
	}
	if c.PluginsEnabled, err = strconv.ParseBool(enabled); err != nil {
		return Config{}, errors.New("invalid PLUGINS_ENABLED")
	}
	watch, err := setting("NITOLD_WATCH_ENABLED", "true")
	if err != nil {
		return Config{}, err
	}
	if c.WatchEnabled, err = strconv.ParseBool(watch); err != nil {
		return Config{}, errors.New("invalid NITOLD_WATCH_ENABLED")
	}
	quota, err := positiveUint("NITOLD_CACHE_QUOTA_BYTES", strconv.FormatInt(20<<30, 10), 63)
	if err != nil {
		return Config{}, err
	}
	c.CacheQuotaBytes = int64(quota)
	quota, err = positiveUint("NITOLD_SCRATCH_QUOTA_BYTES", strconv.FormatInt(8<<30, 10), 63)
	if err != nil {
		return Config{}, err
	}
	c.ScratchQuotaBytes = int64(quota)
	workers, err := positiveUint("NITOLD_JOB_WORKERS", "2", 8)
	if err != nil {
		return Config{}, err
	}
	if workers > 16 {
		return Config{}, errors.New("invalid NITOLD_JOB_WORKERS: expected 1..16")
	}
	c.JobWorkers = int(workers)
	if c.LogRetention, err = retention("NITOLD_LOG_RETENTION"); err != nil {
		return Config{}, err
	}
	if c.RecycleBinRetention, err = retention("NITOLD_RECYCLE_BIN_RETENTION"); err != nil {
		return Config{}, err
	}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if c.MigratorDatabaseURL, err = setting("MIGRATOR_DATABASE_URL", c.DatabaseURL); err != nil {
		return Config{}, err
	}
	if _, err = redis.ParseURL(c.RedisURL); err != nil {
		return Config{}, errors.New("invalid REDIS_URL")
	}
	if c.PublicBaseURL != "" {
		u, err := url.Parse(c.PublicBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Config{}, errors.New("invalid PUBLIC_BASE_URL")
		}
	}
	rawOrigins, err := readSetting("ALLOWED_ORIGINS", "", true)
	if err != nil {
		return Config{}, err
	}
	seen := make(map[string]bool)
	for i, raw := range strings.Split(rawOrigins, ",") {
		v := strings.Trim(raw, " ")
		if v == "" {
			continue
		}
		key, ok := origin.AllowedKey(v)
		if !ok {
			return Config{}, fmt.Errorf("invalid ALLOWED_ORIGINS entry %d: expected an exact http(s) origin", i+1)
		}
		if !seen[key] {
			seen[key] = true
			c.AllowedOrigins = append(c.AllowedOrigins, v)
		}
	}
	secure, err := setting("COOKIE_SECURE", "true")
	if err != nil {
		return Config{}, err
	}
	if c.CookieSecure, err = strconv.ParseBool(secure); err != nil {
		return Config{}, errors.New("invalid COOKIE_SECURE")
	}
	id, err := setting("DEPLOYMENT_ID", "00000000-0000-4000-8000-000000000001")
	if err != nil {
		return Config{}, err
	}
	if c.DeploymentID, err = uuid.Parse(id); err != nil || c.DeploymentID == uuid.Nil {
		return Config{}, errors.New("invalid DEPLOYMENT_ID")
	}
	for _, s := range []struct {
		k, def string
		dst    *time.Duration
	}{
		{"NITOLD_WATCH_DEBOUNCE", "2s", &c.WatchDebounce}, {"NITOLD_WATCH_SYNC_INTERVAL", "30s", &c.WatchSyncInterval},
		{"SESSION_ABSOLUTE_TTL", "720h", &c.SessionAbsoluteTTL}, {"SESSION_IDLE_TTL", "168h", &c.SessionIdleTTL},
		{"AUTH_CACHE_TTL", "60s", &c.AuthCacheTTL}, {"REDIS_OP_TIMEOUT", "25ms", &c.RedisOpTimeout},
	} {
		raw, err := setting(s.k, s.def)
		if err != nil {
			return Config{}, err
		}
		*s.dst, err = time.ParseDuration(raw)
		if err != nil || *s.dst <= 0 {
			return Config{}, fmt.Errorf("invalid %s: expected positive duration", s.k)
		}
	}
	if c.SessionIdleTTL > c.SessionAbsoluteTTL {
		return Config{}, errors.New("SESSION_IDLE_TTL exceeds SESSION_ABSOLUTE_TTL")
	}
	if c.RedisOpTimeout > 25*time.Millisecond {
		return Config{}, errors.New("REDIS_OP_TIMEOUT exceeds 25ms")
	}
	memory, err := positiveUint("ARGON2_MEMORY_KIB", "65536", 32)
	if err != nil {
		return Config{}, err
	}
	iterations, err := positiveUint("ARGON2_ITERATIONS", "3", 32)
	if err != nil {
		return Config{}, err
	}
	lanes, err := positiveUint("ARGON2_PARALLELISM", "1", 8)
	if err != nil {
		return Config{}, err
	}
	concurrency, err := positiveUint("ARGON2_MAX_CONCURRENT_HASHES", "4", 31)
	if err != nil {
		return Config{}, err
	}
	if memory < 8*lanes {
		return Config{}, errors.New("ARGON2_MEMORY_KIB must be at least 8 KiB per lane")
	}
	c.Argon2 = Argon2Params{MemoryKiB: uint32(memory), Iterations: uint32(iterations), Parallelism: uint8(lanes), MaxConcurrentHashes: int(concurrency)}
	key, err := setting("RATE_LIMIT_KEY", "")
	if err != nil {
		return Config{}, err
	}
	if key == "" {
		slog.Warn("using development RATE_LIMIT_KEY; configure a secret in production")
		key = "nitold-local-development-only"
	}
	c.RateLimitKey = []byte(key)
	kek, err := readSetting("VAULT_KEK", "", true)
	if err != nil {
		return Config{}, err
	}
	switch len(kek) {
	case 0:
		slog.Warn("deriving development VAULT_KEK; configure a separate secret in production")
		mac := hmac.New(sha256.New, c.RateLimitKey)
		mac.Write([]byte("nitold/vault-kek/v1"))
		c.VaultKEK = mac.Sum(nil)
	case 32:
		c.VaultKEK = []byte(kek)
	default:
		sum := sha256.Sum256([]byte(kek))
		c.VaultKEK = sum[:]
	}
	cursor, err := setting("CURSOR_KEY", "")
	if err != nil {
		return Config{}, err
	}
	if cursor == "" {
		// Domain-separate the development fallback from rate limiter HMACs.
		mac := hmac.New(sha256.New, c.RateLimitKey)
		mac.Write([]byte("nitold/cursor-key/v1"))
		c.CursorKey = mac.Sum(nil)
	} else {
		c.CursorKey = []byte(cursor)
	}
	return c, nil
}

func retention(key string) (time.Duration, error) {
	raw, err := setting(key, "720h")
	if err != nil || raw == "0" || raw == "0s" {
		return 0, err
	}
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		const day = 24 * time.Hour
		if n, err := strconv.ParseUint(days, 10, 64); err == nil && n > 0 && n <= math.MaxInt64/uint64(day) {
			return time.Duration(n) * day, nil
		}
	} else if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d, nil
	}
	return 0, fmt.Errorf("invalid %s: expected positive duration, whole days (e.g. 30d), or 0", key)
}

func positiveUint(key, def string, bits int) (uint64, error) {
	raw, err := setting(key, def)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseUint(raw, 10, bits)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("invalid %s: expected positive integer", key)
	}
	return v, nil
}
