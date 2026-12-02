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
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/media"
	"quic-image/internal/media/source"
	"quic-image/internal/storage/pg"
)

type Scanner struct {
	Concurrency  int    // Workers per scan; defaults to 2, capped at 8.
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
	return s.ScanLibraryProgress(ctx, libraryID, nil)
}

// ScanLibraryWithProgress calls onProgress synchronously after each processed item.
func (s *Scanner) ScanLibraryWithProgress(ctx context.Context, libraryID uuid.UUID, onProgress func(done, total int, relPath string)) (ScanReport, error) {
	if onProgress == nil {
		return s.ScanLibraryProgress(ctx, libraryID, nil)
	}
	// Preserve discovery order and completion-only notifications for legacy callers.
	serial := *s
	serial.Concurrency = 1
	last := 0
	return serial.ScanLibraryProgress(ctx, libraryID, func(p ScanProgress) {
		if p.Done > last {
			last = p.Done
			onProgress(p.Done, p.Total, p.RelPath)
		}
	})
}

// ScanLibraryProgress reports discovery, the first/large item starts, and every
// completion. Callbacks are serialized even when decoding concurrently.
func (s *Scanner) ScanLibraryProgress(ctx context.Context, libraryID uuid.UUID, onProgress func(ScanProgress)) (ScanReport, error) {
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
	discoveredAt := time.Now().Unix()
	out.Discovered = len(items)
	var mu sync.Mutex
	notify := func(path string) {
		if onProgress != nil {
			onProgress(ScanProgress{
				Done:  out.Created + out.Updated + out.Skipped + out.Failed,
				Total: len(items), Discovered: out.Discovered,
				Created: out.Created, Updated: out.Updated, Skipped: out.Skipped, Failed: out.Failed,
				RelPath: path,
			})
		}
	}
	notify("")
	if len(items) == 0 || ctx.Err() != nil {
		return out, ctx.Err()
	}
	workers := s.Concurrency
	if workers <= 0 {
		workers = 2
	}
	// No other worker can finish before the first item's start is announced.
	notify(items[0].RelPath)
	notifyStart := func(path string) {
		mu.Lock()
		defer mu.Unlock()
		notify(path)
	}
	run := func(ctx context.Context, n int) {
		item := items[n]
		if n != 0 && item.SizeBytes >= 32<<20 {
			notifyStart(item.RelPath)
		}
		result, err := s.scanItem(ctx, root, path, libraryID, item, discoveredAt)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			out.Failed++
			if len(out.Errors) < 100 {
				out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", item.RelPath, err))
			}
		} else {
			switch result {
			case "created":
				out.Created++
			case "updated":
				out.Updated++
			case "unchanged":
				out.Skipped++
			}
			if result != "unchanged" && s.AfterPublish != nil {
				s.AfterPublish()
			}
		}
		notify(item.RelPath)
	}
	// A single worker (including the legacy callback) can run inline.
	if workers == 1 || len(items) == 1 {
		for n := range items {
			if ctx.Err() != nil {
				break
			}
			run(ctx, n)
		}
		return out, ctx.Err()
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(workers, 8, len(items)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A panicking decoder must fail the job, not crash the server.
			defer func() {
				if v := recover(); v != nil {
					stop(fmt.Errorf("scan worker panicked: %v", v))
				}
			}()
			for n := range work {
				if ctx.Err() != nil {
					return
				}
				run(ctx, n)
			}
		}()
	}
dispatch:
	for n := range items {
		select {
		case <-ctx.Done():
			break dispatch
		case work <- n:
		}
	}
	close(work)
	wg.Wait()
	return out, context.Cause(ctx)
}

type location struct {
	archive                   uuid.UUID
	revision                  uuid.NullUUID
	activeHash                []byte
	sourceSize, sourceMtimeNS *int64
}

func lookup(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, lib uuid.UUID, path, key string) (v location, err error) {
	err = q.QueryRow(ctx, `SELECT a.id,x.revision_id,CASE WHEN r.status='ready' AND a.status='ready' AND a.active_revision_id=r.id AND x.available THEN r.source_sha256 END,x.source_size,x.source_mtime_ns
 FROM qi.archive_locations x JOIN qi.archives a ON a.id=x.archive_id LEFT JOIN qi.archive_revisions r ON r.id=x.revision_id
 WHERE x.library_id=$1 AND x.storage_root=$2 AND x.object_key=$3`, lib, path, key).Scan(&v.archive, &v.revision, &v.activeHash, &v.sourceSize, &v.sourceMtimeNS)
	if errors.Is(err, pgx.ErrNoRows) {
		return location{}, nil
	}
	return v, err
}
func (s *Scanner) scanItem(ctx context.Context, root *os.Root, path string, lib uuid.UUID, i media.DiscoveredItem, discoveredAt int64) (string, error) {
	if !filepath.IsLocal(i.RelPath) || filepath.Clean(i.RelPath) != i.RelPath {
		return "", errors.New("invalid object key")
	}
	// Capture the location before inspecting the source. A competing publication
	// during I/O must not allow a stale manifest to overwrite a newer revision.
	before, err := lookup(ctx, s.pool, lib, path, i.RelPath)
	if err != nil {
		return "", err
	}
	if i.Format != media.FormatFolder && len(before.activeHash) > 0 &&
		before.sourceSize != nil && *before.sourceSize == i.SizeBytes &&
		before.sourceMtimeNS != nil && *before.sourceMtimeNS == i.ModTimeUnixNS {
		return "unchanged", nil
	}
	fs, fast := s.opener.(media.FastScanner)
	var res media.FastScanResult
	if fast {
		res, err = fs.FastScan(ctx, root, i.RelPath, i.Format)
	} else {
		res, err = s.legacyScan(ctx, root, i, before.activeHash)
	}
	if err != nil {
		return "", err
	}
	hash, pages := res.SourceSHA256, res.Pages
	if bytes.Equal(before.activeHash, hash[:]) {
		if i.Format != media.FormatFolder {
			if err := verifyFile(root, i); err != nil {
				return "", err
			}
		}
		// Folder discovery also carries an mtime (latest image). Refresh it even
		// when the content hash and thus the published revision haven't changed.
		if before.sourceMtimeNS == nil || *before.sourceMtimeNS != i.ModTimeUnixNS || before.sourceSize == nil || *before.sourceSize != i.SizeBytes {
			_, err := s.pool.Exec(ctx, `UPDATE qi.archive_locations SET source_size=$1,source_mtime_ns=$2,last_verified_at=now() WHERE library_id=$3 AND storage_root=$4 AND object_key=$5 AND revision_id=$6`, i.SizeBytes, i.ModTimeUnixNS, lib, path, i.RelPath, before.revision)
			return "unchanged", err
		}
		return "unchanged", nil
	}
	manifest, err := manifestHash(pages)
	if err != nil {
		return "", err
	}
	fingerprint := map[string]string{}
	if i.Format != media.FormatFolder {
		fingerprint["prefix_sha1"] = res.PrefixSHA1
		if fast {
			fingerprint["hash_mode"] = "prefix512k"
		}
		if err := verifyFile(root, i); err != nil {
			return "", err
		}
	}
	result := "updated"
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize brief DB publications for a library, not discovery or source I/O.
		var actual string
		var autoTimestamp bool
		if err := tx.QueryRow(ctx, `SELECT root_path,auto_timestamp_new_archives FROM qi.libraries WHERE id=$1 FOR NO KEY UPDATE`, lib).Scan(&actual, &autoTimestamp); err != nil {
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
			if autoTimestamp {
				if err := editLabel(ctx, tx, nil, a, fmt.Sprintf("date_added:%d", discoveredAt), true, "scan"); err != nil {
					return err
				}
			}
		}
		var rev uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_sha256,manifest_sha256,source_bytes,page_count,budget_checked,source_fingerprint)
 SELECT $1,coalesce(max(revision_no),0)+1,$2,$3,$4,$5,$6,true,$7 FROM qi.archive_revisions WHERE archive_id=$1 RETURNING id`, a, i.Format, hash[:], manifest, i.SizeBytes, len(pages), fingerprint).Scan(&rev); err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"qi", "archive_pages"}, []string{"archive_id", "revision_id", "page_no", "source_member_key", "source_member_index", "media_type", "width", "height", "source_bytes", "content_sha256"}, pgx.CopyFromSlice(len(pages), func(n int) ([]any, error) {
			p := pages[n]
			var digest []byte
			if p.ContentSHA256 != ([32]byte{}) {
				digest = p.ContentSHA256[:]
			}
			return []any{a, rev, p.PageNo, p.MemberKey, p.MemberIndex, p.MediaType, p.Width, p.Height, p.SourceBytes, digest}, nil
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

// Compatibility path for adapters without metadata-only indexing.
func (s *Scanner) legacyScan(ctx context.Context, root *os.Root, i media.DiscoveredItem, active []byte) (res media.FastScanResult, err error) {
	var src media.MediaSource
	if opener, ok := s.opener.(interface {
		OpenContext(context.Context, *os.Root, string, media.Format) (media.MediaSource, error)
	}); ok {
		src, err = opener.OpenContext(ctx, root, i.RelPath, i.Format)
	} else {
		src, err = s.opener.Open(root, i.RelPath, i.Format)
	}
	if err != nil {
		return res, err
	}
	defer src.Close()
	hash, err := src.SourceSHA256(ctx)
	if err != nil {
		return res, err
	}
	res.SourceSHA256 = hash
	if bytes.Equal(active, hash[:]) {
		return res, nil
	}
	res.Pages, err = src.ListPages(ctx)
	if err != nil {
		return res, err
	}
	if i.Format != media.FormatFolder {
		res.PrefixSHA1, err = prefixSHA1(ctx, src, root, i.RelPath)
	} else {
		var again [32]byte
		again, err = src.SourceSHA256(ctx)
		if err == nil && again != hash {
			err = source.ErrSourceChanged
		}
	}
	return res, err
}

// Compare the current directory entry to discovery after reading the pinned file.
func verifyFile(root *os.Root, item media.DiscoveredItem) error {
	st, err := root.Lstat(item.RelPath)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != item.SizeBytes || st.ModTime().UnixNano() != item.ModTimeUnixNS {
		return source.ErrSourceChanged
	}
	return nil
}
func manifestHash(pages []media.PageInfo) ([]byte, error) {
	if len(pages) < 1 || len(pages) > media.MaxArchivePages {
		return nil, errors.New("invalid manifest length")
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	for n, p := range pages {
		if p.PageNo != n+1 || (p.Width == 0) != (p.Height == 0) || p.Width < 0 || p.Width > media.MaxImageWidth || p.Height < 0 || p.Height > media.MaxImageHeight || int64(p.Width)*int64(p.Height) > media.MaxImagePixels || p.SourceBytes < 0 || p.SourceBytes > media.MaxPageBytes {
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
