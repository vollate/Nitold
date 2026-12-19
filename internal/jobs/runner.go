package jobs

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"nitold/internal/catalog"
)

type Runner struct {
	store               *Store
	workers             int
	beat                time.Duration
	logRetention        time.Duration
	maintenanceInterval time.Duration
	trashPurge          func(context.Context) (int, error)
	mu                  sync.RWMutex
	handlers            map[string]Handler
}

func NewRunner(store *Store, workers int) *Runner {
	return &Runner{store: store, workers: max(workers, 1), beat: 20 * time.Second, maintenanceInterval: time.Hour, handlers: make(map[string]Handler)}
}
func (r *Runner) Register(kind string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[kind] = h
}

// SetLogRetention configures event cleanup before Run. Zero disables it.
func (r *Runner) SetLogRetention(d time.Duration) { r.logRetention = d }

// SetTrashPurge registers optional recycle bin cleanup before Run.
func (r *Runner) SetTrashPurge(retention time.Duration, fn func(context.Context) (int, error)) {
	r.trashPurge = nil
	if retention > 0 {
		r.trashPurge = fn
	}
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
	periodic := func(name string, fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(r.maintenanceInterval)
			defer t.Stop()
			for ctx.Err() == nil {
				if err := fn(ctx); err != nil && ctx.Err() == nil {
					slog.Error(name, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	if r.logRetention > 0 {
		periodic("prune job events", func(ctx context.Context) error {
			_, err := r.store.PruneEvents(ctx, r.logRetention)
			return err
		})
	}
	if r.trashPurge != nil {
		periodic("purge expired trash", func(ctx context.Context) error {
			_, err := r.trashPurge(ctx)
			return err
		})
	}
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
			code = ""
		}
		var partial *PluginCounts
		if j.Kind == KindPluginBatch {
			if counts, ok := result.(PluginCounts); ok {
				partial = &counts
			}
		}
		err = r.store.fail(op, j.ID, *j.LeaseOwner, j.LeaseToken, code, time.Second*time.Duration(j.Attempt), partial)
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
		firstStart := true
		report, err := scanner.ScanLibraryProgress(ctx, *j.LibraryID, func(p catalog.ScanProgress) {
			if eventErr != nil {
				return
			}
			if p.Total > 0 {
				progress(float64(p.Done) / float64(p.Total))
			}
			// Discovery and the first name are distinct: don't leave a single slow
			// archive looking idle until it finishes. Rate-limit subsequent starts.
			starting := firstStart && p.RelPath != ""
			if starting {
				firstStart = false
			}
			if !starting && p.Done != p.Total && time.Since(last) < time.Second {
				return
			}
			last = time.Now()
			current := ""
			if p.RelPath != "" {
				current = catalog.ScanDisplayPath(filepath.Base(p.RelPath))
			}
			_, eventErr = r.store.append(ctx, j.ID, "scan.progress", map[string]any{
				"done": p.Done, "total": p.Total, "discovered": p.Discovered,
				"created": p.Created, "updated": p.Updated, "skipped": p.Skipped, "failed": p.Failed,
				"current": current, "rel_path": catalog.ScanDisplayPath(p.RelPath),
			}, &j)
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
		return report, nil
	})
}
