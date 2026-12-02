package personal

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/storage/pg"
)

// updated counts authorized archives set to the requested state, including
// those already in that state. No per-archive policy loads or write round trips.
func (s *Service) updateBatch(ctx context.Context, user uuid.UUID, ids []uuid.UUID, sql string, extra ...any) (int, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return 0, ErrInvalidInput
	}
	p, err := s.loader.Load(ctx, user)
	if err != nil {
		return 0, err
	}
	err = pg.WithUserTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		if _, err := readmodel.LockBatch(ctx, tx, p, nil, ids, false); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, sql, append([]any{ids}, extra...)...)
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}
func (s *Service) BatchSetFavorite(ctx context.Context, user uuid.UUID, ids []uuid.UUID, favorite bool) (int, error) {
	sql := `DELETE FROM qi.user_favorites USING unnest($1::uuid[]) x(id) WHERE user_id=qi.current_user_id() AND archive_id=x.id`
	if favorite {
		sql = `INSERT INTO qi.user_favorites(user_id,archive_id) SELECT qi.current_user_id(),id FROM unnest($1::uuid[]) x(id) ORDER BY id ON CONFLICT DO NOTHING`
	}
	return s.updateBatch(ctx, user, ids, sql)
}
func (s *Service) BatchSetReadStatus(ctx context.Context, user uuid.UUID, ids []uuid.UUID, status string) (int, error) {
	if !validStatus(status) {
		return 0, ErrInvalidInput
	}
	return s.updateBatch(ctx, user, ids, `INSERT INTO qi.user_archive_state(user_id,archive_id,read_status) SELECT qi.current_user_id(),id,$2::qi.read_status FROM unnest($1::uuid[]) x(id) ORDER BY id ON CONFLICT(user_id,archive_id) DO UPDATE SET read_status=excluded.read_status,updated_at=now(),row_version=qi.user_archive_state.row_version+1`, status)
}
