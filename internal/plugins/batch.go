package plugins

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
	"nitold/internal/auth"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/jobs"
	"nitold/internal/storage/pg"
	"sync"
)

type BatchInput struct {
	ConfigID   uuid.UUID   `json:"config_id"`
	ArchiveIDs []uuid.UUID `json:"archive_ids"`
	DryRun     *bool       `json:"dry_run"`
}

func (s *Service) EnqueueBatch(ctx context.Context, actor uuid.UUID, in BatchInput) (out Document, e error) {
	if !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	if !readmodel.ValidBatchIDs(in.ArchiveIDs) {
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
		return tx.QueryRow(ctx, `insert into qi.jobs as j(kind,requested_by,payload,max_attempts) values($1,$2,$3,1) returning to_jsonb(j)`, jobs.KindPluginBatch, actor, in).Scan(&out)
	})
	return
}
func (s *Service) HandleBatch(ctx context.Context, j jobs.Job, progress func(float64)) (any, error) {
	var in BatchInput
	if json.Unmarshal(j.Payload, &in) != nil || j.RequestedBy == nil || !readmodel.ValidBatchIDs(in.ArchiveIDs) {
		return nil, ErrInvalid
	}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(2)
	var mu sync.Mutex
	done, failed := 0, 0
	for _, id := range in.ArchiveIDs {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			_, e := s.run(ctx, *j.RequestedBy, RunInput{ArchiveID: id, ConfigID: in.ConfigID, DryRun: in.DryRun}, j.ID)
			mu.Lock()
			defer mu.Unlock()
			done++
			if e != nil {
				failed++
			}
			progress(float64(done) / float64(len(in.ArchiveIDs)))
			return s.jobs.AppendOwnedEvent(ctx, j, "plugin.progress", map[string]any{"done": done, "failed": failed, "total": len(in.ArchiveIDs)})
		})
	}
	if e := g.Wait(); e != nil {
		return nil, e
	}
	if failed > 0 {
		return nil, errExecution
	}
	return map[string]int{"completed": done}, nil
}
