package catalog

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/media"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
)

// Enrichment is best effort. Never hold a database transaction during file I/O,
// and never write probe results into a different revision after a rescan.
func (s *Service) probeArchive(parent context.Context, policy *authz.UserPolicy, d *ArchiveDetail) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	path, key, format, active, err := s.ResolveArchiveSource(ctx, policy, d.ID, d.ActiveRevisionID)
	if err != nil || active != d.ActiveRevisionID {
		return
	}
	if format != media.FormatFolder && format != media.FormatZIP && format != media.FormatTAR {
		return
	}
	var manifest, sourceHash []byte
	var size, mtime *int64
	err = s.pool.QueryRow(ctx, `SELECT r.manifest_sha256,r.source_sha256,x.source_size,x.source_mtime_ns FROM qi.archive_locations x JOIN qi.archive_revisions r ON r.id=x.revision_id WHERE x.archive_id=$1 AND x.revision_id=$2 AND x.storage_root=$3 AND x.object_key=$4 AND x.available`, d.ID, d.ActiveRevisionID, path, key).Scan(&manifest, &sourceHash, &size, &mtime)
	if err != nil || len(manifest) != 32 {
		return
	}
	rows, err := s.pool.Query(ctx, `SELECT page_no,source_member_key,coalesce(source_member_index,0),coalesce(source_bytes,0),media_type FROM qi.archive_pages WHERE archive_id=$1 AND revision_id=$2 AND width=0 ORDER BY page_no`, d.ID, d.ActiveRevisionID)
	if err != nil {
		return
	}
	pages, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p media.PageInfo, err error) {
		err = r.Scan(&p.PageNo, &p.MemberKey, &p.MemberIndex, &p.SourceBytes, &p.MediaType)
		return
	})
	if err != nil {
		return
	}
	base, err := os.OpenRoot(s.libraryRoot)
	if err != nil {
		return
	}
	defer base.Close()
	root, err := source.OpenDirectory(base, filepath.Clean(path))
	if err != nil {
		return
	}
	defer root.Close()
	unchanged := func() bool {
		if format == media.FormatFolder {
			return true
		}
		st, err := root.Lstat(key)
		return err == nil && st.Mode().IsRegular() && size != nil && *size == st.Size() && mtime != nil && *mtime == st.ModTime().UnixNano()
	}
	if !unchanged() {
		return
	}
	dims, err := s.prober.ProbeDimensions(ctx, root, key, format, pages)
	if err != nil || !unchanged() {
		return
	}
	// A directory mtime alone cannot distinguish edits to a member. Check the
	// metadata fingerprint before writing immutable dimensions into a folder revision.
	if scanner, ok := s.prober.(media.FastScanner); ok && format == media.FormatFolder {
		current, err := scanner.FastScan(ctx, root, key, format)
		if err != nil || !bytes.Equal(sourceHash, current.SourceSHA256[:]) {
			return
		}
	}
	s.persistDimensions(ctx, d, dims, [32]byte(manifest))
}

func (s *Service) persistDimensions(ctx context.Context, d *ArchiveDetail, dims []media.PageDimension, manifest [32]byte) {
	var nums, ws, hs []int32
	var mimes []string
	for _, p := range dims {
		if p.PageNo < 1 || p.PageNo > len(d.Pages) || d.Pages[p.PageNo-1].PageNo != p.PageNo || p.Width <= 0 || p.Width > media.MaxImageWidth || p.Height <= 0 || p.Height > media.MaxImageHeight || int64(p.Width)*int64(p.Height) > media.MaxImagePixels {
			return
		}
		nums = append(nums, int32(p.PageNo))
		ws = append(ws, int32(p.Width))
		hs = append(hs, int32(p.Height))
		mimes = append(mimes, p.MediaType)
	}
	var known []media.PageDimension
	err := pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if len(nums) > 0 {
			_, err := tx.Exec(ctx, `UPDATE qi.archive_pages p SET width=v.w,height=v.h,media_type=v.mime FROM unnest($3::int[], $4::int[], $5::int[], $6::text[]) v(n,w,h,mime) WHERE p.archive_id=$1 AND p.revision_id=$2 AND p.page_no=v.n AND p.width=0 AND p.height=0`, d.ID, d.ActiveRevisionID, nums, ws, hs, mimes)
			if err != nil {
				return err
			}
		}
		// Another detail request may have won the one-time update.
		rows, err := tx.Query(ctx, `SELECT page_no,width,height,media_type FROM qi.archive_pages WHERE archive_id=$1 AND revision_id=$2 AND width>0 ORDER BY page_no`, d.ID, d.ActiveRevisionID)
		if err != nil {
			return err
		}
		known, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (p media.PageDimension, err error) {
			err = r.Scan(&p.PageNo, &p.Width, &p.Height, &p.MediaType)
			return
		})
		return err
	})
	if err != nil {
		return
	}
	// ArchiveMetaKey caches public metadata only. Media manifest chunks, however,
	// may already be warm (e.g. a cover requested before the first detail view).
	last := -1
	for _, p := range known {
		if p.PageNo < 1 || p.PageNo > len(d.Pages) {
			continue
		}
		page := &d.Pages[p.PageNo-1]
		if page.Width != 0 {
			continue
		}
		page.Width, page.Height, page.MediaType = p.Width, p.Height, p.MediaType
		chunk := (p.PageNo - 1) / cache.ManifestChunkPages
		if chunk != last && s.shared != nil {
			last = chunk
			_ = s.shared.Delete(ctx, s.shared.ManifestKey(d.ActiveRevisionID, manifest, chunk))
		}
	}
}
