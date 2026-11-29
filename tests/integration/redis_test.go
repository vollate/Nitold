package integration

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"quic-image/internal/cache"
)

func testRedis(t *testing.T, url string) {
	ctx := t.Context()
	id := uuid.New()
	client := func(raw string) *cache.RedisClient {
		r, err := cache.NewRedisClient(raw, id, 25*time.Millisecond)
		check(t, err)
		t.Cleanup(func() { r.Close() })
		return r
	}
	r, s := client(url), client(url)
	key := r.LabelsDictKey()
	check(t, r.SetJSON(ctx, key, "hot", time.Minute))
	var out string
	check(t, s.GetJSON(ctx, key, &out))
	if out != "hot" {
		t.Fatal("cache value mismatch")
	}
	big := r.ArchiveMetaKey(uuid.New(), 1)
	check(t, r.SetJSON(ctx, big, strings.Repeat("x", 64<<10), time.Minute))
	if err := s.GetJSON(ctx, big, &out); !errors.Is(err, cache.ErrCacheMiss) {
		t.Fatal("oversize cached")
	}
	lim, lim2 := cache.NewRateLimiter(r, id[:]), cache.NewRateLimiter(s, id[:])
	for range 5 {
		if !lim.Allow(ctx, "reader", "login-account") {
			t.Fatal("early limit")
		}
	}
	if lim2.Allow(ctx, "reader", "login-account") {
		t.Fatal("Redis limiter not shared")
	}
	// Two independent clients share only Redis (not their singleflight groups).
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := r.SingleflightFill(ctx, key, func(context.Context) (any, error) { close(entered); <-release; return nil, nil })
		done <- err
	}()
	<-entered
	wait, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	_, err := s.SingleflightFill(wait, key, func(context.Context) (any, error) { return nil, errors.New("overlapping fill") })
	cancel()
	close(release)
	check(t, <-done)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected lease contention", err)
	}
	_, err = s.SingleflightFill(ctx, key, func(context.Context) (any, error) { return nil, nil })
	check(t, err)
	local, remote := cache.NewAuthCache(time.Minute, r), cache.NewAuthCache(time.Minute, s)
	remote.PutPolicy(id, cache.PolicyEntry{Policy: "old"}, remote.Generation())
	sub, stop := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() { defer close(exited); _ = s.SubscribeAuthz(sub, remote) }()
	defer func() { stop(); <-exited }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		local.InvalidateUser(id)
		if _, ok := remote.GetPolicy(id); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pub:authz did not evict remote policy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	addr := ln.Addr().String()
	check(t, ln.Close())
	off := client("redis://" + addr)
	if err := off.GetJSON(ctx, key, &out); !errors.Is(err, cache.ErrCacheMiss) {
		t.Fatal("expected fallback miss")
	}
	v, err := off.SingleflightFill(ctx, key, func(context.Context) (any, error) { return "origin", nil })
	check(t, err)
	if v != "origin" {
		t.Fatal("no origin fill")
	}
	fallback := cache.NewRateLimiter(off, id[:])
	if !fallback.Allow(ctx, "reader", "download") || !fallback.Allow(ctx, "reader", "download") || fallback.Allow(ctx, "reader", "download") || fallback.Allow(ctx, "reader", "plugin-origin") {
		t.Fatal("offline limiter mismatch")
	}
}
