package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"quic-image/internal/authz"
	"quic-image/internal/cache"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/media"
	"quic-image/internal/storage/pg"
)

type Service struct {
	pool      *pgxpool.Pool
	loader    *authz.Loader
	forbidden error
	shared    *cache.RedisClient
}

// NewService takes auth.ErrForbidden from the composition root: auth itself
// depends on catalog's normalizer and cannot be imported here.
func NewService(pool *pgxpool.Pool, loader *authz.Loader, forbidden error) *Service {
	if forbidden == nil {
		panic("catalog: nil forbidden sentinel")
	}
	return &Service{pool: pool, loader: loader, forbidden: forbidden}
}

func (s *Service) ListLibraries(ctx context.Context, p *authz.UserPolicy) ([]LibrarySummary, error) {
	if p == nil {
		return nil, pgx.ErrNoRows
	}
	ids := []uuid.UUID{}
	admin := p.Status == "active" && p.Role == authz.RoleAdmin
	for id := range p.Libraries {
		if p.HasLibraryRead(id) {
			ids = append(ids, id)
		}
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	rows, err := s.pool.Query(ctx, `SELECT b.id,b.name,b.root_path,b.default_label_visible,(SELECT count(*) FROM qi.archives a WHERE a.library_id=b.id AND `+f.SQL+`) FROM qi.libraries b WHERE $1 OR b.id=ANY($2::uuid[]) ORDER BY b.name,b.id`, append([]any{admin, ids}, f.Args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (v LibrarySummary, err error) {
		err = row.Scan(&v.ID, &v.Name, &v.RootPath, &v.DefaultLabelVisible, &v.ArchiveCount)
		v.CanManage = p.HasLibraryManage(v.ID)
		return
	})
}

// SetSharedCache configures optional DTO caching before serving requests.
func (s *Service) SetSharedCache(c *cache.RedisClient) { s.shared = c }

// No reader state, permission flags or storage paths may enter this DTO.
type publicMetadata struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Cover       *int       `json:"cover_page_no"`
	Count       int        `json:"page_count"`
	Labels      []LabelDTO `json:"labels"`
	SourceURL   *string    `json:"source_url"`
}

func (s *Service) GetArchive(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (d ArchiveDetail, err error) {
	if p == nil || p.UserID != userID {
		return d, pgx.ErrNoRows
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	err = pg.WithUserReadTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		var version int64
		err := tx.QueryRow(ctx, `SELECT d.metadata_version,to_jsonb(d) FROM (SELECT a.metadata_version,a.id,a.library_id,a.active_revision_id,r.format,a.created_at,a.updated_at,`+readmodel.IsNew+` AS is_new,`+readmodel.ReadStatus+` AS read_status,`+readmodel.IsFavorite+` AS is_favorite,p.current_page,p.furthest_page,coalesce(p.row_version,0) AS row_version,coalesce(p.page_offset,0) AS page_offset,
 (SELECT coalesce(jsonb_agg(to_jsonb(page) ORDER BY page.page_no),'[]') FROM (SELECT ap.page_no,ap.width,ap.height,ap.media_type FROM qi.archive_pages ap WHERE ap.archive_id=a.id AND ap.revision_id=r.id) page) AS pages
 FROM qi.archives a `+readmodel.RevisionJoin+readmodel.StateJoin+readmodel.ProgressJoin+` WHERE a.id=$1 AND `+f.SQL+`) d`, append([]any{id}, f.Args...)...).Scan(&version, &d)
		if err != nil {
			return err
		}
		key := s.shared.ArchiveMetaKey(id, version)
		var m publicMetadata
		if s.shared.GetJSON(ctx, key, &m) != nil {
			err = tx.QueryRow(ctx, `SELECT a.title,a.description,a.cover_page_no,r.page_count,a.source_url,(SELECT coalesce(jsonb_agg(to_jsonb(lb) ORDER BY lb.normalized_key),'[]') FROM (SELECT l.id,n.name AS namespace,l.name,l.normalized_key,l.is_system FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id JOIN qi.namespaces n ON n.id=l.namespace_id WHERE al.archive_id=a.id) lb) FROM qi.archives a `+readmodel.RevisionJoin+` WHERE a.id=$1 AND a.metadata_version=$2`, id, version).Scan(&m.Title, &m.Description, &m.Cover, &m.Count, &m.SourceURL, &m.Labels)
			if err != nil {
				return err
			}
			_ = s.shared.SetJSON(ctx, key, m, cache.ArchiveMetaTTL)
		}
		d.Title, d.Description, d.CoverPageNo, d.PageCount, d.SourceURL, d.Labels = m.Title, m.Description, m.Cover, m.Count, m.SourceURL, m.Labels
		return nil
	})
	if err == nil {
		d.CanManage = p.HasLibraryManage(d.LibraryID)
	}
	return
}
func (s *Service) ListVisibleLabels(ctx context.Context, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string) ([]LabelDTO, error) {
	return s.SuggestLabels(ctx, p, libraryID, prefix, 100)
}
func (s *Service) SuggestLabels(ctx context.Context, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string, limit int) ([]LabelDTO, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrInvalidInput
	}
	if p == nil {
		return nil, pgx.ErrNoRows
	}
	if !validText(prefix, 4096) {
		return nil, ErrInvalidInput
	}
	var libs []uuid.UUID
	if libraryID != nil {
		libs = []uuid.UUID{*libraryID}
	}
	f := authz.BuildArchiveSQL(*p, libs, false, 3)
	rows, err := s.pool.Query(ctx, `SELECT l.id,n.name,l.name,l.normalized_key,l.is_system,count(*) FROM qi.archives a JOIN qi.archive_labels al ON al.archive_id=a.id JOIN qi.labels l ON l.id=al.label_id JOIN qi.namespaces n ON n.id=l.namespace_id
 WHERE (starts_with(l.normalized_key,$1) OR starts_with(l.name_key,$1) OR (length($1)>=3 AND l.name_key OPERATOR(public.%) $1) OR EXISTS(SELECT FROM qi.label_aliases x WHERE x.label_id=l.id AND (starts_with(x.normalized_key,$1) OR (length($1)>=3 AND x.normalized_key OPERATOR(public.%) $1)))) AND `+f.SQL+`
 GROUP BY l.id,n.name ORDER BY (starts_with(l.name_key,$1) OR starts_with(l.normalized_key,$1)) DESC,l.normalized_key LIMIT $2`, append([]any{NormalizeKey(prefix), limit}, f.Args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (v LabelDTO, e error) {
		e = r.Scan(&v.ID, &v.Namespace, &v.Name, &v.NormalizedKey, &v.IsSystem, &v.ArchiveCount)
		return
	})
}

// ResolveArchiveSource returns a library-relative root (not an absolute path).
// uuid.Nil selects the active revision. Never substitute current bytes for an
// old revision whose location no longer exists.
func (s *Service) ResolveArchiveSource(ctx context.Context, p *authz.UserPolicy, id, revisionID uuid.UUID) (libraryRootPath, objectKey string, format media.Format, activeRevisionID uuid.UUID, err error) {
	if p == nil {
		err = pgx.ErrNoRows
		return
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	var rev *uuid.UUID
	if revisionID != uuid.Nil {
		rev = &revisionID
	}
	err = s.pool.QueryRow(ctx, `SELECT b.root_path,x.object_key,r.format::text,a.active_revision_id FROM qi.archives a JOIN qi.libraries b ON b.id=a.library_id JOIN qi.archive_revisions r ON r.archive_id=a.id AND r.id=coalesce($2::uuid,a.active_revision_id) AND r.status='ready'
 JOIN qi.archive_locations x ON x.archive_id=a.id AND x.revision_id=r.id AND x.storage_root=b.root_path AND x.available WHERE a.id=$1 AND `+f.SQL+` ORDER BY x.is_primary DESC,x.id LIMIT 1`, append([]any{id, rev}, f.Args...)...).Scan(&libraryRootPath, &objectKey, &format, &activeRevisionID)
	return
}

func validText(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsRune(s, '\x00')
}
func validatePatch(in UpdateArchiveInput, pageCount int) error {
	if in.Title != nil && (!validText(*in.Title, 8000) || NormalizeKey(*in.Title) == "" || utf8.RuneCountInString(*in.Title) > 2000 || utf8.RuneCountInString(NormalizeKey(*in.Title)) > 2000) {
		return fmt.Errorf("%w: title", ErrInvalidInput)
	}
	if in.Description != nil && !validText(*in.Description, 262144) {
		return fmt.Errorf("%w: description", ErrInvalidInput)
	}
	if in.SourceURL != nil && !validText(*in.SourceURL, 4096) {
		return fmt.Errorf("%w: source_url", ErrInvalidInput)
	}
	if in.CoverPageNo != nil && (*in.CoverPageNo < 1 || *in.CoverPageNo > pageCount) {
		return fmt.Errorf("%w: cover_page_no", ErrInvalidInput)
	}
	return nil
}

// UpdateArchive uses a fresh policy from the primary, never a cached grant.
// Fetch the detail separately after commit: changing labels can hide the archive
// even from the manager who made the change.
func (s *Service) UpdateArchive(ctx context.Context, actorID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, in UpdateArchiveInput) error {
	if policy == nil || policy.UserID != actorID {
		return pgx.ErrNoRows
	}
	p, err := s.loader.Load(ctx, actorID)
	if err != nil {
		return err
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	return pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := readmodel.LockVisible(ctx, tx, policy, id, true); err != nil {
			return err
		}
		var lib uuid.UUID
		var count int
		if err := tx.QueryRow(ctx, `SELECT a.library_id,r.page_count FROM qi.archives a `+readmodel.RevisionJoin+` WHERE a.id=$1 AND `+f.SQL, append([]any{id}, f.Args...)...).Scan(&lib, &count); err != nil {
			return err
		}
		if !p.HasLibraryManage(lib) || !policy.HasLibraryManage(lib) {
			return s.forbidden
		}
		if err := validatePatch(in, count); err != nil {
			return err
		}
		if in.Title != nil || in.Description != nil || in.SourceURL != nil || in.CoverPageNo != nil {
			var sort *string
			if in.Title != nil {
				v := NormalizeKey(*in.Title)
				sort = &v
			}
			_, err := tx.Exec(ctx, `UPDATE qi.archives SET title=coalesce($2,title),title_sort=coalesce($3,title_sort),description=coalesce($4,description),source_url=nullif(coalesce($5,source_url),''),cover_page_no=coalesce($6,cover_page_no),metadata_version=metadata_version+1,updated_at=now() WHERE id=$1`, id, in.Title, sort, in.Description, in.SourceURL, in.CoverPageNo)
			if err != nil {
				return err
			}
		}
		for _, add := range []bool{false, true} {
			labels := in.RemoveLabels
			if add {
				labels = in.AddLabels
			}
			for _, raw := range labels {
				if err := editLabel(ctx, tx, actorID, id, raw, add); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome) VALUES($1,$2,'archive.update','archive',$3,'allowed')`, actorID, lib, id.String())
		return err
	})
}
func editLabel(ctx context.Context, tx pgx.Tx, actor, archive uuid.UUID, raw string, add bool) error {
	ns, name, err := ParseLabel(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	key := ns + ":" + name
	if key == ":untag" {
		return ErrSystemLabelImmutable
	}
	var label int64
	var system bool
	// The registry itself is deliberately not granted to qi_app. Its triggers
	// guarantee at most one hit across these canonical and alias branches.
	err = tx.QueryRow(ctx, `SELECT id,is_system FROM qi.labels WHERE normalized_key=$1 UNION ALL SELECT l.id,l.is_system FROM qi.label_aliases x JOIN qi.labels l ON l.id=x.label_id WHERE x.normalized_key=$1`, key).Scan(&label, &system)
	if errors.Is(err, pgx.ErrNoRows) {
		if !add {
			return nil
		}
		displayNS, displayName, hasNS := strings.Cut(raw, ":")
		if !hasNS {
			displayNS, displayName = "", raw
		}
		displayNS = strings.TrimSpace(displayNS)
		displayName = strings.TrimSpace(displayName)
		if utf8.RuneCountInString(displayNS) > 128 || utf8.RuneCountInString(displayName) > 500 {
			return ErrInvalidInput
		}
		var nid int64
		err = tx.QueryRow(ctx, `INSERT INTO qi.namespaces(name,name_key) VALUES($1,$2) ON CONFLICT(name_key) DO UPDATE SET name_key=excluded.name_key RETURNING id`, displayNS, ns).Scan(&nid)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key) VALUES($1,$2,$3,$4) ON CONFLICT(namespace_id,name_key) DO UPDATE SET name_key=excluded.name_key RETURNING id,is_system`, nid, ns, displayName, name).Scan(&label, &system)
	}
	if err != nil {
		return err
	}
	if system {
		return ErrSystemLabelImmutable
	}
	if add {
		_, err = tx.Exec(ctx, `INSERT INTO qi.archive_labels(archive_id,label_id,added_by) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, archive, label, actor)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM qi.archive_labels WHERE archive_id=$1 AND label_id=$2`, archive, label)
	}
	return err
}
