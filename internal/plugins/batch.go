package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
	"nitold/internal/auth"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/jobs"
	"nitold/internal/storage/pg"
)

type BatchInput struct {
	ConfigID   uuid.UUID   `json:"config_id"`
	ArchiveIDs []uuid.UUID `json:"archive_ids"`
	DryRun     *bool       `json:"dry_run"`
	DelayMS    int         `json:"delay_ms"`
}

func (in BatchInput) valid() bool {
	return in.DelayMS >= 0 && in.DelayMS <= 600_000 && readmodel.ValidBatchIDs(in.ArchiveIDs)
}

func (s *Service) EnqueueBatch(ctx context.Context, actor uuid.UUID, in BatchInput) (out Document, e error) {
	if !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	if !in.valid() {
		return nil, ErrInvalid
	}
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		var lib *uuid.UUID
		if e := tx.QueryRow(ctx, `select c.library_id from qi.plugin_configs c join qi.js_plugins j on j.id=c.plugin_id where c.id=$1 and c.enabled and not (j.manifest->'types' ? 'login') for share of c,j`, in.ConfigID).Scan(&lib); e != nil {
			return e
		}
		libs, e := readmodel.LockBatch(ctx, tx, p, nil, in.ArchiveIDs, false)
		if e != nil {
			return e
		}
		for _, l := range libs {
			if !p.HasLibraryManage(l) || lib != nil && l != *lib {
				return auth.ErrForbidden
			}
		}
		return tx.QueryRow(ctx, `insert into qi.jobs as j(kind,requested_by,payload,max_attempts,result) values($1,$2,$3,1,$4) returning to_jsonb(j)`, jobs.KindPluginBatch, actor, in, (jobs.PluginCounts{Total: len(in.ArchiveIDs)}).Result()).Scan(&out)
	})
	return
}

func (s *Service) HandleBatch(ctx context.Context, j jobs.Job, progress func(float64)) (any, error) {
	var in BatchInput
	if json.Unmarshal(j.Payload, &in) != nil || j.RequestedBy == nil || !in.valid() {
		return nil, ErrInvalid
	}
	counts := jobs.PluginCounts{Total: len(in.ArchiveIDs)}
	g, work := errgroup.WithContext(ctx)
	if in.DelayMS > 0 {
		// A delay is a quiet period after completion, not a staggered start.
		g.SetLimit(1)
	} else {
		g.SetLimit(2)
	}
	var mu sync.Mutex
	for i, id := range in.ArchiveIDs {
		if work.Err() != nil {
			break
		}
		g.Go(func() error {
			if i > 0 && in.DelayMS > 0 {
				select {
				case <-work.Done():
					return work.Err()
				case <-time.After(time.Duration(in.DelayMS) * time.Millisecond):
				}
			}
			// Go can wait for a worker slot; check again before starting work.
			if work.Err() != nil {
				return work.Err()
			}
			doc, e := s.run(work, *j.RequestedBy, RunInput{ArchiveID: id, ConfigID: in.ConfigID, DryRun: in.DryRun}, &j)
			if errors.Is(e, context.Canceled) || errors.Is(e, jobs.ErrLeaseLost) {
				return e
			}
			var outcome struct{ Changed bool }
			if e == nil {
				e = json.Unmarshal(doc, &outcome)
			}
			mu.Lock()
			defer mu.Unlock()
			countStep(&counts, outcome.Changed, e != nil)
			progress(float64(counts.Done) / float64(counts.Total))
			return s.jobs.AppendOwnedEvent(work, j, "plugin.progress", counts.Event())
		})
	}
	if e := g.Wait(); e != nil {
		return counts, e
	}
	if e := ctx.Err(); e != nil {
		return counts, e
	}
	if counts.Failed > 0 {
		return counts, errExecution
	}
	return counts.Result(), nil
}
