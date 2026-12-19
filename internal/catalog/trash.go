package catalog

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/authz"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/storage/pg"
)

var (
	ErrArchiveBusy          = errors.New("archive has active running jobs")
	ErrTrashStorageReadOnly = errors.New("trash storage is read-only")
	ErrTrashDeleteFailed    = errors.New("trash source deletion failed")
)

type TrashedArchive struct {
	ID          uuid.UUID  `json:"id"`
	LibraryID   uuid.UUID  `json:"library_id"`
	LibraryName string     `json:"library_name"`
	Title       string     `json:"title"`
	LastPath    string     `json:"last_path"`
	PageCount   int        `json:"page_count"`
	LabelCount  int        `json:"label_count"`
	TrashedAt   time.Time  `json:"trashed_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

func (s *Service) ListTrashedArchives(ctx context.Context, p *authz.UserPolicy, lib *uuid.UUID, query string, limit, offset int, retention time.Duration) ([]TrashedArchive, int, error) {
	libs, err := s.missingScope(p, lib)
	if err != nil {
		return nil, 0, err
	}
	if limit < 1 || limit > 100 || offset < 0 || !validText(query, 4096) {
		return nil, 0, ErrInvalidInput
	}
	var items []TrashedArchive
	var total int
	err = s.pool.QueryRow(ctx, `WITH matches AS (
 SELECT a.id,a.library_id,a.title,a.trashed_at,a.active_revision_id FROM qi.archives a
 WHERE a.status='trashed' AND ($1::uuid[] IS NULL OR a.library_id=ANY($1))
 AND ($2='' OR strpos(lower(a.title),lower($2))>0 OR EXISTS(SELECT FROM qi.archive_locations x WHERE x.archive_id=a.id AND strpos(lower(x.object_key),lower($2))>0))
 ), page AS (SELECT * FROM matches ORDER BY trashed_at DESC,id LIMIT $3 OFFSET $4), details AS (
 SELECT a.id,a.library_id,l.name AS library_name,a.title,a.trashed_at,coalesce(r.page_count,0) AS page_count,
 coalesce((SELECT object_key FROM qi.archive_locations x WHERE x.archive_id=a.id ORDER BY last_verified_at DESC NULLS LAST,is_primary DESC,id LIMIT 1),'') AS last_path,
 (SELECT count(*) FROM qi.archive_labels al JOIN qi.labels lb ON lb.id=al.label_id WHERE al.archive_id=a.id AND NOT lb.is_system) AS label_count
 FROM page a JOIN qi.libraries l ON l.id=a.library_id LEFT JOIN qi.archive_revisions r ON r.id=a.active_revision_id)
 SELECT coalesce(jsonb_agg(details ORDER BY trashed_at DESC,id),'[]'),(SELECT count(*) FROM matches) FROM details`, libs, query, limit, offset).Scan(&items, &total)
	if retention > 0 {
		for i := range items {
			expires := items[i].TrashedAt.Add(retention)
			items[i].ExpiresAt = &expires
		}
	}
	return items, total, err
}

// Match scanner publication and library deletion lock order: libraries first,
// then archives, then their jobs. Never use an unlocked root after a path edit.
func lockTrashLibraries(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, lib *uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT l.id FROM qi.libraries l WHERE ($2::uuid IS NULL OR l.id=$2)
 AND l.id IN (SELECT library_id FROM qi.archives WHERE id=ANY($1::uuid[]) OR ($1 IS NULL AND status='trashed'))
 ORDER BY l.id FOR NO KEY UPDATE`, ids, lib)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// The archive FOR UPDATE lock excludes new job FKs; lock even queued jobs so
// workers cannot claim them between the running check and a disk operation.
func lockArchiveJobs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT coalesce(bool_or(status='running'),false) FROM (
 SELECT status FROM qi.jobs WHERE archive_id=ANY($1::uuid[]) ORDER BY id FOR UPDATE) locked`, ids).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrArchiveBusy
	}
	return nil
}

// One event per archive retains the library and object identity even after
// purge and avoids an unbounded details payload for whole-library operations.
func auditTrash(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action string, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome)
 SELECT $1,library_id,$2,'archive',id::text,'allowed' FROM qi.archives WHERE id=ANY($3::uuid[])`, actor, action, ids)
	return err
}

func (s *Service) TrashArchives(ctx context.Context, actor uuid.UUID, policy *authz.UserPolicy, ids []uuid.UUID) (int, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return 0, ErrInvalidInput
	}
	if policy == nil || policy.UserID != actor {
		return 0, pgx.ErrNoRows
	}
	p, err := s.loader.Load(ctx, actor)
	if err != nil {
		return 0, err
	}
	err = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		if _, err := lockTrashLibraries(ctx, tx, ids, nil); err != nil {
			return err
		}
		libs, err := readmodel.LockBatch(ctx, tx, p, nil, ids, true)
		if err != nil {
			return err
		}
		for _, lib := range libs {
			if !p.HasLibraryManage(lib) || !policy.HasLibraryManage(lib) {
				return s.forbidden
			}
		}
		if err := lockArchiveJobs(ctx, tx, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE qi.archives SET status='trashed',trashed_at=now(),trashed_by=$2,updated_at=now()
 WHERE id=ANY($1::uuid[]) AND status='ready'`, ids, actor); err != nil {
			return err
		}
		return auditTrash(ctx, tx, &actor, "archive.trash", ids)
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}

func (s *Service) RestoreTrashedArchives(ctx context.Context, actor uuid.UUID, p *authz.UserPolicy, ids []uuid.UUID) (int, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return 0, ErrInvalidInput
	}
	if _, err := s.missingScope(p, nil); err != nil || p.UserID != actor {
		return 0, s.forbidden
	}
	var restored []uuid.UUID
	err := pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		libs, err := lockTrashLibraries(ctx, tx, ids, nil)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT a.id,a.library_id,l.root_path,
 coalesce((SELECT object_key FROM qi.archive_locations x WHERE x.archive_id=a.id ORDER BY last_verified_at DESC NULLS LAST,is_primary DESC,id LIMIT 1),'')
 FROM qi.archives a JOIN qi.libraries l ON l.id=a.library_id WHERE a.status='trashed' AND a.id=ANY($1::uuid[])
 AND a.library_id=ANY($2::uuid[]) ORDER BY a.id FOR UPDATE OF a`, ids, libs)
		if err != nil {
			return err
		}
		type target struct {
			ID, Library uuid.UUID
			Root, Key   string
		}
		targets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[target])
		if err != nil {
			return err
		}
		for _, t := range targets {
			if !p.HasLibraryManage(t.Library) {
				return s.forbidden
			}
			restored = append(restored, t.ID)
		}
		var missing []uuid.UUID
		for _, t := range targets {
			if s.trashSourceMissing(t.Root, t.Key) {
				missing = append(missing, t.ID)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE qi.archives SET status=CASE WHEN id=ANY($2::uuid[]) THEN 'missing'::qi.archive_status ELSE 'ready'::qi.archive_status END,
 trashed_at=NULL,trashed_by=NULL,updated_at=now() WHERE id=ANY($1::uuid[])`, restored, missing); err != nil {
			return err
		}
		return auditTrash(ctx, tx, &actor, "archive.restore", restored)
	})
	if err != nil {
		return 0, err
	}
	return len(restored), nil
}

func (s *Service) PurgeTrashedArchives(ctx context.Context, actor uuid.UUID, p *authz.UserPolicy, ids []uuid.UUID) (int, error) {
	if !readmodel.ValidBatchIDs(ids) {
		return 0, ErrInvalidInput
	}
	return s.purgeTrash(ctx, &actor, p, ids, nil, nil)
}

func (s *Service) EmptyTrash(ctx context.Context, actor uuid.UUID, p *authz.UserPolicy, lib *uuid.UUID) (int, error) {
	if lib == nil && (p == nil || p.Role != authz.RoleAdmin) {
		return 0, s.forbidden
	}
	return s.purgeTrash(ctx, &actor, p, nil, lib, nil)
}

// Only the expiry worker supplies a cutoff. Recheck it under lock: a selected
// archive may have been restored and trashed again since the worker listed it.
func (s *Service) purgeTrash(ctx context.Context, actor *uuid.UUID, p *authz.UserPolicy, ids []uuid.UUID, lib *uuid.UUID, cutoff *time.Time) (int, error) {
	if cutoff == nil {
		if _, err := s.missingScope(p, lib); err != nil || actor == nil || p.UserID != *actor {
			return 0, s.forbidden
		}
	}
	var deleted int
	purge := func(tx pgx.Tx) error {
		libs, err := lockTrashLibraries(ctx, tx, ids, lib)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id,library_id FROM qi.archives WHERE status='trashed'
 AND ($1::uuid[] IS NULL OR id=ANY($1)) AND library_id=ANY($2::uuid[])
 AND ($3::timestamptz IS NULL OR trashed_at<$3) ORDER BY id FOR UPDATE`, ids, libs, cutoff)
		if err != nil {
			return err
		}
		var id, library uuid.UUID
		var verified []uuid.UUID
		_, err = pgx.ForEachRow(rows, []any{&id, &library}, func() error {
			if cutoff == nil && !p.HasLibraryManage(library) {
				return s.forbidden
			}
			verified = append(verified, id)
			return nil
		})
		if err != nil || len(verified) == 0 {
			return err
		}
		if err := lockArchiveJobs(ctx, tx, verified); err != nil {
			return err
		}
		if err := auditTrash(ctx, tx, actor, "archive.purge", verified); err != nil {
			return err
		}
		if s.libraryRoot != "" {
			if err := s.deleteTrashSources(ctx, tx, verified); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `SELECT qi.purge_trashed_archives($1::uuid[])`, verified).Scan(&deleted)
	}
	var err error
	if actor == nil {
		err = pg.WithTx(ctx, s.pool, purge)
	} else {
		err = pg.WithUserTx(ctx, s.pool, *actor, purge)
	}
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *Service) PurgeExpiredTrash(ctx context.Context, retention time.Duration) (int, error) {
	if retention <= 0 {
		return 0, nil
	}
	var cutoff time.Time
	if err := s.pool.QueryRow(ctx, `SELECT now()-$1::bigint*interval '1 microsecond'`, retention.Microseconds()).Scan(&cutoff); err != nil {
		return 0, err
	}
	// Advance past failed rows too, so a full batch of busy or read-only
	// archives cannot starve later entries (or keep the worker spinning).
	type candidate struct {
		At time.Time
		ID uuid.UUID
	}
	var last candidate
	var total int
	for {
		rows, err := s.pool.Query(ctx, `SELECT trashed_at,id FROM qi.archives WHERE status='trashed'
 AND trashed_at<$1 AND (trashed_at,id)>($2,$3) ORDER BY trashed_at,id LIMIT 100`, cutoff, last.At, last.ID)
		if err != nil {
			return total, err
		}
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
		if err != nil {
			return total, err
		}
		for _, item := range batch {
			last = item
			n, err := s.purgeTrash(ctx, nil, nil, []uuid.UUID{item.ID}, nil, &cutoff)
			if errors.Is(err, ErrArchiveBusy) || errors.Is(err, ErrTrashStorageReadOnly) || errors.Is(err, ErrTrashDeleteFailed) {
				slog.Warn("skipping expired archive", "archive_id", item.ID, "err", err)
				continue
			}
			if err != nil {
				return total, err
			}
			total += n
		}
		if len(batch) < 100 {
			return total, nil
		}
	}
}
