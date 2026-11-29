package cache

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

const unlock = `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`

var offlineFills singleflight.Group

// SingleflightFill shares the first caller's work and context. fn must recheck
// shared storage after admission (a previous owner may have filled it), and
// must tolerate duplicate work if the 5s lease expires or Redis goes away.
// Use fully qualified keys for shareable results, never user-specific data.
func (r *RedisClient) SingleflightFill(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	group := &offlineFills
	if r != nil {
		group = &r.fills
	}
	ch := group.DoChan(key, func() (any, error) {
		if r.enabled() {
			lock := fmt.Sprintf("%sfill:%x", r.prefix, sha256.Sum256([]byte(key)))
			token := uuid.NewString()
			for {
				op, cancel := context.WithTimeout(ctx, r.timeout)
				err := r.client.Do(op, "SET", lock, token, "NX", "PX", 5000).Err()
				cancel()
				if err == nil {
					defer r.release(ctx, lock, token)
					break
				}
				if !errors.Is(err, redis.Nil) {
					break
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(25 * time.Millisecond):
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return fn(ctx)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-ch:
		return result.Val, result.Err
	}
}

func (r *RedisClient) release(ctx context.Context, lock, token string) {
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.timeout)
	defer cancel()
	_ = r.client.Eval(op, unlock, []string{lock}, token).Err()
}
