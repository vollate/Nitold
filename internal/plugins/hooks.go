package plugins

import (
	"context"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TriggerImported queues work after publication. EnqueueBatch rechecks both
// configuration scope and the run-as user's current archive permissions.
func (s *Service) TriggerImported(ctx context.Context, libraryID uuid.UUID, archiveIDs []uuid.UUID) error {
	if !s.settings.PluginsEnabled || len(archiveIDs) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `select c.id,c.run_as_user_id from qi.plugin_configs c
 join qi.js_plugins j on j.id=c.plugin_id join qi.users u on u.id=c.run_as_user_id and u.status='active'
 where c.enabled and 'archive.imported'=any(c.hook_events) and (c.library_id is null or c.library_id=$1)
 and c.run_as_user_id is not null and not (j.manifest->'types' ? 'login') order by j.plugin_key,c.id`, libraryID)
	if err != nil {
		return err
	}
	type hook struct{ Config, Actor uuid.UUID }
	hooks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hook])
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(archiveIDs))
	seen := make(map[uuid.UUID]bool, len(archiveIDs))
	for _, id := range archiveIDs {
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	dryRun := false
	for _, h := range hooks {
		for chunk := range slices.Chunk(ids, 200) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := s.EnqueueBatch(ctx, h.Actor, BatchInput{ConfigID: h.Config, ArchiveIDs: chunk, DryRun: &dryRun}); err != nil {
				slog.Warn("enqueue archive.imported hook", "config_id", h.Config, "err", err)
			}
		}
	}
	return nil
}
