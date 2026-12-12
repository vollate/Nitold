package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

var ErrCacheMiss = errors.New("cache miss")

const (
	maxKey         = 512
	maxValue       = 64 << 10
	maxTimeout     = 25 * time.Millisecond
	ManifestTTL    = time.Hour
	ArchiveMetaTTL = 5 * time.Minute
	ArtifactTTL    = time.Hour
	LabelsDictTTL  = 5 * time.Minute
)

type RedisClient struct {
	client  *redis.Client
	prefix  string
	timeout time.Duration
	fills   singleflight.Group
}

// NewRedisClient does not dial. An empty URL disables Redis but retains local
// singleflight and namespacing. Close the returned client on shutdown.
func NewRedisClient(rawURL string, deploymentID uuid.UUID, timeout time.Duration) (*RedisClient, error) {
	if deploymentID == uuid.Nil {
		return nil, errors.New("missing Redis deployment ID")
	}
	if timeout <= 0 || timeout > maxTimeout {
		timeout = maxTimeout
	}
	r := &RedisClient{prefix: "nitold:v3:" + deploymentID.String() + ":", timeout: timeout}
	if rawURL != "" {
		opts, err := redis.ParseURL(rawURL)
		if err != nil {
			return nil, errors.New("invalid Redis URL")
		}
		opts.DialTimeout = timeout
		opts.ReadTimeout = timeout
		opts.WriteTimeout = timeout
		opts.PoolTimeout = timeout
		opts.MaxRetries = -1
		opts.DialerRetries = 1
		opts.ContextTimeoutEnabled = true
		opts.Protocol = 2
		r.client = redis.NewClient(opts)
	}
	return r, nil
}

func (r *RedisClient) Close() error {
	if !r.enabled() {
		return nil
	}
	return r.client.Close()
}

func (r *RedisClient) enabled() bool { return r != nil && r.client != nil }
func (r *RedisClient) key(suffix string) string {
	if r == nil || r.prefix == "" || len(r.prefix)+len(suffix) > maxKey {
		return ""
	}
	return r.prefix + suffix
}

// ManifestChunkPages is shared by page lookup and lazy-dimension invalidation.
const ManifestChunkPages = 64

func (r *RedisClient) ManifestKey(revisionID uuid.UUID, manifestSHA [32]byte, chunk int) string {
	return r.key(fmt.Sprintf("manifest:%s:%x:c:%d", revisionID, manifestSHA, chunk))
}

func (r *RedisClient) ArchiveMetaKey(archiveID uuid.UUID, metadataVersion int64) string {
	return r.key(fmt.Sprintf("arc:%s:m:%d", archiveID, metadataVersion))
}

func (r *RedisClient) ArtifactKey(nodeID string, recipeHash [32]byte) string {
	if nodeID == "" || len(nodeID) > maxKey || strings.Contains(nodeID, ":") {
		return ""
	}
	return r.key(fmt.Sprintf("artifact:%s:%x", nodeID, recipeHash))
}

func (r *RedisClient) LabelsDictKey() string { return r.key("labels:dict") }

// Reject foreign deployment keys and never let shared JSON overwrite a lock
// or rate bucket. The supplied TTL may shorten but not exceed the class TTL.
func (r *RedisClient) classTTL(key string) time.Duration {
	if r == nil || r.prefix == "" || len(key) > maxKey {
		return 0
	}
	s, ok := strings.CutPrefix(key, r.prefix)
	if !ok {
		return 0
	}
	switch {
	case strings.HasPrefix(s, "manifest:"):
		return ManifestTTL
	case strings.HasPrefix(s, "arc:"):
		return ArchiveMetaTTL
	case strings.HasPrefix(s, "artifact:"):
		return ArtifactTTL
	case s == "labels:dict":
		return LabelsDictTTL
	}
	return 0
}

type envelope[T any] struct {
	Version int `json:"v"`
	Data    T   `json:"data"`
}

// SetJSON accepts only shareable, non-personal DTOs. No media bytes, secrets,
// or user-specific authorization results belong in Redis.
func (r *RedisClient) SetJSON(ctx context.Context, key string, value any, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("cache TTL must be positive")
	}
	if !r.enabled() {
		return ErrCacheMiss
	}
	limit := r.classTTL(key)
	if limit == 0 {
		return nil
	}
	b, err := json.Marshal(envelope[any]{3, value})
	if err != nil {
		return err
	}
	if len(b) > maxValue {
		return nil
	}
	op, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err = r.client.Set(op, key, b, min(ttl, limit)).Err(); err != nil {
		return ErrCacheMiss
	}
	return nil
}

// GetJSON is not authorization: callers must check can_read first, and check
// an artifact's local file still exists before accepting its cached index.
func (r *RedisClient) GetJSON(ctx context.Context, key string, dst any) error {
	if !r.enabled() || r.classTTL(key) == 0 {
		return ErrCacheMiss
	}
	op, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	// GETRANGE end is inclusive: one extra byte distinguishes an oversize value.
	b, err := r.client.GetRange(op, key, 0, maxValue).Bytes()
	if err != nil || len(b) == 0 || len(b) > maxValue {
		return ErrCacheMiss
	}
	var e envelope[json.RawMessage]
	if json.Unmarshal(b, &e) != nil || e.Version != 3 || json.Unmarshal(e.Data, dst) != nil {
		return ErrCacheMiss
	}
	return nil
}

func (r *RedisClient) Delete(ctx context.Context, key string) error {
	if !r.enabled() || r.classTTL(key) == 0 {
		return ErrCacheMiss
	}
	op, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err := r.client.Del(op, key).Err(); err != nil {
		return ErrCacheMiss
	}
	return nil
}

// Ping is a bounded readiness probe. Redis is optional for serving requests.
func (r *RedisClient) Ping(ctx context.Context) error {
	if !r.enabled() {
		return ErrCacheMiss
	}
	op, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.client.Ping(op).Err()
}
