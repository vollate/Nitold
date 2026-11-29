package catalog

import (
	"bytes"
	"context"
	"crypto/sha1" // LANraragi identity, not a security digest.
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/media"
	"quic-image/internal/media/source"
	"quic-image/internal/storage/pg"
)

type Scanner struct {
	AfterPublish func() // Optional post-commit invalidation hook, configured before use.
	pool         *pgxpool.Pool
	opener       media.SourceOpener
	libraryRoot  string
}

func NewScanner(pool *pgxpool.Pool, opener media.SourceOpener, libraryRoot string) *Scanner {
	return &Scanner{pool: pool, opener: opener, libraryRoot: libraryRoot}
}

// ScanLibrary commits each item separately. Discovery/DB setup/cancellation errors
// abort the scan; item errors are reported and do not disturb the last good revision.
func (s *Scanner) ScanLibrary(ctx context.Context, libraryID uuid.UUID) (ScanReport, error) {
	return s.ScanLibraryWithProgress(ctx, libraryID, nil)
}

// ScanLibraryWithProgress calls onProgress synchronously after each processed item.
func (s *Scanner) ScanLibraryWithProgress(ctx context.Context, libraryID uuid.UUID, onProgress func(done, total int, relPath string)) (ScanReport, error) {
	out := ScanReport{LibraryID: libraryID, Errors: []string{}}
	var path string
	if err := s.pool.QueryRow(ctx, `SELECT root_path FROM qi.libraries WHERE id=$1`, libraryID).Scan(&path); err != nil {
		return out, err
	}
	base, err := os.OpenRoot(s.libraryRoot)
	if err != nil {
		return out, err
	}
	defer base.Close()
	root, err := base.OpenRoot(filepath.Clean(path))
	if err != nil {
		return out, err
	}
	defer root.Close()
	items, err := s.opener.Discover(ctx, root)
	if err != nil {
		return out, err
	}
	out.Discovered = len(items)
	for n, item := range items {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		result, err := s.scanItem(ctx, root, path, libraryID, item)
		if err == nil && result != "unchanged" && s.AfterPublish != nil {
			s.AfterPublish()
		}
		if onProgress != nil {
			onProgress(n+1, len(items), item.RelPath)
		}
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Failed++
			if len(out.Errors) < 100 {
				out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", item.RelPath, err))
			}
			continue
		}
		switch result {
		case "created":
			out.Created++
		case "updated":
			out.Updated++
		case "unchanged":
			out.Skipped++
		}
	}
	return out, nil
}

type location struct {
	archive    uuid.UUID
	revision   uuid.NullUUID
	activeHash []byte
}

func lookup(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, lib uuid.UUID, path, key string) (v location, err error) {
	err = q.QueryRow(ctx, `SELECT a.id,x.revision_id,CASE WHEN r.status='ready' AND a.status='ready' AND a.active_revision_id=r.id AND x.available THEN r.source_sha256 END
 FROM qi.archive_locations x JOIN qi.archives a ON a.id=x.archive_id LEFT JOIN qi.archive_revisions r ON r.id=x.revision_id
 WHERE x.library_id=$1 AND x.storage_root=$2 AND x.object_key=$3`, lib, path, key).Scan(&v.archive, &v.revision, &v.activeHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return location{}, nil
	}
	return v, err
}
func (s *Scanner) scanItem(ctx context.Context, root *os.Root, path string, lib uuid.UUID, i media.DiscoveredItem) (string, error) {
	if !filepath.IsLocal(i.RelPath) || filepath.Clean(i.RelPath) != i.RelPath {
		return "", errors.New("invalid object key")
	}
	// Capture the location before inspecting the source. A competing publication
	// during I/O must not allow a stale manifest to overwrite a newer revision.
	before, err := lookup(ctx, s.pool, lib, path, i.RelPath)
	if err != nil {
		return "", err
	}
	src, err := s.opener.Open(root, i.RelPath, i.Format)
	if err != nil {
		return "", err
	}
	defer src.Close()
	hash, err := src.SourceSHA256(ctx)
	if err != nil {
		return "", err
	}
	if bytes.Equal(before.activeHash, hash[:]) {
		return "unchanged", nil
	}
	pages, err := src.ListPages(ctx)
	if err != nil {
		return "", err
	}
	manifest, err := manifestHash(pages)
	if err != nil {
		return "", err
	}
	fingerprint := map[string]string{}
	if i.Format != media.FormatFolder {
		prefix, err := prefixSHA1(ctx, src, root, i.RelPath)
		if err != nil {
			return "", err
		}
		fingerprint["prefix_sha1"] = prefix
	}
	hashAfter, err := src.SourceSHA256(ctx)
	if err != nil {
		return "", err
	}
	if hashAfter != hash {
		return "", errors.New("source changed during scan")
	}
	result := "updated"
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize brief DB publications for a library, not discovery or source I/O.
		var actual string
		if err := tx.QueryRow(ctx, `SELECT root_path FROM qi.libraries WHERE id=$1 FOR NO KEY UPDATE`, lib).Scan(&actual); err != nil {
			return err
		}
		if actual != path {
			return errors.New("library root changed during scan")
		}
		loc, err := lookup(ctx, tx, lib, path, i.RelPath)
		if err != nil {
			return err
		}
		if bytes.Equal(loc.activeHash, hash[:]) {
			result = "unchanged"
			return nil
		}
		if loc.archive != before.archive || loc.revision != before.revision {
			return errors.New("concurrent publication; rescan required")
		}
		a := loc.archive
		if a == uuid.Nil {
			result = "created"
			if err := tx.QueryRow(ctx, `INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,$2,$3) RETURNING id`, lib, i.Title, NormalizeKey(i.Title)).Scan(&a); err != nil {
				return err
			}
		}
		var rev uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_sha256,manifest_sha256,source_bytes,page_count,budget_checked,source_fingerprint)
 SELECT $1,coalesce(max(revision_no),0)+1,$2,$3,$4,$5,$6,true,$7 FROM qi.archive_revisions WHERE archive_id=$1 RETURNING id`, a, i.Format, hash[:], manifest, i.SizeBytes, len(pages), fingerprint).Scan(&rev); err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"qi", "archive_pages"}, []string{"archive_id", "revision_id", "page_no", "source_member_key", "source_member_index", "media_type", "width", "height", "source_bytes", "content_sha256"}, pgx.CopyFromSlice(len(pages), func(n int) ([]any, error) {
			p := pages[n]
			return []any{a, rev, p.PageNo, p.MemberKey, p.MemberIndex, p.MediaType, p.Width, p.Height, p.SourceBytes, p.ContentSHA256[:]}, nil
		}))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO qi.archive_locations(archive_id,library_id,revision_id,storage_root,object_key,is_primary,source_size,source_mtime_ns,last_verified_at)
 VALUES($1,$2,$3,$4,$5,true,$6,$7,now()) ON CONFLICT(library_id,storage_backend,storage_root,object_key) DO UPDATE SET revision_id=excluded.revision_id,source_size=excluded.source_size,source_mtime_ns=excluded.source_mtime_ns,available=true,last_verified_at=now()`, a, lib, rev, path, i.RelPath, i.SizeBytes, i.ModTimeUnixNS)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT qi.publish_revision($1,$2)`, a, rev)
		return err
	})
	return result, err
}
func manifestHash(pages []media.PageInfo) ([]byte, error) {
	if len(pages) < 1 || len(pages) > media.MaxArchivePages {
		return nil, errors.New("invalid manifest length")
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	for n, p := range pages {
		if p.PageNo != n+1 || p.Width < 1 || p.Width > media.MaxImageWidth || p.Height < 1 || p.Height > media.MaxImageHeight || int64(p.Width)*int64(p.Height) > media.MaxImagePixels || p.SourceBytes < 0 || p.SourceBytes > media.MaxPageBytes {
			return nil, fmt.Errorf("invalid manifest page %d", n+1)
		}
		if err := enc.Encode(p); err != nil {
			return nil, err
		}
	}
	return h.Sum(nil), nil
}

// Prefer the descriptor already pinned by the adapter, not a second path lookup.
func prefixSHA1(ctx context.Context, src media.MediaSource, root *os.Root, key string) (string, error) {
	if raw, ok := src.(media.RawFileSource); ok {
		r, n, _, err := raw.OpenRaw(ctx)
		if err != nil {
			return "", err
		}
		defer r.Close()
		h := sha1.New()
		if _, err = io.CopyN(h, r, min(n, 512000)); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	h, err := source.PrefixSHA1(ctx, root, key)
	return hex.EncodeToString(h[:]), err
}
