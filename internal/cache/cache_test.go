package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestAuthExpiry(t *testing.T) {
	for _, tc := range []struct {
		name            string
		abs, idle, want time.Duration
	}{
		{"ttl", 2 * time.Hour, time.Hour, time.Minute},
		{"idle", time.Hour, 3 * time.Second, 3 * time.Second},
		{"absolute", 5 * time.Second, time.Hour, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewAuthCache(2*time.Hour, nil)
			start := time.Now()
			now := start
			c.now = func() time.Time { return now }
			key := [32]byte{1}
			id := uuid.New()
			e := SessionEntry{UserID: id, ExpiresAt: start.Add(tc.abs), IdleExpiresAt: start.Add(tc.idle)}
			gen := c.Generation()
			c.PutSession(key, e, gen)
			c.PutPolicy(id, PolicyEntry{"policy"}, gen)
			now = start.Add(tc.want - time.Nanosecond)
			if got, ok := c.GetSession(key); !ok || got != e {
				t.Fatalf("early miss: %+v", got)
			}
			now = now.Add(time.Nanosecond)
			if _, ok := c.GetSession(key); ok {
				t.Fatal("session outlived deadline")
			}
			now = start.Add(time.Minute)
			if _, ok := c.GetPolicy(id); ok {
				t.Fatal("policy outlived TTL")
			}
		})
	}
}

func TestAuthEvictionAndInvalidation(t *testing.T) {
	c := NewAuthCache(time.Minute, nil)
	c.capacity = 3
	now := time.Now()
	c.now = func() time.Time { return now }
	a, b := uuid.New(), uuid.New()
	k1, k2, k3, k4 := [32]byte{1}, [32]byte{2}, [32]byte{3}, [32]byte{4}
	gen := c.Generation()
	put := func(key [32]byte, id uuid.UUID, life time.Duration) {
		c.PutSession(key, SessionEntry{UserID: id, ExpiresAt: now.Add(life), IdleExpiresAt: now.Add(life)}, gen)
	}
	put(k1, a, time.Second)
	put(k2, a, time.Hour)
	put(k3, a, time.Hour)
	put(k4, b, time.Hour)
	if _, ok := c.GetSession(k1); ok || len(c.sessions) != 3 {
		t.Fatal("bounded cache eviction failed")
	}
	c.PutPolicy(a, PolicyEntry{"a"}, gen)
	c.PutPolicy(b, PolicyEntry{"b"}, gen)
	c.InvalidateUser(a)
	put(k2, a, time.Hour)
	c.PutPolicy(a, PolicyEntry{"stale"}, gen)
	if _, ok := c.GetPolicy(a); ok {
		t.Fatal("stale policy fill")
	}
	for _, k := range [][32]byte{k2, k3} {
		if _, ok := c.GetSession(k); ok {
			t.Fatal("revoked session survived")
		}
	}
	if p, ok := c.GetPolicy(b); !ok || p.Policy != "b" {
		t.Fatal("unrelated policy evicted")
	}
	c.InvalidateAllPolicies()
	if _, ok := c.GetPolicy(b); ok {
		t.Fatal("global invalidation failed")
	}
	if _, ok := c.GetSession(k4); !ok {
		t.Fatal("unrelated session evicted")
	}
	c.InvalidateSession(k4)
	if _, ok := c.GetSession(k4); ok {
		t.Fatal("session not invalidated")
	}
}

// go-redis command hook: exercises serialization, TTLs, deadlines and error
// handling without a socket, server process, or mock Redis implementation.
type commandHook func(context.Context, redis.Cmder) error

func (h commandHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h commandHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h commandHook) ProcessHook(redis.ProcessHook) redis.ProcessHook { return redis.ProcessHook(h) }
func testClient(t *testing.T, h commandHook) *RedisClient {
	t.Helper()
	r, err := NewRedisClient("redis://localhost", uuid.MustParse("1423427a-e445-4103-b344-2068345f5432"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.client.AddHook(h)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestKeysAndJSONBounds(t *testing.T) {
	const prefix = "nitold:v3:1423427a-e445-4103-b344-2068345f5432:"
	calls := 0
	var wire []byte
	key := prefix + "labels:dict"
	r := testClient(t, func(ctx context.Context, cmd redis.Cmder) error {
		calls++
		dl, ok := ctx.Deadline()
		if !ok || time.Until(dl) > maxTimeout {
			t.Fatal("missing Redis deadline")
		}
		args := cmd.Args()
		if args[1] != key {
			t.Fatalf("wrong key: %s", args[1])
		}
		switch cmd.Name() {
		case "set":
			wire = args[2].([]byte)
			if args[3] != "ex" || args[4] != int64(300) {
				t.Fatalf("wrong expiry: %v", args[3:])
			}
		case "getrange":
			cmd.(*redis.StringCmd).SetVal(string(wire))
		default:
			t.Fatalf("unexpected command: %s", cmd.Name())
		}
		return nil
	})
	id := uuid.New()
	sum := sha256.Sum256([]byte("hash"))
	hash := hex.EncodeToString(sum[:])
	for got, want := range map[string]string{
		r.ManifestKey(id, sum, 2): prefix + "manifest:" + id.String() + ":" + hash + ":c:2",
		r.ArchiveMetaKey(id, 10):  prefix + "arc:" + id.String() + ":m:10",
		r.ArtifactKey("nas", sum): prefix + "artifact:nas:" + hash,
		r.LabelsDictKey():         key,
	} {
		if got != want {
			t.Errorf("got %q; want %q", got, want)
		}
	}
	ctx := context.Background()
	size := maxValue - len(`{"v":3,"data":""}`)
	payload := strings.Repeat("x", size)
	if err := r.SetJSON(ctx, key, payload, time.Hour); err != nil || len(wire) != maxValue {
		t.Fatalf("at limit: len=%d err=%v", len(wire), err)
	}
	var got string
	if err := r.GetJSON(ctx, key, &got); err != nil || got != payload {
		t.Fatal("round trip failed", err)
	}
	if err := r.SetJSON(ctx, key, payload+"x", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := r.SetJSON(ctx, key, 1, 0); err == nil {
		t.Fatal("zero TTL accepted")
	}
	for _, bad := range []string{strings.Repeat("x", 513), "foreign:labels:dict", prefix + "fill:key", prefix + "arc:" + strings.Repeat("x", 512)} {
		if err := r.SetJSON(ctx, bad, 1, time.Second); err != nil {
			t.Fatal(err)
		}
		if err := r.GetJSON(ctx, bad, &got); err != ErrCacheMiss {
			t.Fatal("invalid key read")
		}
	}
	if calls != 2 {
		t.Fatalf("out of bounds IO: %d", calls)
	}
	wire = append(wire, ' ')
	if err := r.GetJSON(ctx, key, &got); err != ErrCacheMiss {
		t.Fatal("accepted oversized cached response")
	}
	wire = []byte(`{"v":2,"data":"old"}`)
	if err := r.GetJSON(ctx, key, &got); err != ErrCacheMiss {
		t.Fatal("accepted wrong schema")
	}
}

func TestLocalRateLimiter(t *testing.T) {
	for _, backend := range []string{"nil", "timeout"} {
		t.Run(backend, func(t *testing.T) {
			var r *RedisClient
			if backend == "timeout" {
				r = testClient(t, func(ctx context.Context, cmd redis.Cmder) error { return context.DeadlineExceeded })
			}
			ctx := context.Background()
			l := NewRateLimiter(r, []byte("test"))
			now := time.Now()
			l.now = func() time.Time { return now }
			for i := 0; i < 2; i++ {
				if !l.Allow(ctx, "alice", "download") {
					t.Fatal("burst denied")
				}
			}
			if l.Allow(ctx, "alice", "download") {
				t.Fatal("over burst")
			}
			now = now.Add(2*time.Second - time.Nanosecond)
			if l.Allow(ctx, "alice", "download") {
				t.Fatal("early refill")
			}
			now = now.Add(time.Nanosecond)
			if !l.Allow(ctx, "alice", "download") || l.Allow(ctx, "alice", "download") {
				t.Fatal("expected exactly one token")
			}
			if !l.Allow(ctx, "bob", "download") || !l.Allow(ctx, "alice", "api") {
				t.Fatal("bucket isolation")
			}
			if l.Allow(ctx, "alice", "unknown") || l.Allow(ctx, "alice", "plugin-origin") {
				t.Fatal("unknown route/plugin egress during outage must deny")
			}
			now = now.Add(time.Minute)
			if !l.Allow(ctx, "alice", "download") || len(l.buckets) != 1 {
				t.Fatal("expired buckets not reclaimed")
			}
			for key := range l.buckets {
				if strings.Contains(key, "alice") {
					t.Fatal("raw principal in key")
				}
			}
		})
	}
}

type joinedContext struct {
	context.Context
	once   sync.Once
	joined chan struct{}
}

func (c *joinedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.joined) })
	return c.Context.Done()
}

func TestSingleflightFallback(t *testing.T) {
	r := testClient(t, func(context.Context, redis.Cmder) error { return errors.New("offline") })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	fn := func(ctx context.Context) (any, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return "filled", nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var wg sync.WaitGroup
	launch := func(c context.Context) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.SingleflightFill(c, "k", fn)
			if err != nil || got != "filled" {
				t.Errorf("got %v, %v", got, err)
			}
		}()
	}
	launch(ctx)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for i := 0; i < 16; i++ {
		waiter := &joinedContext{Context: ctx, joined: make(chan struct{})}
		launch(waiter)
		select {
		case <-waiter.joined:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("%d concurrent fills", calls.Load())
	}
}

func TestNilAndUnavailableMiss(t *testing.T) {
	ctx := context.Background()
	for _, r := range []*RedisClient{nil, testClient(t, func(context.Context, redis.Cmder) error { return context.DeadlineExceeded })} {
		var v any
		key := r.LabelsDictKey()
		if r.GetJSON(ctx, key, &v) != ErrCacheMiss || r.SetJSON(ctx, key, 1, time.Second) != ErrCacheMiss || r.Delete(ctx, key) != ErrCacheMiss {
			t.Fatal("expected unavailable cache miss")
		}
	}
}

func TestAuthzBroadcastAfterInvalidation(t *testing.T) {
	var c *AuthCache
	remote := NewAuthCache(time.Minute, nil)
	hash := sha256.Sum256([]byte("session token"))
	e := SessionEntry{ExpiresAt: time.Now().Add(time.Minute), IdleExpiresAt: time.Now().Add(time.Minute)}
	called := false
	r := testClient(t, func(ctx context.Context, cmd redis.Cmder) error {
		if _, ok := c.GetSession(hash); ok {
			t.Fatal("broadcast before local invalidation")
		}
		args := cmd.Args()
		if cmd.Name() != "publish" || args[1] != c.redis.prefix+"pub:authz" {
			t.Fatalf("unexpected publish %v", args)
		}
		var i invalidation
		if err := json.Unmarshal([]byte(args[2].(string)), &i); err != nil || i.Version != 3 || i.Token != hex.EncodeToString(hash[:]) {
			t.Fatalf("bad event: %+v %v", i, err)
		}
		remote.apply(i)
		called = true
		return nil
	})
	c = NewAuthCache(time.Minute, r)
	for _, a := range []*AuthCache{c, remote} {
		a.PutSession(hash, e, a.Generation())
	}
	c.InvalidateSession(hash)
	if _, ok := remote.GetSession(hash); !called || ok {
		t.Fatal("replica not invalidated")
	}
}
