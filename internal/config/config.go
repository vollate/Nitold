// Package config loads startup settings. Each variable also accepts a _FILE
// variant; specifying both is an error. Never log the entire Config.
package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Config struct {
	LibraryRoot, CacheDir, MediaEndpoint, NodeID string
	CacheQuotaBytes                              int64
	HTTPAddr, PublicBaseURL                      string
	CookieSecure                                 bool
	DeploymentID                                 uuid.UUID
	DatabaseURL, MigratorDatabaseURL, RedisURL   string
	RateLimitKey                                 []byte
	SessionAbsoluteTTL, SessionIdleTTL           time.Duration
	Argon2                                       Argon2Params
	AuthCacheTTL, RedisOpTimeout                 time.Duration

	ScratchDir        string
	ScratchQuotaBytes int64
	PopplerBinDir     string // Empty means resolve Poppler commands on PATH.
	JobWorkers        int
	CursorKey         []byte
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
		v = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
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
		{"QI_SCRATCH_DIR", filepath.Join(os.TempDir(), "qi-scratch"), &c.ScratchDir},
		{"QI_CACHE_DIR", filepath.Join(os.TempDir(), "qi-cache"), &c.CacheDir}, {"QI_NODE_ID", "local", &c.NodeID},
		{"HTTP_ADDR", ":8080", &c.HTTPAddr}, {"PUBLIC_BASE_URL", "", &c.PublicBaseURL},
		{"DATABASE_URL", "", &c.DatabaseURL}, {"REDIS_URL", "redis://localhost:6379/0", &c.RedisURL},
	} {
		*s.dst, err = setting(s.k, s.def)
		if err != nil {
			return Config{}, err
		}
	}
	if c.PopplerBinDir, err = readSetting("QI_POPPLER_BIN_DIR", "", true); err != nil {
		return Config{}, err
	}
	if c.LibraryRoot, err = readSetting("QI_LIBRARY_ROOT", "", true); err != nil {
		return Config{}, err
	}
	if c.MediaEndpoint, err = readSetting("MEDIA_ENDPOINT", "", true); err != nil {
		return Config{}, err
	}
	if c.MediaEndpoint != "" {
		u, err := url.Parse(c.MediaEndpoint)
		if err != nil || !strings.HasPrefix(c.MediaEndpoint, "unix:///") || u.Host != "" || u.Path == "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return Config{}, errors.New("invalid MEDIA_ENDPOINT: expected unix:///path/to/socket")
		}
	}
	quota, err := positiveUint("QI_CACHE_QUOTA_BYTES", strconv.FormatInt(20<<30, 10), 63)
	if err != nil {
		return Config{}, err
	}
	c.CacheQuotaBytes = int64(quota)
	quota, err = positiveUint("QI_SCRATCH_QUOTA_BYTES", strconv.FormatInt(8<<30, 10), 63)
	if err != nil {
		return Config{}, err
	}
	c.ScratchQuotaBytes = int64(quota)
	workers, err := positiveUint("QI_JOB_WORKERS", "2", 8)
	if err != nil {
		return Config{}, err
	}
	if workers > 16 {
		return Config{}, errors.New("invalid QI_JOB_WORKERS: expected 1..16")
	}
	c.JobWorkers = int(workers)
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
		key = "quic-image-local-development-only"
	}
	c.RateLimitKey = []byte(key)
	cursor, err := setting("CURSOR_KEY", "")
	if err != nil {
		return Config{}, err
	}
	if cursor == "" {
		// Domain-separate the development fallback from rate limiter HMACs.
		mac := hmac.New(sha256.New, c.RateLimitKey)
		mac.Write([]byte("quic-image/cursor-key/v1"))
		c.CursorKey = mac.Sum(nil)
	} else {
		c.CursorKey = []byte(cursor)
	}
	return c, nil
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
