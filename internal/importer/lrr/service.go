package lrr

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/catalog"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
)

type Service struct {
	pool        *pgxpool.Pool
	libraryRoot string
}

func NewService(pool *pgxpool.Pool, libraryRoot string) *Service { return &Service{pool, libraryRoot} }
func requireAdmin(ctx context.Context, tx pgx.Tx, actor uuid.UUID) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT true FROM qi.users WHERE id=$1 AND status='active' AND role='admin' FOR SHARE`, actor).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	return err
}

type target struct{ ID, Revision uuid.UUID }

// Nil UUID is the ambiguity sentinel; colliding names never select the first row.
type index map[string]target

func (m index) add(key string, t target) {
	if key == "" {
		return
	}
	if prev, ok := m[key]; ok && prev != t {
		m[key] = target{}
	} else {
		m[key] = t
	}
}

type legacyFile struct {
	target
	key         string
	size, mtime *int64
}
type libraryIndex struct {
	prefix, names, paths index
	missing              []legacyFile
}

func nameKey(s string) string {
	s = strings.ReplaceAll(s, "\\", "/")
	s = catalog.NormalizeKey(filepath.Base(s))
	for _, ext := range []string{".tar.zst", ".tar.gz", ".cbz", ".zip", ".rar", ".cbr", ".7z", ".cb7", ".tar", ".pdf", ".tgz", ".tzst"} {
		if strings.HasSuffix(s, ext) {
			return strings.TrimSuffix(s, ext)
		}
	}
	return s
}
func (m libraryIndex) match(a Archive) Match {
	v := Match{ArcID: a.ArcID, Method: "unmatched"}
	set := func(t target, method string) Match {
		if t.ID == uuid.Nil {
			v.Method = "ambiguous"
		} else {
			v.Method = method
			v.ArchiveID = &t.ID
			v.RevisionID = &t.Revision
		}
		return v
	}
	if t, ok := m.prefix[a.ArcID]; ok {
		return set(t, "prefix_sha1")
	}
	p := catalog.NormalizeKey(strings.ReplaceAll(a.Filename, "\\", "/"))
	if t, ok := m.paths[p]; ok {
		return set(t, "filename")
	}
	var candidate target
	found := false
	for _, s := range []string{a.Filename, a.Title} {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if t, ok := m.names[nameKey(s)]; ok {
			if found && t != candidate {
				return set(target{}, "")
			}
			candidate = t
			found = true
		}
	}
	if found {
		return set(candidate, "filename")
	}
	return v
}
func (s *Service) loadIndex(ctx context.Context, tx pgx.Tx, lib uuid.UUID, path string) (libraryIndex, error) {
	m := libraryIndex{prefix: index{}, names: index{}, paths: index{}}
	rows, err := tx.Query(ctx, `SELECT a.id,r.id,a.title,coalesce(r.source_fingerprint->>'prefix_sha1',''),coalesce(x.object_key,''),r.format,
            x.source_size,x.source_mtime_ns FROM qi.archives a
        JOIN qi.archive_revisions r ON r.id=a.active_revision_id
        LEFT JOIN qi.archive_locations x ON x.archive_id=a.id AND x.revision_id=r.id AND x.available AND x.storage_root=$2
        WHERE a.library_id=$1 AND a.status='ready'`, lib, path)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var t target
		var title, h, key, format string
		var size, mtime *int64
		if err = rows.Scan(&t.ID, &t.Revision, &title, &h, &key, &format, &size, &mtime); err != nil {
			return m, err
		}
		if title != "" {
			m.names.add(nameKey(title), t)
		}
		if key != "" {
			m.names.add(nameKey(key), t)
			m.paths.add(catalog.NormalizeKey(key), t)
		}
		if h == "" && format != "folder" && key != "" {
			m.missing = append(m.missing, legacyFile{t, key, size, mtime})
		}
		m.prefix.add(strings.ToLower(h), t)
		if err = ctx.Err(); err != nil {
			return m, err
		}
	}
	return m, rows.Err()
}

// Only a miss in the revision fingerprints needs disk I/O. Hash each legacy
// location once per preview; an immutable revision fingerprint always outranks
// a prefix reconstructed from today's filesystem.
func (m *libraryIndex) loadMissing(ctx context.Context, basePath, path string) error {
	if len(m.missing) == 0 {
		return nil
	}
	base, err := os.OpenRoot(basePath)
	if err != nil {
		return err
	}
	defer base.Close()
	root, err := source.OpenDirectory(base, filepath.Clean(path))
	if err != nil {
		return err
	}
	defer root.Close()
	recovered := index{}
	for _, f := range m.missing {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.size != nil || f.mtime != nil {
			st, err := root.Stat(f.key)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if (f.size != nil && st.Size() != *f.size) || (f.mtime != nil && st.ModTime().UnixNano() != *f.mtime) {
				return fmt.Errorf("legacy revision %s changed on disk; rescan first", f.Revision)
			}
		}
		sum, err := source.PrefixSHA1(ctx, root, f.key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("legacy revision %s prefix: %w", f.Revision, err)
		}
		recovered.add(hex.EncodeToString(sum[:]), f.target)
	}
	for key, t := range recovered {
		if _, stored := m.prefix[key]; !stored {
			m.prefix[key] = t
		}
	}
	m.missing = nil
	return nil
}

// PostgreSQL caps import_runs.report at 256 KiB. Keep only a bounded summary
// there; stage the whitelisted plan in transactional PG large objects, not a
// process-local map, mutable library file, or the original private backup.
// Two streams permit categories-before-archives input with bounded memory.
type planReport struct {
	Preview     PreviewResult `json:"preview"`
	ArchiveOID  uint32        `json:"archive_oid,omitempty"`
	CategoryOID uint32        `json:"category_oid,omitempty"`
	Result      ApplyResult   `json:"result,omitempty"`
}
type planArchive struct {
	Match
	Tags string `json:"tags"`
}
type stage struct {
	oid uint32
	buf *bufio.Writer
	enc *json.Encoder
	sum hash.Hash
}

func newStage(ctx context.Context, tx pgx.Tx) (stage, error) {
	lo := tx.LargeObjects()
	id, err := lo.Create(ctx, 0)
	if err != nil {
		return stage{}, err
	}
	obj, err := lo.Open(ctx, id, pgx.LargeObjectModeWrite)
	if err != nil {
		return stage{}, err
	}
	b := bufio.NewWriterSize(obj, 65536)
	h := sha256.New()
	return stage{id, b, json.NewEncoder(io.MultiWriter(b, h)), h}, nil
}
func planDigest(a, c hash.Hash) []byte {
	d := sha256.Sum256(append(a.Sum(nil), c.Sum(nil)...))
	return d[:]
}
func (s *Service) Preview(ctx context.Context, actorID, libraryID uuid.UUID, sourceName string, backupData io.Reader) (PreviewResult, error) {
	out := PreviewResult{MatchedSamples: []Match{}, UnmatchedSamples: []Match{}}
	if backupData == nil || strings.TrimSpace(sourceName) == "" || len(sourceName) > 1024 {
		return out, ErrInvalidBackup
	}
	err := pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		var path string
		if err := tx.QueryRow(ctx, `SELECT root_path FROM qi.libraries WHERE id=$1`, libraryID).Scan(&path); err != nil {
			return err
		}
		var m libraryIndex
		a, err := newStage(ctx, tx)
		if err != nil {
			return err
		}
		c, err := newStage(ctx, tx)
		if err != nil {
			return err
		}
		keys := map[string]struct{}{}
		input := sha256.New()
		err = parse(io.TeeReader(backupData, input), MaxBackupBytes, MaxArchives, func(archive Archive) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if m.prefix == nil {
				var err error
				m, err = s.loadIndex(ctx, tx, libraryID, path)
				if err != nil {
					return err
				}
			}
			if _, have := m.prefix[archive.ArcID]; !have && len(m.missing) > 0 {
				if err := m.loadMissing(ctx, s.libraryRoot, path); err != nil {
					return err
				}
			}
			for raw := range strings.SplitSeq(archive.Tags, ",") {
				if l, ok := normalize(raw); ok {
					keys[l.NS+":"+l.N] = struct{}{}
				}
			}
			out.Labels = len(keys)
			match := m.match(archive)
			if match.Method == "prefix_sha1" {
				out.BySHA1++
			}
			if match.Method == "filename" {
				out.ByFilename++
			}
			switch match.Method {
			case "unmatched":
				out.Unmatched++
			case "ambiguous":
				out.Ambiguous++
			default:
				out.Matched++
			}
			samples := &out.MatchedSamples
			if match.ArchiveID == nil {
				samples = &out.UnmatchedSamples
			}
			if len(*samples) < 50 {
				*samples = append(*samples, match)
				out.Matches = append(out.Matches, match)
			}
			if match.ArchiveID == nil {
				archive.Tags = ""
			}
			return a.enc.Encode(planArchive{match, archive.Tags})
		}, func(category Category) error {
			out.Categories++
			if len(out.CategoryNames) < 32 {
				out.CategoryNames = append(out.CategoryNames, category.Name)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return c.enc.Encode(category)
		})
		if err != nil {
			return err
		}
		if err = a.buf.Flush(); err != nil {
			return err
		}
		if err = c.buf.Flush(); err != nil {
			return err
		}
		// Each preview is an independently reviewable source snapshot. Never reuse a
		// previous run's decisions for a missing or ambiguous archive.
		if err = tx.QueryRow(ctx, `INSERT INTO qi.import_sources(library_id,name) VALUES($1,$2) RETURNING id`, libraryID, sourceName).Scan(&out.SourceID); err != nil {
			return err
		}
		out.RunID = uuid.New()
		digest := planDigest(a.sum, c.sum)
		out.MappingDigest = hex.EncodeToString(digest)
		out.InputDigest = hex.EncodeToString(input.Sum(nil))
		_, err = tx.Exec(ctx, `INSERT INTO qi.import_runs(id,source_id,requested_by,input_digest,mapping_digest,status,report) VALUES($1,$2,$3,$4,$5,'preview',$6)`, out.RunID, out.SourceID, actorID, input.Sum(nil), digest, planReport{Preview: out, ArchiveOID: a.oid, CategoryOID: c.oid})
		return err
	})
	if err != nil {
		return PreviewResult{}, err
	}
	return out, nil
}

type application struct {
	tx                 pgx.Tx
	actor, source, lib uuid.UUID
	tagged, untagged   map[uuid.UUID]bool
	result             ApplyResult
}

// consume reads the stream in order; effects are rolled back if its digest
// differs from Preview. The read buffer amortizes PG large-object calls.
func consume[T any](ctx context.Context, tx pgx.Tx, oid uint32, visit func(T) error) (hash.Hash, error) {
	lo := tx.LargeObjects()
	f, err := lo.Open(ctx, oid, pgx.LargeObjectModeRead)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	dec := json.NewDecoder(io.TeeReader(bufio.NewReaderSize(f, 65536), h))
	for {
		var v T
		err = dec.Decode(&v)
		if errors.Is(err, io.EOF) {
			return h, f.Close()
		}
		if err != nil {
			return nil, err
		}
		if err = visit(v); err != nil {
			return nil, err
		}
	}
}
func (s *Service) Apply(ctx context.Context, actorID, runID uuid.UUID, opts ApplyOptions) (ApplyResult, error) {
	var out ApplyResult
	err := pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		if opts.Visibility == "" {
			opts.Visibility = "global"
		}
		if opts.Visibility != "global" && opts.Visibility != "shared" && opts.Visibility != "personal" {
			return ErrInvalidBackup
		}
		ap := application{tagged: map[uuid.UUID]bool{}, untagged: map[uuid.UUID]bool{}, tx: tx, actor: actorID, result: ApplyResult{RunID: runID}}
		var report planReport
		var status string
		var digest []byte
		if err := tx.QueryRow(ctx, `SELECT r.status,r.report,r.mapping_digest,s.id,s.library_id FROM qi.import_runs r JOIN qi.import_sources s ON s.id=r.source_id WHERE r.id=$1 FOR UPDATE OF r`, runID).Scan(&status, &report, &digest, &ap.source, &ap.lib); err != nil {
			return err
		}
		if status == "succeeded" {
			out = report.Result
			return nil
		}
		if status != "preview" {
			return fmt.Errorf("cannot apply run in %s state", status)
		}
		batch := make([]planArchive, 0, 128)
		batchBytes := 0
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			err := ap.archives(ctx, batch)
			clear(batch)
			batch = batch[:0]
			batchBytes = 0
			return err
		}
		ash, err := consume(ctx, tx, report.ArchiveOID, func(p planArchive) error {
			if p.ArchiveID != nil {
				batch = append(batch, p)
				batchBytes += len(p.Tags)
				if len(batch) == cap(batch) || batchBytes >= 1<<20 {
					return flush()
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err = flush(); err != nil {
			return err
		}
		csh, err := consume(ctx, tx, report.CategoryOID, func(c Category) error {
			if opts.SkipCategories {
				ap.result.CategoriesForReview++
				return nil
			}
			return ap.category(ctx, c, opts)
		})
		if err != nil {
			return err
		}
		if !bytes.Equal(planDigest(ash, csh), digest) {
			return errors.New("preview plan digest mismatch")
		}
		if err = release(ctx, tx, &report); err != nil {
			return err
		}
		ap.result.Tagged = len(ap.tagged)
		ap.result.UntagRemoved = len(ap.untagged)
		report.Result = ap.result
		_, err = tx.Exec(ctx, `UPDATE qi.import_runs SET status='succeeded',report=$2 WHERE id=$1`, runID, report)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome,details) VALUES($1,$2,'lrr.apply','import_run',$3,'allowed',$4)`, actorID, ap.lib, runID.String(), ap.result)
		out = ap.result
		return err
	})
	if err != nil {
		return ApplyResult{}, err
	}
	return out, nil
}
func release(ctx context.Context, tx pgx.Tx, r *planReport) error {
	lo := tx.LargeObjects()
	for _, id := range []uint32{r.ArchiveOID, r.CategoryOID} {
		if err := lo.Unlink(ctx, id); err != nil {
			return err
		}
	}
	r.ArchiveOID, r.CategoryOID = 0, 0
	return nil
}

// DiscardPreview releases an abandoned preview without applying it.
func (s *Service) DiscardPreview(ctx context.Context, actorID, runID uuid.UUID) error {
	return pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		var rep planReport
		if err := tx.QueryRow(ctx, `SELECT report FROM qi.import_runs WHERE id=$1 AND status='preview' FOR UPDATE`, runID).Scan(&rep); err != nil {
			return err
		}
		if err := release(ctx, tx, &rep); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE qi.import_runs SET status='cancelled',report=$2 WHERE id=$1`, runID, rep)
		return err
	})
}
