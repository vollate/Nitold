package categories

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/authz"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/storage/pg"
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
	if !actor(user, p) {
		return pgx.ErrNoRows
	}
	return s.editItemsAs(ctx, user, id, ids, fn)
}

func (s *Service) editItemsAs(ctx context.Context, user, id uuid.UUID, ids []uuid.UUID, fn func(pgx.Tx, Category) error) error {
	return s.writeAs(ctx, user, func(tx pgx.Tx, p *authz.UserPolicy) error {
		c, err := category(ctx, tx, p, id, true)
		if err != nil {
			return err
		}
		if c.Kind != "static" {
			return ErrInvalidInput
		}
		if _, err := readmodel.LockBatch(ctx, tx, p, []uuid.UUID{c.LibraryID}, ids, false); err != nil {
			return err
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

// RemoveMembers is idempotent for visible non-members, but a hidden or
// cross-library input rejects the entire batch before any deletion.
func (s *Service) RemoveMembers(ctx context.Context, user, id uuid.UUID, ids []uuid.UUID) (int64, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return 0, ErrInvalidInput
	}
	var n int64
	err := s.editItemsAs(ctx, user, id, ids, func(tx pgx.Tx, _ Category) error {
		tag, err := tx.Exec(ctx, `DELETE FROM qi.category_archives WHERE category_id=$1 AND archive_id=ANY($2::uuid[])`, id, ids)
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Memberships intentionally omits zero counts. Unknown and unreadable input
// IDs are indistinguishable; this endpoint never grants archive access.
func (s *Service) Memberships(ctx context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]int64, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return nil, ErrInvalidInput
	}
	p, err := s.loader.Load(ctx, user)
	if err != nil {
		return nil, err
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	counts := map[uuid.UUID]int64{}
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT ca.category_id,count(*) FROM qi.category_archives ca JOIN qi.categories c ON c.id=ca.category_id JOIN qi.archives a ON a.id=ca.archive_id WHERE ca.archive_id=ANY($1::uuid[]) AND c.kind='static' AND `+visible+` AND `+f.SQL+` GROUP BY ca.category_id`, append([]any{ids}, f.Args...)...)
		if err != nil {
			return err
		}
		var id uuid.UUID
		var n int64
		_, err = pgx.ForEachRow(rows, []any{&id, &n}, func() error { counts[id] = n; return nil })
		return err
	})
	return counts, err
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
