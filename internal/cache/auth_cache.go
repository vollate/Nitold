// Package cache provides disposable read caches and best-effort coordination.
// Writes, administrative actions and plugin runs must authorize against PG.
package cache

import (
	"context"
	"encoding/hex"
	"sync"
	"time"

	"github.com/google/uuid"
)

type SessionEntry struct {
	SessionID, UserID        uuid.UUID
	Role, Status             string
	LoginKey, DisplayName    string
	SessionEpoch             int64
	ExpiresAt, IdleExpiresAt time.Time
}

// Policy must be immutable, including any maps or slices reachable through it.
type PolicyEntry struct{ Policy any }

type cached[V any] struct {
	value V
	until time.Time
}

type AuthCache struct {
	mu         sync.RWMutex
	sessions   map[[32]byte]cached[SessionEntry]
	policies   map[uuid.UUID]cached[PolicyEntry]
	generation uint64
	capacity   int // per map
	ttl        time.Duration
	now        func() time.Time
	redis      *RedisClient
}

// NewAuthCache bounds the lifetime of both caches to at most one minute.
// A non-nil redis enables best-effort broadcast after local invalidation.
func NewAuthCache(ttl time.Duration, redis *RedisClient) *AuthCache {
	if ttl <= 0 || ttl > time.Minute {
		ttl = time.Minute
	}
	return &AuthCache{
		sessions: make(map[[32]byte]cached[SessionEntry]),
		policies: make(map[uuid.UUID]cached[PolicyEntry]),
		capacity: 1024, ttl: ttl, now: time.Now, redis: redis,
	}
}

// Generation must be sampled BEFORE the PG read/transaction used to fill a
// miss. A post-COMMIT invalidation then wins even over an in-flight stale fill.
func (c *AuthCache) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

func lookup[K comparable, V any](m map[K]cached[V], key K, now time.Time) (V, bool) {
	if x, ok := m[key]; ok && now.Before(x.until) {
		return x.value, true
	}
	var zero V
	return zero, false
}

// Evict earliest-expiring first, preferring expired entries. O(n) only on a
// full cache insert; lookups don't mutate the map or extend TTL.
func insert[K comparable, V any](m map[K]cached[V], key K, v cached[V], limit int) {
	if _, ok := m[key]; !ok && len(m) >= limit {
		var victim K
		var earliest time.Time
		for k, x := range m {
			if earliest.IsZero() || x.until.Before(earliest) {
				victim, earliest = k, x.until
			}
		}
		delete(m, victim)
	}
	m[key] = v
}

func (c *AuthCache) GetSession(tokenHash [32]byte) (SessionEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return lookup(c.sessions, tokenHash, c.now())
}

func (c *AuthCache) PutSession(tokenHash [32]byte, entry SessionEntry, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != generation {
		return
	}
	now := c.now()
	until := now.Add(c.ttl)
	for _, end := range []time.Time{entry.ExpiresAt, entry.IdleExpiresAt} {
		if end.Before(until) {
			until = end
		}
	}
	if !now.Before(until) {
		delete(c.sessions, tokenHash)
		return
	}
	insert(c.sessions, tokenHash, cached[SessionEntry]{entry, until}, c.capacity)
}

func (c *AuthCache) GetPolicy(userID uuid.UUID) (PolicyEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return lookup(c.policies, userID, c.now())
}

func (c *AuthCache) PutPolicy(userID uuid.UUID, entry PolicyEntry, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == generation {
		insert(c.policies, userID, cached[PolicyEntry]{entry, c.now().Add(c.ttl)}, c.capacity)
	}
}

func (c *AuthCache) InvalidateSession(tokenHash [32]byte) {
	c.invalidate(invalidation{Kind: "session", Token: hex.EncodeToString(tokenHash[:])})
}

func (c *AuthCache) InvalidateUser(userID uuid.UUID) {
	c.invalidate(invalidation{Kind: "user", User: &userID})
}

func (c *AuthCache) InvalidateAllPolicies() { c.invalidate(invalidation{Kind: "policies"}) }
func (c *AuthCache) invalidate(i invalidation) {
	c.apply(i)
	c.redis.publishAuthz(i)
}

// apply is shared with the subscriber but never republishes a received event.
func (c *AuthCache) apply(i invalidation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch i.Kind {
	case "session":
		decoded, err := hex.DecodeString(i.Token)
		if err != nil || len(decoded) != 32 {
			return
		}
		delete(c.sessions, [32]byte(decoded))
	case "user":
		if i.User == nil {
			return
		}
		delete(c.policies, *i.User)
		for k, v := range c.sessions {
			if v.value.UserID == *i.User {
				delete(c.sessions, k)
			}
		}
	case "policies":
		clear(c.policies)
	default:
		return
	}
	c.generation++
}

// ContextInvalidator adapts AuthCache to internal/auth's post-commit hooks.
// Request cancellation must not suppress eviction of a committed revocation.
type ContextInvalidator struct{ Cache *AuthCache }

func (i ContextInvalidator) InvalidateSession(_ context.Context, tokenHash [32]byte) {
	i.Cache.InvalidateSession(tokenHash)
}

func (i ContextInvalidator) InvalidateUser(_ context.Context, userID uuid.UUID) {
	i.Cache.InvalidateUser(userID)
}
