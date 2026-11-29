// Package personal owns user-scoped reader state. Policy loading belongs to
// authz; no personal query runs outside a transaction with app.user_id set.
package personal

import (
	"context"
	"errors"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"quic-image/internal/authz"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/storage/pg"
)

var ErrInvalidInput = errors.New("invalid personal input")
var ErrVersionConflict = errors.New("progress row version conflict")

type Progress struct {
	ArchiveID    uuid.UUID `json:"archive_id"`
	RevisionID   uuid.UUID `json:"revision_id"`
	CurrentPage  *int      `json:"current_page"`
	FurthestPage *int      `json:"furthest_page"`
	PageOffset   float64   `json:"page_offset"`
	Continuity   string    `json:"continuity"`
	ReadStatus   string    `json:"read_status"`
	RowVersion   int64     `json:"row_version"`
	IsNew        bool      `json:"is_new"`
}

func (p *Progress) dest() []any {
	return []any{&p.ArchiveID, &p.RevisionID, &p.CurrentPage, &p.FurthestPage, &p.PageOffset, &p.Continuity, &p.RowVersion}
}

const progressFields = `archive_id,revision_id,current_page,furthest_page,page_offset,continuity,row_version`

type Service struct {
	pool   *pgxpool.Pool
	loader *authz.Loader
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader) *Service { return &Service{pool, loader} }

type activeRevision struct {
	id        uuid.UUID
	pageCount int
}

func (s *Service) withArchive(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, fn func(pgx.Tx, activeRevision) error) error {
	if policy == nil || policy.UserID != userID {
		return pgx.ErrNoRows
	}
	// Like catalog mutations, personal mutations must not trust cached ACLs.
	// Load is authz's separate, read-only primary snapshot (no personal tables).
	p, err := s.loader.Load(ctx, userID)
	if err != nil {
		return err
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	return pg.WithUserTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		if err := readmodel.LockVisible(ctx, tx, policy, id, false); err != nil {
			return err
		}
		var active activeRevision
		err := tx.QueryRow(ctx, `SELECT r.id,r.page_count FROM qi.archives a JOIN qi.archive_revisions r ON r.id=a.active_revision_id WHERE a.id=$1 AND `+f.SQL, append([]any{id}, f.Args...)...).Scan(&active.id, &active.pageCount)
		if err != nil {
			return err
		}
		return fn(tx, active)
	})
}
func (s *Service) OpenArchive(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID) (out Progress, err error) {
	err = s.withArchive(ctx, userID, policy, id, func(tx pgx.Tx, _ activeRevision) error {
		if err := tx.QueryRow(ctx, `SELECT `+progressFields+` FROM qi.resume_revision_progress($1)`, id).Scan(out.dest()...); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT read_status::text FROM qi.user_archive_state WHERE archive_id=$1 AND user_id=$2`, id, userID).Scan(&out.ReadStatus)
	})
	return
}
func validateProgress(page, count int, offset float64, version int64) error {
	if page < 1 || page > count || math.IsNaN(offset) || offset < 0 || offset > 1 || version < 1 {
		return ErrInvalidInput
	}
	return nil
}
func validStatus(v string) bool { return v == "unread" || v == "in_progress" || v == "read" }
func pageStatus(page, count int) string {
	if page == count {
		return "read"
	}
	return "in_progress"
}

// UpdateProgress only mutates the active revision. A superseded tab must open
// the new revision to inherit progress before it can advance archive state.
func (s *Service) UpdateProgress(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id, revisionID uuid.UUID, currentPage int, pageOffset float64, rowVersion int64) (out Progress, err error) {
	err = s.withArchive(ctx, userID, policy, id, func(tx pgx.Tx, a activeRevision) error {
		if a.id != revisionID {
			return pgx.ErrNoRows
		}
		if err := validateProgress(currentPage, a.pageCount, pageOffset, rowVersion); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `UPDATE qi.user_revision_progress SET current_page=$4,furthest_page=greatest(furthest_page,$4),page_offset=$5,row_version=row_version+1,updated_at=now()
 WHERE user_id=$1 AND archive_id=$2 AND revision_id=$3 AND row_version=$6 RETURNING `+progressFields, userID, id, revisionID, currentPage, pageOffset, rowVersion).Scan(out.dest()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrVersionConflict
		}
		if err != nil {
			return err
		}
		// Enum order is unread < in_progress < read. Revisiting an earlier page does
		// not undo completion; only an explicit SetReadStatus can lower the status.
		return tx.QueryRow(ctx, `UPDATE qi.user_archive_state SET last_read_at=now(),updated_at=now(),row_version=row_version+1,read_status=greatest(read_status,$3::qi.read_status) WHERE user_id=$1 AND archive_id=$2 RETURNING read_status::text,(seen_revision_id IS DISTINCT FROM $4::uuid)`, userID, id, pageStatus(currentPage, a.pageCount), revisionID).Scan(&out.ReadStatus, &out.IsNew)
	})
	return
}
func (s *Service) SetReadStatus(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, status string) error {
	return s.withArchive(ctx, userID, policy, id, func(tx pgx.Tx, _ activeRevision) error {
		if !validStatus(status) {
			return ErrInvalidInput
		}
		_, err := tx.Exec(ctx, `INSERT INTO qi.user_archive_state(user_id,archive_id,read_status) VALUES($1,$2,$3) ON CONFLICT(user_id,archive_id) DO UPDATE SET read_status=excluded.read_status,updated_at=now(),row_version=qi.user_archive_state.row_version+1`, userID, id, status)
		return err
	})
}
