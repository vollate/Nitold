package categories

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/authz"
)

func uniqueIDs(ids []uuid.UUID) bool {
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		if id == uuid.Nil || seen[id] {
			return false
		}
		seen[id] = true
	}
	return len(ids) > 0
}

// The category lock serializes ordering changes. Lock target archives in a
// stable order, then recheck scope in a new statement after any lock wait.
func (s *Service) editItems(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID, fn func(pgx.Tx, Category) error) error {
	if !uniqueIDs(ids) {
		return ErrInvalidInput
	}
	return s.write(ctx, user, p, func(tx pgx.Tx, p *authz.UserPolicy) error {
		c, err := category(ctx, tx, p, id, true)
		if err != nil {
			return err
		}
		if c.Kind != "static" {
			return ErrInvalidInput
		}
		f := authz.BuildArchiveSQL(*p, []uuid.UUID{c.LibraryID}, false, 2)
		sql := ` FROM qi.archives a WHERE a.id=ANY($1::uuid[]) AND ` + f.SQL
		args := append([]any{ids}, f.Args...)
		rows, err := tx.Query(ctx, `SELECT a.id `+sql+` ORDER BY a.id FOR SHARE OF a`, args...)
		if err != nil {
			return err
		}
		n, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if len(n) != len(ids) {
			return pgx.ErrNoRows
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) `+sql, args...).Scan(&count); err != nil {
			return err
		}
		if count != len(ids) {
			return pgx.ErrNoRows
		}
		return fn(tx, c)
	})
}
func (s *Service) AddArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID) error {
	_, err := s.AddMembers(ctx, user, p, id, ids)
	return err
}
func (s *Service) AddMembers(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID) (int64, error) {
	var count int64
	err := s.editItems(ctx, user, p, id, ids, func(tx pgx.Tx, c Category) error {
		tag, err := tx.Exec(ctx, `INSERT INTO qi.category_archives(category_id,library_id,archive_id,position) SELECT $1,$2,x.id,(SELECT coalesce(max(position),-1) FROM qi.category_archives WHERE category_id=$1)+x.ord FROM unnest($3::uuid[]) WITH ORDINALITY x(id,ord) ON CONFLICT(category_id,archive_id) DO NOTHING`, id, c.LibraryID, ids)
		count = tag.RowsAffected()
		return err
	})
	return count, err
}
func (s *Service) RemoveArchive(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id, archiveID uuid.UUID) error {
	return s.editItems(ctx, user, p, id, []uuid.UUID{archiveID}, func(tx pgx.Tx, _ Category) error {
		tag, err := tx.Exec(ctx, `DELETE FROM qi.category_archives WHERE category_id=$1 AND archive_id=$2`, id, archiveID)
		if err == nil && tag.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		return err
	})
}

// ReorderArchives replaces the relative order of the supplied members. Other
// members (including unreadable archives) are untouched. The supplied group
// follows any omitted members; callers may send the whole visible sequence.
func (s *Service) ReorderArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID) error {
	return s.editItems(ctx, user, p, id, ids, func(tx pgx.Tx, _ Category) error {
		tag, err := tx.Exec(ctx, `UPDATE qi.category_archives ca SET position=(SELECT coalesce(max(position),-1) FROM qi.category_archives WHERE category_id=$1 AND NOT(archive_id=ANY($2::uuid[])))+x.ord FROM unnest($2::uuid[]) WITH ORDINALITY x(id,ord) WHERE ca.category_id=$1 AND ca.archive_id=x.id`, id, ids)
		if err == nil && tag.RowsAffected() != int64(len(ids)) {
			return pgx.ErrNoRows
		}
		return err
	})
}
