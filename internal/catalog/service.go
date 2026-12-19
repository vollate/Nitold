package catalog

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/media"
	"nitold/internal/storage/pg"
)

type Service struct {
	pool        *pgxpool.Pool
	loader      *authz.Loader
	forbidden   error
	shared      *cache.RedisClient
	prober      media.DimensionProber
	libraryRoot string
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
	rows, err := s.pool.Query(ctx, `SELECT b.id,b.name,b.root_path,b.default_label_visible,b.auto_timestamp_new_archives,(SELECT count(*) FROM qi.archives a WHERE a.library_id=b.id AND `+f.SQL+`) FROM qi.libraries b WHERE $1 OR b.id=ANY($2::uuid[]) ORDER BY b.name,b.id`, append([]any{admin, ids}, f.Args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (v LibrarySummary, err error) {
		err = row.Scan(&v.ID, &v.Name, &v.RootPath, &v.DefaultLabelVisible, &v.AutoTimestampNewArchives, &v.ArchiveCount)
		v.CanManage = p.HasLibraryManage(v.ID)
		return
	})
}

// SetSharedCache configures optional DTO caching before serving requests.
func (s *Service) SetSharedCache(c *cache.RedisClient) { s.shared = c }

// SetLibraryRoot pins the configured source tree for restore checks and purges.
func (s *Service) SetLibraryRoot(root string) { s.libraryRoot = root }

// SetDimensionProber configures optional lazy metadata enrichment before serving.
func (s *Service) SetDimensionProber(prober media.DimensionProber, libraryRoot string) {
	s.prober = prober
	s.libraryRoot = libraryRoot
}

// No reader state, permission flags or storage paths may enter this DTO.
type publicMetadata struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Cover       *int       `json:"cover_page_no"`
	Count       int        `json:"page_count"`
	Labels      []LabelDTO `json:"labels"`
	IsUntagged  bool       `json:"is_untagged"`
	SourceURL   *string    `json:"source_url"`
}

func (s *Service) GetArchive(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (d ArchiveDetail, err error) {
	if p == nil || p.UserID != userID {
		return d, pgx.ErrNoRows
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	var version int64
	err = pg.WithUserReadTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT d.metadata_version,to_jsonb(d) FROM (
 SELECT a.metadata_version,`+readmodel.SummaryColumns+`,a.source_url,coalesce(p.row_version,0) AS row_version,coalesce(p.page_offset,0) AS page_offset,
 (SELECT coalesce(jsonb_agg(to_jsonb(page) ORDER BY page.page_no),'[]') FROM (SELECT ap.page_no,ap.width,ap.height,ap.media_type,coalesce(ap.source_bytes > $2,false) AS original_only FROM qi.archive_pages ap WHERE ap.archive_id=a.id AND ap.revision_id=r.id) page) AS pages
 FROM qi.archives a `+readmodel.RevisionJoin+readmodel.StateJoin+readmodel.ProgressJoin+` WHERE a.id=$1 AND `+f.SQL+`) d`, append([]any{id, media.MaxPageBytes}, f.Args...)...).Scan(&version, &d)
	})
	if err == nil {
		if s.shared != nil {
			m := publicMetadata{Title: d.Title, Description: d.Description, Cover: d.CoverPageNo, Count: d.PageCount, Labels: d.Labels, IsUntagged: d.IsUntagged, SourceURL: d.SourceURL}
			_ = s.shared.SetJSON(ctx, s.shared.ArchiveMetaKey(id, version), m, cache.ArchiveMetaTTL)
		}
		d.CanManage = p.HasLibraryManage(d.LibraryID)
		if s.prober != nil {
			for _, page := range d.Pages {
				if page.Width == 0 {
					s.probeArchive(ctx, p, &d)
					break
				}
			}
		}
	}
	return
}
func (s *Service) ListVisibleLabels(ctx context.Context, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string) ([]LabelDTO, error) {
	return s.SuggestLabels(ctx, p, libraryID, prefix, 100)
}

func labelSuggestionTerms(prefix string) (string, []string) {
	norm := NormalizeKey(prefix)
	tokens := strings.Fields(norm)
	return norm, tokens[:min(len(tokens), 8)]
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
	norm, tokens := labelSuggestionTerms(prefix)
	f := authz.BuildArchiveSQL(*p, libs, false, 4)
	rows, err := s.pool.Query(ctx, `SELECT l.id,n.name,l.name,l.normalized_key,l.is_system,count(*) FROM qi.archives a JOIN qi.archive_labels al ON al.archive_id=a.id JOIN qi.labels l ON l.id=al.label_id JOIN qi.namespaces n ON n.id=l.namespace_id
 WHERE NOT l.is_system AND (starts_with(l.normalized_key,$1) OR starts_with(l.name_key,$1)
   OR (length($1)>=3 AND l.name_key OPERATOR(public.%) $1)
   OR (cardinality($3::text[]) > 1 AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) tok WHERE strpos(l.normalized_key,tok) = 0))
   OR EXISTS (SELECT 1 FROM qi.label_aliases x WHERE x.label_id=l.id AND (
     starts_with(x.normalized_key,$1) OR (length($1)>=3 AND x.normalized_key OPERATOR(public.%) $1)
     OR (cardinality($3::text[]) > 1 AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) tok WHERE strpos(x.normalized_key,tok) = 0))
   ))) AND `+f.SQL+`
 GROUP BY l.id,n.name ORDER BY (starts_with(l.name_key,$1) OR starts_with(l.normalized_key,$1)) DESC,
   (cardinality($3::text[]) > 0 AND starts_with(l.normalized_key,($3::text[])[1])) DESC, l.normalized_key
 LIMIT $2`, append([]any{norm, limit, tokens}, f.Args...)...)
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
func ValidatePatch(in UpdateArchiveInput, pageCount int) error {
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
		if err := s.PatchArchive(ctx, tx, actorID, id, in, count, false, "manual"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome) VALUES($1,$2,'archive.update','archive',$3,'allowed')`, actorID, lib, id.String())
		return err
	})
}

// PatchArchive updates an already locked and authorized archive in the caller's transaction.
// This lets plugin apply commit its optimistic version checks, patch and audit atomically.
func (s *Service) PatchArchive(ctx context.Context, tx pgx.Tx, actorID, id uuid.UUID, in UpdateArchiveInput, count int, clearCover bool, source string) error {
	if err := ValidatePatch(in, count); err != nil {
		return err
	}
	if in.Title != nil || in.Description != nil || in.SourceURL != nil || in.CoverPageNo != nil || clearCover {
		var sort *string
		if in.Title != nil {
			v := NormalizeKey(*in.Title)
			sort = &v
		}
		_, err := tx.Exec(ctx, `UPDATE qi.archives SET title=coalesce($2,title),title_sort=coalesce($3,title_sort),description=coalesce($4,description),source_url=nullif(coalesce($5,source_url),''),cover_page_no=case when $7 then null else coalesce($6,cover_page_no) end,metadata_version=metadata_version+1,updated_at=now() WHERE id=$1`, id, in.Title, sort, in.Description, in.SourceURL, in.CoverPageNo, clearCover)
		if err != nil {
			return err
		}
	}
	return applyLabelChanges(ctx, tx, &actorID, []uuid.UUID{id}, in.AddLabels, in.RemoveLabels, source)
}

// BatchUpdateLabels authorizes the entire selection before changing any label:
// an edit may itself make an archive invisible to its manager.
func (s *Service) BatchUpdateLabels(ctx context.Context, actor uuid.UUID, ids []uuid.UUID, add, remove []string) (int, error) {
	if !readmodel.ValidBatchIDs(ids) || len(add)+len(remove) == 0 || len(add) > 50 || len(remove) > 50 {
		return 0, ErrInvalidInput
	}
	p, err := s.loader.Load(ctx, actor)
	if err != nil {
		return 0, err
	}
	err = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		libs, err := readmodel.LockBatch(ctx, tx, p, nil, ids, true)
		if err != nil {
			return err
		}
		for _, lib := range libs {
			if !p.HasLibraryManage(lib) {
				return s.forbidden
			}
		}
		if err := applyLabelChanges(ctx, tx, &actor, ids, add, remove, "manual"); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id,action,object_type,outcome,details) VALUES($1,'archive.batch_update','archive','allowed',jsonb_build_object('archive_ids',$2::uuid[], 'add_count',$3::int,'remove_count',$4::int))`, actor, ids, len(add), len(remove))
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}

func editLabel(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, archive uuid.UUID, raw string, add bool, source string) error {
	if add {
		return applyLabelChanges(ctx, tx, actor, []uuid.UUID{archive}, []string{raw}, nil, source)
	}
	return applyLabelChanges(ctx, tx, actor, []uuid.UUID{archive}, nil, []string{raw}, source)
}
