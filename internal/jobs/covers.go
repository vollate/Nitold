package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/media"
	mc "nitold/internal/media/cache"
	"nitold/internal/media/source"
)

type CoversGenerateInput struct {
	LibraryID *uuid.UUID `json:"library_id,omitempty"`
	Force     bool       `json:"force"`
}

type coverPage struct {
	ID, Revision             uuid.UUID
	Title, Root              string
	Key                      *string
	Format                   media.Format
	Page                     int
	Member, MIME             string
	Size                     int64
	PageDigest, SourceDigest []byte
	Mtime                    *int64
	Fast                     bool
}

// Select exactly one current location, using the same root constraint and
// preference as ResolveArchiveSource. Count missing locations as failures.
const coversSQL = `SELECT a.id,r.id,a.title,b.root_path,x.object_key,r.format,p.page_no,p.source_member_key,p.media_type,
 coalesce(p.source_bytes,-1),p.content_sha256,r.source_sha256,x.source_mtime_ns,
 coalesce(r.source_fingerprint->>'hash_mode'='prefix512k',false) OR (r.format='folder' AND p.content_sha256 IS NULL)
 FROM qi.archives a JOIN qi.libraries b ON b.id=a.library_id
 JOIN qi.archive_revisions r ON r.archive_id=a.id AND r.id=a.active_revision_id AND r.status='ready'
 JOIN qi.archive_pages p ON p.archive_id=a.id AND p.revision_id=r.id AND p.page_no=coalesce(a.cover_page_no,1)
 LEFT JOIN LATERAL (SELECT x.object_key,x.source_mtime_ns FROM qi.archive_locations x
 WHERE x.archive_id=a.id AND x.revision_id=r.id AND x.available AND x.storage_root=b.root_path
 ORDER BY x.is_primary DESC,x.id LIMIT 1) x ON true
 WHERE a.status='ready' AND ($1::uuid IS NULL OR a.library_id=$1) ORDER BY a.id`

func (p coverPage) load(ctx context.Context, libraryRoot string, sources media.SourceOpener) ([]byte, string, error) {
	if p.Key == nil {
		return nil, "", os.ErrNotExist
	}
	if p.Size > media.MaxPageBytes {
		return nil, "", media.ErrRenderPageTooLarge
	}
	base, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, "", err
	}
	defer base.Close()
	root, err := source.OpenDirectory(base, filepath.Clean(p.Root))
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	s, err := source.OpenPublished(ctx, sources, root, *p.Key, p.Format)
	if err != nil {
		return nil, "", err
	}
	defer s.Close()
	if p.Fast {
		if err := source.VerifyRevision(ctx, s, p.SourceDigest, true, p.Mtime); err != nil {
			return nil, "", err
		}
	}
	member := source.Member{Key: p.Member, MIME: p.MIME, Size: p.Size, Digest: p.PageDigest}
	return member.Read(ctx, s, p.Fast)
}

type coverArtifacts interface {
	Has(media.RenderSpec) bool
	DeleteSpecs(context.Context, []media.RenderSpec) (mc.ClearStats, error)
	GetOrRender(context.Context, media.RenderSpec, mc.LoadSourceFunc, media.Renderer) (media.RenderedArtifact, error)
}
type coverReport struct {
	Total     int      `json:"total"`
	Generated int      `json:"generated"`
	Skipped   int      `json:"skipped"`
	Failed    int      `json:"failed"`
	Errors    []string `json:"errors,omitempty"`
}

// Keep paths and untrusted decoder output out of durable job metadata.
func coverFailure(err error) string {
	switch {
	case errors.Is(err, media.ErrToolUnavailable):
		return "media_tool_unavailable"
	case errors.Is(err, os.ErrNotExist):
		return "source_missing"
	case errors.Is(err, media.ErrRenderPageTooLarge):
		return "page_exceeds_render_limit"
	case errors.Is(err, source.ErrSourceChanged):
		return "source_changed"
	default:
		return "cover_failed"
	}
}

func (r *Runner) RegisterCoversGenerate(root string, sources media.SourceOpener, artifacts coverArtifacts, renderer media.Renderer) {
	r.Register(KindCoversGenerate, func(ctx context.Context, j Job, progress func(float64)) (any, error) {
		var in CoversGenerateInput
		if err := json.Unmarshal(j.Payload, &in); err != nil {
			return nil, err
		}
		// The queue column is the authoritative ACL and deduplication scope.
		if in.LibraryID != nil && (j.LibraryID == nil || *in.LibraryID != *j.LibraryID) {
			return nil, errors.New("cover job library mismatch")
		}
		rows, err := r.store.pool.Query(ctx, coversSQL, j.LibraryID)
		if err != nil {
			return nil, err
		}
		pages, err := pgx.CollectRows(rows, pgx.RowToStructByPos[coverPage])
		if err != nil {
			return nil, err
		}
		report := coverReport{Total: len(pages)}
		var last time.Time
		for i, p := range pages {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			specs := media.CoverSpecs(p.Revision, p.Page)
			if !in.Force && artifacts.Has(specs[0]) {
				report.Skipped++
			} else {
				var renderErr error
				if in.Force {
					_, renderErr = artifacts.DeleteSpecs(ctx, specs)
				}
				if renderErr == nil {
					_, renderErr = artifacts.GetOrRender(ctx, specs[0], func(ctx context.Context) ([]byte, string, error) { return p.load(ctx, root, sources) }, renderer)
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if renderErr == nil {
					report.Generated++
				} else {
					report.Failed++
					if len(report.Errors) < 20 {
						report.Errors = append(report.Errors, p.ID.String()+": "+coverFailure(renderErr))
					}
				}
			}
			done := i + 1
			progress(float64(done) / float64(report.Total))
			if done == report.Total || time.Since(last) >= time.Second {
				last = time.Now()
				err := r.store.AppendOwnedEvent(ctx, j, "covers.progress", map[string]any{"done": done, "total": report.Total, "generated": report.Generated, "skipped": report.Skipped, "failed": report.Failed, "current": p.Title})
				if err != nil {
					return nil, err
				}
			}
		}
		return report, r.store.AppendOwnedEvent(ctx, j, "covers.completed", map[string]any{"report": report})
	})
}
