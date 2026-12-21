package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type importBatch struct {
	library uuid.UUID
	group   string
}

// TriggerImported queues work after publication. enqueueBatch rechecks both
// configuration scope and the run-as user's current archive permissions.
func (s *Service) TriggerImported(ctx context.Context, libraryID uuid.UUID, archiveIDs []uuid.UUID) error {
	if !s.settings.PluginsEnabled || len(archiveIDs) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `select c.id,c.run_as_user_id from qi.plugin_configs c
 join qi.js_plugins j on j.id=c.plugin_id
 where c.enabled and 'archive.imported'=any(c.hook_events) and (c.library_id is null or c.library_id=$1)
 and c.run_as_user_id is not null and not (j.manifest->'types' ? 'login') order by j.manifest->'capabilities' ? 'http',j.plugin_key,c.id`, libraryID)
	if err != nil {
		return err
	}
	type hook struct{ Config, Actor uuid.UUID }
	hooks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hook])
	if err != nil || len(hooks) == 0 {
		return err
	}
	ids := make([]uuid.UUID, 0, len(archiveIDs))
	seen := make(map[uuid.UUID]bool, len(archiveIDs))
	for _, id := range archiveIDs {
		if id != uuid.Nil && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	var failures []error
	dryRun := false
	for chunk := range slices.Chunk(ids, 200) {
		// Two plugins applying to the same import concurrently otherwise
		// invalidate one another's metadata/label version snapshots.
		batch := importBatch{libraryID, uuid.NewString()}
		for _, h := range hooks {
			if ctx.Err() != nil {
				return errors.Join(append(failures, ctx.Err())...)
			}
			if _, err := s.enqueueBatch(ctx, h.Actor, BatchInput{ConfigID: h.Config, ArchiveIDs: chunk, DryRun: &dryRun}, &batch); err != nil {
				failures = append(failures, fmt.Errorf("enqueue config %s as %s (%d archives): %w", h.Config, h.Actor, len(chunk), err))
			}
		}
	}
	return errors.Join(failures...)
}
