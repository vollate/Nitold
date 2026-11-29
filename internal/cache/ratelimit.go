package cache

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type bucketSpec struct {
	interval time.Duration
	burst    int
	ttl      time.Duration
}

var routes = map[string]bucketSpec{
	"api":               {100 * time.Millisecond, 30, 6 * time.Second},
	"search":            {500 * time.Millisecond, 6, 6 * time.Second},
	"page":              {40 * time.Millisecond, 60, 5 * time.Second},
	"download":          {2 * time.Second, 2, 12 * time.Second},
	"login-ip":          {5 * time.Second, 10, 100 * time.Second},
	"login-account":     {time.Minute, 5, 600 * time.Second},
	"plugin-origin":     {500 * time.Millisecond, 4, 4 * time.Second},
	"plugin-credential": {2 * time.Second, 2, 8 * time.Second},
}

// Credit is expressed as integer milliseconds (one token costs interval ms).
// Redis TIME avoids relying on synchronized client clocks. PEXPIRE applies to
// denied requests too; the hash update and expiry are a single operation.
var take = redis.NewScript(`
local interval, burst, ttl = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local t = redis.call('TIME')
local now = 1000 * tonumber(t[1]) + math.floor(tonumber(t[2])/1000)
local b = redis.call('HMGET',KEYS[1],'at','credit')
local cap = interval * burst
local at = tonumber(b[1]) or now
now = math.max(at, now)
local credit = math.min(cap, (tonumber(b[2]) or cap) + (now-at))
local allowed = 0
if credit >= interval then allowed = 1; credit = credit-interval end
redis.call('HSET',KEYS[1],'at',now,'credit',credit)
redis.call('PEXPIRE',KEYS[1],ttl)
return allowed`)

type bucket struct {
	at, until time.Time
	credit    time.Duration
}
type RateLimiter struct {
	redis     *RedisClient
	key       []byte
	mu        sync.Mutex
	buckets   map[string]bucket
	nextSweep time.Time
	now       func() time.Time
}

func NewRateLimiter(redis *RedisClient, hmacKey []byte) *RateLimiter {
	return &RateLimiter{redis: redis, key: bytes.Clone(hmacKey), buckets: make(map[string]bucket), now: time.Now}
}

// Allow charges one token. Supply a canonical principal (e.g. trusted IP,
// account login key or user UUID). Unknown routes and missing keys fail closed.
// Plugin egress pauses on Redis failure; other classes use local buckets.
// Login routes additionally require PG login_backoffs at the authentication layer.
func (l *RateLimiter) Allow(ctx context.Context, principal, routeClass string) bool {
	spec, ok := routes[routeClass]
	if !ok || len(l.key) == 0 || principal == "" || ctx.Err() != nil {
		return false
	}
	h := hmac.New(sha256.New, l.key)
	h.Write([]byte(principal))
	suffix := "rl:" + hex.EncodeToString(h.Sum(nil)) + ":" + routeClass
	if r := l.redis; r.enabled() {
		op, cancel := context.WithTimeout(ctx, r.timeout)
		n, err := take.Run(op, r.client, []string{r.prefix + suffix}, spec.interval.Milliseconds(), spec.burst, spec.ttl.Milliseconds()).Int()
		cancel()
		if err == nil {
			return n == 1
		}
	}
	if ctx.Err() != nil || routeClass == "plugin-origin" || routeClass == "plugin-credential" {
		return false
	}
	return l.local(suffix, spec)
}

func (l *RateLimiter) local(key string, s bucketSpec) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !now.Before(l.nextSweep) {
		for k, b := range l.buckets {
			if !now.Before(b.until) {
				delete(l.buckets, k)
			}
		}
		l.nextSweep = now.Add(time.Second)
	}
	cap := s.interval * time.Duration(s.burst)
	b, ok := l.buckets[key]
	// Don't evict live buckets to admit new principals.
	if !ok && len(l.buckets) >= 8192 {
		return false
	}
	if !ok || !now.Before(b.until) {
		b.credit = cap
	} else {
		b.credit = min(cap, b.credit+max(time.Duration(0), now.Sub(b.at)))
	}
	allowed := b.credit >= s.interval
	if allowed {
		b.credit -= s.interval
	}
	b.at, b.until = now, now.Add(s.ttl)
	l.buckets[key] = b
	return allowed
}
