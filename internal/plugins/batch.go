package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// Server-only scheduling metadata; manual batch requests cannot set these.
type batchPayload struct {
	BatchInput
	ImportGroup    string `json:"import_group,omitempty"`
	AutoHTTPPlugin string `json:"auto_http_plugin,omitempty"`
}

func (s *Service) EnqueueBatch(ctx context.Context, actor uuid.UUID, in BatchInput) (Document, error) {
	return s.enqueueBatch(ctx, actor, in, nil)
}

func (s *Service) enqueueBatch(ctx context.Context, actor uuid.UUID, in BatchInput, imported *importBatch) (out Document, e error) {
	if !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	if !in.valid() {
		return nil, ErrInvalid
	}
	p, e := s.policy(ctx, actor)
	if e != nil {
		if imported != nil && errors.Is(e, pgx.ErrNoRows) {
			return nil, fmt.Errorf("missing or inactive run-as account: %w", e)
		}
		return nil, e
	}
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		payload := batchPayload{BatchInput: in}
		var lib, scope *uuid.UUID
		if imported != nil {
			lib = &imported.library
			payload.ImportGroup = imported.group
		}
		var key string
		var http bool
		if e := tx.QueryRow(ctx, `select c.library_id,j.plugin_key,j.manifest->'capabilities' ? 'http'
 from qi.plugin_configs c join qi.js_plugins j on j.id=c.plugin_id
 where c.id=$1 and c.enabled and not (j.manifest->'types' ? 'login')
 and ($2::uuid is null or ('archive.imported'=any(c.hook_events) and c.run_as_user_id=$3 and (c.library_id is null or c.library_id=$2)))
 for share of c,j`, in.ConfigID, lib, actor).Scan(&scope, &key, &http); e != nil {
			return e
		}
		if imported != nil {
			ids, err := readmodel.LockManagedSubset(ctx, tx, p, *lib, in.ArchiveIDs)
			if err != nil {
				return err
			}
			if skipped := len(in.ArchiveIDs) - len(ids); skipped > 0 {
				slog.Warn("archive.imported unavailable or unauthorized", "config_id", in.ConfigID, "library_id", *lib, "skipped", skipped)
			}
			if len(ids) == 0 {
				return nil
			}
			payload.ArchiveIDs = ids
			if http {
				payload.DelayMS = jobs.ImportHTTPDelayMS
				payload.AutoHTTPPlugin = key
			}
		} else {
			libs, err := readmodel.LockBatch(ctx, tx, p, nil, in.ArchiveIDs, false)
			if err != nil {
				return err
			}
			lib = &libs[0]
			for _, l := range libs {
				if !p.HasLibraryManage(l) || scope != nil && l != *scope {
					return auth.ErrForbidden
				}
				if l != libs[0] {
					lib = nil
				}
			}
		}
		return tx.QueryRow(ctx, `insert into qi.jobs as j(kind,requested_by,payload,max_attempts,result,library_id) values($1,$2,$3,1,$4,$5) returning to_jsonb(j)`, jobs.KindPluginBatch, actor, payload, (jobs.PluginCounts{Total: len(payload.ArchiveIDs)}).Result(), lib).Scan(&out)
	})
	return
}

func (s *Service) HandleBatch(ctx context.Context, j jobs.Job, progress func(float64)) (any, error) {
	var in batchPayload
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
			doc, e := s.run(work, *j.RequestedBy, RunInput{ArchiveID: id, ConfigID: in.ConfigID, DryRun: in.DryRun, imported: in.ImportGroup != ""}, &j)
			if errors.Is(e, context.Canceled) || errors.Is(e, jobs.ErrLeaseLost) {
				return e
			}
			var outcome struct{ Changed bool }
			if e == nil {
				e = json.Unmarshal(doc, &outcome)
			}
			mu.Lock()
			defer mu.Unlock()
			// If authorization is lost before snapshot, there is no safe
			// plugin_runs target. Leave a bounded diagnostic, never payloads.
			if e != nil && counts.Failed == 0 {
				slog.Warn("plugin batch item failed", "job_id", j.ID, "config_id", in.ConfigID, "code", runErrorCode(e))
			}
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
