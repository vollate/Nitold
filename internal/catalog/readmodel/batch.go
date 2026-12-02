package readmodel

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"quic-image/internal/authz"
)

// ValidBatchIDs rejects duplicates instead of silently changing request counts.
func ValidBatchIDs(ids []uuid.UUID) bool {
	if len(ids) == 0 || len(ids) > 200 {
		return false
	}
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		if id == uuid.Nil || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// LockBatch checks every requested archive, taking locks in UUID order. As in
// LockVisible, repeat the visibility check after any lock wait (new snapshot).
// Return library IDs only after all requested archives pass both checks.
func LockBatch(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, libraries, ids []uuid.UUID, exclusive bool) ([]uuid.UUID, error) {
	f := authz.BuildArchiveSQL(*p, libraries, false, 2)
	sql := `SELECT a.library_id FROM unnest($1::uuid[]) x(id) JOIN qi.archives a ON a.id=x.id WHERE ` + f.SQL + ` ORDER BY a.id`
	args := append([]any{ids}, f.Args...)
	lock := " FOR SHARE OF a"
	if exclusive {
		lock = " FOR UPDATE OF a"
	}
	collect := func(suffix string) ([]uuid.UUID, error) {
		rows, err := tx.Query(ctx, sql+suffix, args...)
		if err != nil {
			return nil, err
		}
		libs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err == nil && len(libs) != len(ids) {
			return nil, pgx.ErrNoRows
		}
		return libs, err
	}
	if _, err := collect(lock); err != nil {
		return nil, err
	}
	return collect("")
}
