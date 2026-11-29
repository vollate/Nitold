package cache

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

type invalidation struct {
	Version int        `json:"v"`
	Kind    string     `json:"kind"`
	User    *uuid.UUID `json:"user,omitempty"`
	Token   string     `json:"token,omitempty"`
}

func (r *RedisClient) publish(ctx context.Context, channel, payload string) error {
	if !r.enabled() {
		return ErrCacheMiss
	}
	op, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err := r.client.Publish(op, r.prefix+channel, payload).Err(); err != nil {
		return ErrCacheMiss
	}
	return nil
}

func (r *RedisClient) publishAuthz(i invalidation) {
	if !r.enabled() {
		return
	}
	i.Version = 3
	b, _ := json.Marshal(i)
	_ = r.publish(context.Background(), "pub:authz", string(b))
}

// SubscribeAuthz blocks until cancellation. Messages are invalidations, not
// replacement authorization data. Missed notifications are bounded by cache TTL.
func (r *RedisClient) SubscribeAuthz(ctx context.Context, c *AuthCache) error {
	return r.subscribe(ctx, "pub:authz", func(payload string) {
		var i invalidation
		if json.Unmarshal([]byte(payload), &i) == nil && i.Version == 3 {
			c.apply(i)
		}
	})
}

// PublishJob is only a wake-up; subscribers must fetch events from PG.
func (r *RedisClient) PublishJob(ctx context.Context, jobID uuid.UUID) error {
	return r.publish(ctx, "pub:job:"+jobID.String(), `{"v":3}`)
}

// SubscribeJob blocks until cancellation. wake must return promptly; callers
// must also poll job_events since Pub/Sub delivery is not durable.
func (r *RedisClient) SubscribeJob(ctx context.Context, jobID uuid.UUID, wake func()) error {
	return r.subscribe(ctx, "pub:job:"+jobID.String(), func(string) { wake() })
}

func (r *RedisClient) subscribe(ctx context.Context, suffix string, handle func(string)) error {
	if !r.enabled() {
		return ErrCacheMiss
	}
	channel := r.prefix + suffix
	op, cancel := context.WithTimeout(ctx, r.timeout)
	sub := r.client.Subscribe(op, channel)
	cancel()
	defer sub.Close()
	// Channel maintains the health-check/reconnect/resubscribe loop, including
	// when the initial dial failed. Closing sub interrupts its receive goroutine.
	messages := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-messages:
			if !ok {
				return ErrCacheMiss
			}
			if msg.Channel == channel && len(msg.Payload) <= maxValue {
				handle(msg.Payload)
			}
		}
	}
}

func (r *RedisClient) PublishJobSeq(ctx context.Context, id uuid.UUID, seq int64) error {
	b, _ := json.Marshal(map[string]any{"v": 3, "job_id": id, "seq": seq})
	return r.publish(ctx, "pub:job:"+id.String(), string(b))
}
