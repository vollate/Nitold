package catalog

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/authz"
	"nitold/internal/storage/pg"
)

type MissingArchive struct {
	ID          uuid.UUID `json:"id"`
	LibraryID   uuid.UUID `json:"library_id"`
	LibraryName string    `json:"library_name"`
	Title       string    `json:"title"`
	LastPath    string    `json:"last_path"`
	PageCount   int       `json:"page_count"`
	LabelCount  int       `json:"label_count"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// A nil scope means unrestricted admin; a manager must have at least one grant.
func (s *Service) missingScope(p *authz.UserPolicy, lib *uuid.UUID) ([]uuid.UUID, error) {
	if p == nil || p.Status != "active" {
		return nil, s.forbidden
	}
	if lib != nil {
		if !p.HasLibraryManage(*lib) {
			return nil, s.forbidden
		}
		return []uuid.UUID{*lib}, nil
	}
	if p.Role == authz.RoleAdmin {
		return nil, nil
	}
	var ids []uuid.UUID
	for id := range p.Libraries {
		if p.HasLibraryManage(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, s.forbidden
	}
	return ids, nil
}
func (s *Service) ListMissingArchives(ctx context.Context, p *authz.UserPolicy, lib *uuid.UUID, query string, limit, offset int) ([]MissingArchive, int, error) {
	ids, err := s.missingScope(p, lib)
	if err != nil {
		return nil, 0, err
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, 0, ErrInvalidInput
	}
	var items []MissingArchive
	var total int
	err = s.pool.QueryRow(ctx, `WITH matches AS (
 SELECT a.id,a.library_id,a.title,a.updated_at,a.active_revision_id FROM qi.archives a WHERE a.status='missing' AND ($1::uuid[] IS NULL OR a.library_id=ANY($1))
 AND ($2='' OR strpos(lower(a.title),lower($2))>0 OR EXISTS(SELECT FROM qi.archive_locations x WHERE x.archive_id=a.id AND strpos(lower(x.object_key),lower($2))>0))
 ), page AS (SELECT * FROM matches ORDER BY updated_at DESC,id LIMIT $3 OFFSET $4), details AS (
 SELECT a.id,a.library_id,l.name AS library_name,a.title,a.updated_at,coalesce(r.page_count,0) AS page_count,
 coalesce((SELECT object_key FROM qi.archive_locations x WHERE x.archive_id=a.id ORDER BY last_verified_at DESC NULLS LAST,is_primary DESC,id LIMIT 1),'') AS last_path,
 (SELECT count(*) FROM qi.archive_labels al JOIN qi.labels lb ON lb.id=al.label_id WHERE al.archive_id=a.id AND NOT lb.is_system) AS label_count
 FROM page a JOIN qi.libraries l ON l.id=a.library_id LEFT JOIN qi.archive_revisions r ON r.id=a.active_revision_id)
 SELECT coalesce(jsonb_agg(details ORDER BY updated_at DESC,id),'[]'),(SELECT count(*) FROM matches) FROM details`, ids, query, limit, offset).Scan(&items, &total)
	return items, total, err
}

func (s *Service) DeleteMissingArchives(ctx context.Context, p *authz.UserPolicy, archiveIDs []uuid.UUID) (int, error) {
	if _, err := s.missingScope(p, nil); err != nil {
		return 0, err
	}
	if len(archiveIDs) == 0 {
		return 0, ErrInvalidInput
	}
	return s.deleteMissing(ctx, p, archiveIDs, nil)
}
func (s *Service) ClearMissingArchives(ctx context.Context, p *authz.UserPolicy, lib *uuid.UUID) (int, error) {
	if _, err := s.missingScope(p, lib); err != nil {
		return 0, err
	}
	if lib == nil && p.Role != authz.RoleAdmin {
		return 0, s.forbidden
	}
	return s.deleteMissing(ctx, p, nil, lib)
}
func (s *Service) deleteMissing(ctx context.Context, p *authz.UserPolicy, ids []uuid.UUID, lib *uuid.UUID) (int, error) {
	var deleted int
	err := pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id,library_id FROM qi.archives WHERE status='missing' AND ($1::uuid[] IS NULL OR id=ANY($1)) AND ($2::uuid IS NULL OR library_id=$2) ORDER BY id FOR UPDATE`, ids, lib)
		if err != nil {
			return err
		}
		var id, l uuid.UUID
		var verified []uuid.UUID
		_, err = pgx.ForEachRow(rows, []any{&id, &l}, func() error {
			if !p.HasLibraryManage(l) {
				return s.forbidden
			}
			verified = append(verified, id)
			return nil
		})
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT qi.delete_missing_archives($1::uuid[])`, verified).Scan(&deleted)
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
