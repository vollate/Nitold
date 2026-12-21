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
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/media"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
)

type Scanner struct {
	Concurrency       int // Workers per scan; defaults to 2, capped at 8.
	OnArchivesCreated func(context.Context, uuid.UUID, []uuid.UUID)
	AfterPublish      func() // Optional post-commit invalidation hook, configured before use.
	pool              *pgxpool.Pool
	opener            media.SourceOpener
	libraryRoot       string
}

func NewScanner(pool *pgxpool.Pool, opener media.SourceOpener, libraryRoot string) *Scanner {
	return &Scanner{pool: pool, opener: opener, libraryRoot: libraryRoot}
}

// Publication has already committed. A disconnected client or cancelled scan
// must not cancel delivery, but a blocked hook must not hold up shutdown forever.
func (s *Scanner) notifyCreated(ctx context.Context, lib uuid.UUID, ids []uuid.UUID) {
	if len(ids) == 0 || s.OnArchivesCreated == nil {
		return
	}
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	s.OnArchivesCreated(op, lib, ids)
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
	var started time.Time
	if err := s.pool.QueryRow(ctx, `SELECT root_path,clock_timestamp() FROM qi.libraries WHERE id=$1`, libraryID).Scan(&path, &started); err != nil {
		return out, err
	}
	root, err := s.openLibrary(path)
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
	var created []uuid.UUID
	flush := func() {
		ids := created
		created = nil
		s.notifyCreated(ctx, libraryID, ids)
	}
	defer flush() // also drain committed items if a serial decoder panics
	present := make([]string, len(items))
	for n, item := range items {
		present[n] = item.RelPath
	}
	finish := func(ctx context.Context) (ScanReport, error) {
		flush()
		if err := context.Cause(ctx); err != nil {
			return out, err
		}
		return out, s.reconcileMissing(ctx, libraryID, path, root, missingSelection{present: present, started: &started})
	}
	var mu sync.Mutex
	budget := scanErrorBudget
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
		return finish(ctx)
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
		result, id, err := s.scanItem(ctx, root, path, libraryID, item, discoveredAt)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			out.addFailure(item.RelPath, err, &budget)
		} else {
			switch result {
			case "created":
				out.Created++
				created = append(created, id)
				if len(created) == 200 {
					flush()
				}
			case "updated", "restored":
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
		return finish(ctx)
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
	return finish(ctx)
}

type location struct {
	archive                    uuid.UUID
	revision                   uuid.NullUUID
	activeHash, activeManifest []byte
	format                     media.Format
	status                     string
	available, current, probed bool
	sourceSize, sourceMtimeNS  *int64
}

func lookup(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, lib uuid.UUID, path, key string) (v location, err error) {
	err = q.QueryRow(ctx, `SELECT a.id,x.revision_id,CASE WHEN r.status='ready' AND a.status IN ('ready','missing') THEN r.source_sha256 END,r.manifest_sha256,coalesce(r.format::text,''),x.source_size,x.source_mtime_ns,a.status,x.available,x.container_probed,x.revision_id IS NOT DISTINCT FROM a.active_revision_id
 FROM qi.archive_locations x JOIN qi.archives a ON a.id=x.archive_id LEFT JOIN qi.archive_revisions r ON r.id=a.active_revision_id
 WHERE x.library_id=$1 AND x.storage_root=$2 AND x.object_key=$3`, lib, path, key).Scan(&v.archive, &v.revision, &v.activeHash, &v.activeManifest, &v.format, &v.sourceSize, &v.sourceMtimeNS, &v.status, &v.available, &v.probed, &v.current)
	if errors.Is(err, pgx.ErrNoRows) {
		return location{}, nil
	}
	return v, err
}
func (s *Scanner) scanItem(ctx context.Context, root *os.Root, path string, lib uuid.UUID, i media.DiscoveredItem, discoveredAt int64) (string, uuid.UUID, error) {
	if !validKey(i.RelPath) {
		return "", uuid.Nil, errors.New("invalid object key")
	}
	// Capture the location before inspecting the source. A competing publication
	// during I/O must not allow a stale manifest to overwrite a newer revision.
	before, err := lookup(ctx, s.pool, lib, path, i.RelPath)
	if err != nil {
		return "", uuid.Nil, err
	}
	if before.status == "trashed" {
		return "unchanged", uuid.Nil, nil
	}
	if before.probed && before.available && before.current && before.status == "ready" && i.Format != media.FormatFolder && len(before.activeHash) > 0 &&
		before.sourceSize != nil && *before.sourceSize == i.SizeBytes &&
		before.sourceMtimeNS != nil && *before.sourceMtimeNS == i.ModTimeUnixNS {
		return "unchanged", uuid.Nil, nil
	}
	fs, fast := s.opener.(media.FastScanner)
	var res media.FastScanResult
	if fast {
		res, err = fs.FastScan(ctx, root, i.RelPath, i.Format)
	} else {
		res, err = s.legacyScan(ctx, root, i, before)
	}
	if err != nil {
		return "", uuid.Nil, err
	}
	hash, pages := res.SourceSHA256, res.Pages
	sameSource := func(l location) bool { return bytes.Equal(l.activeHash, hash[:]) && l.format == res.Format }
	manifest := before.activeManifest
	if fast || !before.probed || !sameSource(before) {
		manifest, err = manifestHash(pages)
		if err != nil {
			return "", uuid.Nil, err
		}
	}
	// A prefix fingerprint doesn't cover the end of the archive. Never
	// bless a new mtime under the old revision, or discard a corrected index.
	var stamp *int64
	if fast && res.Format != media.FormatFolder {
		stamp = &i.ModTimeUnixNS
	}
	sameRevision := func(l location) bool {
		return sameSource(l) && bytes.Equal(l.activeManifest, manifest) &&
			(stamp == nil || l.current && l.sourceMtimeNS != nil && *l.sourceMtimeNS == *stamp)
	}
	if before.available && before.current && before.status == "ready" && sameRevision(before) {
		if i.Format != media.FormatFolder {
			if err := verifyFile(root, i); err != nil {
				return "", uuid.Nil, err
			}
		}
		// Folder discovery also carries an mtime (latest image). Refresh it even
		// when the content hash and thus the published revision haven't changed.
		if !before.probed || before.sourceMtimeNS == nil || *before.sourceMtimeNS != i.ModTimeUnixNS || before.sourceSize == nil || *before.sourceSize != i.SizeBytes {
			// Lock the archive before its location, as purge does. The location
			// date trigger also takes an archive lock.
			_, err := s.pool.Exec(ctx, `UPDATE qi.archive_locations SET source_size=$1,source_mtime_ns=$2,container_probed=true,last_verified_at=now()
 WHERE library_id=$3 AND storage_root=$4 AND object_key=$5 AND revision_id=$6
 AND archive_id=(SELECT id FROM qi.archives WHERE id=$7 AND status='ready' FOR NO KEY UPDATE)`, i.SizeBytes, i.ModTimeUnixNS, lib, path, i.RelPath, before.revision, before.archive)
			return "unchanged", uuid.Nil, err
		}
		return "unchanged", uuid.Nil, nil
	}
	fingerprint := map[string]string{}
	if i.Format != media.FormatFolder {
		fingerprint["prefix_sha1"] = res.PrefixSHA1
		if fast {
			fingerprint["hash_mode"] = "prefix512k"
		}
		if err := verifyFile(root, i); err != nil {
			return "", uuid.Nil, err
		}
	}
	var archiveID uuid.UUID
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
		// The archive may have entered the bin during source I/O.
		if loc.status == "trashed" {
			result = "unchanged"
			return nil
		}
		if sameRevision(loc) {
			result = "unchanged"
			if loc.status == "missing" || !loc.available || !loc.current {
				result = "restored"
				if _, err := tx.Exec(ctx, `UPDATE qi.archive_locations x SET revision_id=a.active_revision_id,available=true,container_probed=true,source_size=$2,source_mtime_ns=$3,last_verified_at=now() FROM qi.archives a WHERE a.id=$1 AND x.archive_id=a.id AND x.storage_root=$4 AND x.object_key=$5`, loc.archive, i.SizeBytes, i.ModTimeUnixNS, path, i.RelPath); err != nil {
					return err
				}
				return restoreArchive(ctx, tx, loc.archive)
			}
			return nil
		}
		if loc.archive != before.archive || loc.revision != before.revision || loc.format != before.format || !bytes.Equal(loc.activeHash, before.activeHash) {
			return errors.New("concurrent publication; rescan required")
		}
		a := loc.archive
		if a == uuid.Nil {
			var rev uuid.UUID
			err := tx.QueryRow(ctx, `SELECT a.id,r.id FROM qi.archives a JOIN qi.archive_revisions r ON r.id=a.active_revision_id WHERE a.library_id=$1 AND a.status='missing' AND r.source_sha256=$2 AND r.format=$3 AND r.manifest_sha256=$4 AND ($5::bigint IS NULL OR EXISTS(SELECT FROM qi.archive_locations x WHERE x.revision_id=r.id AND x.source_mtime_ns=$5)) ORDER BY a.updated_at DESC,a.id LIMIT 1 FOR UPDATE OF a SKIP LOCKED`, lib, hash[:], res.Format, manifest, stamp).Scan(&a, &rev)
			if errors.Is(err, pgx.ErrNoRows) {
				// A rename can arrive before the old path's remove event (or both
				// sides can be first discovered in a single offline/full scan).
				a, rev, err = s.findMovedArchive(ctx, tx, root, path, lib, hash[:], res.Format, manifest, stamp)
			}
			if err == nil {
				// Retain the old location as history but make the recovered path primary.
				if _, err = tx.Exec(ctx, `UPDATE qi.archive_locations SET is_primary=false WHERE archive_id=$1 AND is_primary`, a); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, `INSERT INTO qi.archive_locations(archive_id,library_id,revision_id,storage_root,object_key,is_primary,source_size,source_mtime_ns,container_probed,last_verified_at) VALUES($1,$2,$3,$4,$5,true,$6,$7,true,now())`, a, lib, rev, path, i.RelPath, i.SizeBytes, i.ModTimeUnixNS); err != nil {
					return err
				}
				result = "restored"
				return restoreArchive(ctx, tx, a)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			result = "created"
			if err := tx.QueryRow(ctx, `INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,$2,$3) RETURNING id`, lib, i.Title, NormalizeKey(i.Title)).Scan(&a); err != nil {
				return err
			}
			archiveID = a
			if autoTimestamp {
				if err := editLabel(ctx, tx, nil, a, fmt.Sprintf("date_added:%d", discoveredAt), true, "scan"); err != nil {
					return err
				}
			}
		}
		var rev uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_sha256,manifest_sha256,source_bytes,page_count,budget_checked,source_fingerprint)
 SELECT $1,coalesce(max(revision_no),0)+1,$2,$3,$4,$5,$6,true,$7 FROM qi.archive_revisions WHERE archive_id=$1 RETURNING id`, a, res.Format, hash[:], manifest, i.SizeBytes, len(pages), fingerprint).Scan(&rev); err != nil {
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
		_, err = tx.Exec(ctx, `INSERT INTO qi.archive_locations(archive_id,library_id,revision_id,storage_root,object_key,is_primary,source_size,source_mtime_ns,container_probed,last_verified_at)
 VALUES($1,$2,$3,$4,$5,NOT EXISTS(SELECT FROM qi.archive_locations WHERE archive_id=$1 AND is_primary),$6,$7,true,now()) ON CONFLICT(library_id,storage_backend,storage_root,object_key) DO UPDATE SET revision_id=excluded.revision_id,source_size=excluded.source_size,source_mtime_ns=excluded.source_mtime_ns,container_probed=true,available=true,last_verified_at=now()`, a, lib, rev, path, i.RelPath, i.SizeBytes, i.ModTimeUnixNS)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT qi.publish_revision($1,$2)`, a, rev)
		return err
	})
	return result, archiveID, err
}

func restoreArchive(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE qi.archives SET status='ready', updated_at=now() WHERE id=$1 AND status='missing'`, id)
	return err
}

// Compatibility path for adapters without metadata-only indexing.
func (s *Scanner) legacyScan(ctx context.Context, root *os.Root, i media.DiscoveredItem, active location) (res media.FastScanResult, err error) {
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
	res.Format = src.Format()
	if active.probed && active.format == res.Format && bytes.Equal(active.activeHash, hash[:]) {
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
	if len(pages) == 0 {
		return nil, errors.New("manifest has no indexable image pages")
	}
	if len(pages) > media.MaxArchivePages {
		return nil, fmt.Errorf("manifest has too many pages: %d (limit %d)", len(pages), media.MaxArchivePages)
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	var expanded int64
	keys := make(map[string]struct{}, len(pages))
	for n, p := range pages {
		// COPY text must round-trip exactly. Do not let JSON's replacement of
		// invalid UTF-8 produce a fingerprint for a key that PG cannot store.
		if p.MemberKey == "." || !fs.ValidPath(p.MemberKey) || len(p.MemberKey) > 4096 || strings.ContainsAny(p.MemberKey, "\\\x00") {
			return nil, fmt.Errorf("invalid manifest member key at page %d", n+1)
		}
		if _, exists := keys[p.MemberKey]; exists {
			return nil, fmt.Errorf("duplicate manifest member key at page %d", n+1)
		}
		keys[p.MemberKey] = struct{}{}
		if p.PageNo != n+1 || (p.Width == 0) != (p.Height == 0) || p.Width < 0 || p.Width > media.MaxImageWidth || p.Height < 0 || p.Height > media.MaxImageHeight || int64(p.Width)*int64(p.Height) > media.MaxImagePixels || p.SourceBytes < 0 || p.SourceBytes > media.MaxSourcePageBytes {
			return nil, fmt.Errorf("invalid manifest page %d", n+1)
		}
		expanded += p.SourceBytes
		if expanded > media.MaxArchiveExpandedBytes {
			return nil, errors.New("manifest exceeds archive expansion limit")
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
