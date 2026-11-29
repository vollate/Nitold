package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"quic-image/internal/catalog"
)

type Runner struct {
	store    *Store
	workers  int
	beat     time.Duration
	mu       sync.RWMutex
	handlers map[string]Handler
}

func NewRunner(store *Store, workers int) *Runner {
	return &Runner{store: store, workers: max(workers, 1), beat: 20 * time.Second, handlers: make(map[string]Handler)}
}
func (r *Runner) Register(kind string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[kind] = h
}

// Run blocks until cancellation and waits for handlers and heartbeats to exit.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(r.workers + 1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(r.beat)
		defer t.Stop()
		for {
			if _, err := r.store.ReapExpired(ctx); err != nil && ctx.Err() == nil {
				slog.Error("job lease reaper", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	for range r.workers {
		go func() {
			defer wg.Done()
			id := uuid.New()
			for ctx.Err() == nil {
				job, err := r.store.Claim(ctx, id, 3*r.beat)
				if err == nil && job != nil {
					r.execute(ctx, *job)
					continue
				}
				if err != nil && ctx.Err() == nil {
					slog.Error("claim job", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(500 * time.Millisecond):
				}
			}
		}()
	}
	wg.Wait()
}
func (r *Runner) execute(parent context.Context, j Job) {
	ctx, cancel := context.WithCancel(parent)
	var p atomic.Uint64
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(r.beat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				op, end := context.WithTimeout(ctx, r.beat)
				requested, err := r.store.Heartbeat(op, j.ID, *j.LeaseOwner, j.LeaseToken, 3*r.beat, math.Float64frombits(p.Load()))
				end()
				if requested || err != nil {
					cancel()
					return
				}
			}
		}
	}()
	r.mu.RLock()
	h := r.handlers[j.Kind]
	r.mu.RUnlock()
	result, err := invoke(ctx, h, j, func(v float64) {
		if v >= 0 && v <= 1 {
			p.Store(math.Float64bits(v))
		}
	})
	if err == nil {
		err = ctx.Err()
	}
	cancel()
	<-done
	op, end := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer end()
	if err != nil {
		code := "handler_failed"
		if errors.Is(err, context.Canceled) {
			code = "interrupted"
		}
		err = r.store.Fail(op, j.ID, *j.LeaseOwner, j.LeaseToken, code, time.Second*time.Duration(j.Attempt))
	} else {
		err = r.store.Complete(op, j.ID, *j.LeaseOwner, j.LeaseToken, result)
	}
	if err != nil && !errors.Is(err, ErrLeaseLost) {
		slog.Error("finish job", "job_id", j.ID, "err", err)
	}
}
func invoke(ctx context.Context, h Handler, j Job, progress func(float64)) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("job handler panicked")
		}
	}()
	if h == nil {
		return nil, errors.New("unknown job kind")
	}
	return h(ctx, j, progress)
}

// RegisterLibraryScan installs the scanner with bounded, lease-fenced events.
func (r *Runner) RegisterLibraryScan(scanner *catalog.Scanner) {
	r.Register(KindLibraryScan, func(ctx context.Context, j Job, progress func(float64)) (any, error) {
		if j.LibraryID == nil {
			return nil, errors.New("library.scan needs a library")
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		var last time.Time
		var eventErr error
		report, err := scanner.ScanLibraryWithProgress(ctx, *j.LibraryID, func(done, total int, path string) {
			progress(float64(done) / float64(total))
			if time.Since(last) < time.Second && done != total {
				return
			}
			last = time.Now()
			_, eventErr = r.store.append(ctx, j.ID, "scan.progress", map[string]any{"done": done, "total": total, "rel_path": path}, &j)
			if eventErr != nil {
				cancel()
			}
		})
		if eventErr != nil {
			return nil, eventErr
		}
		if err != nil {
			return nil, err
		}
		// job_events.payload is limited to 16KiB. Preserve counters and a bounded
		// sample of failures rather than letting long paths make successful scans retry.
		clipped := report
		// Leave space for JSONB's canonical whitespace and the envelope.
		budget := 15 << 10
		for i, msg := range report.Errors {
			b, _ := json.Marshal(msg)
			budget -= len(b) + 2
			if budget < 0 {
				clipped.Errors = report.Errors[:i]
				break
			}
		}
		_, err = r.store.append(ctx, j.ID, "scan.completed", map[string]any{"report": clipped}, &j)
		return clipped, err
	})
}
