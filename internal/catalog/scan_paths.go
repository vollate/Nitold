package catalog

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/media"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
)

func validKey(key string) bool { return filepath.IsLocal(key) && filepath.Clean(key) == key }
func (s *Scanner) openLibrary(path string) (*os.Root, error) {
	return openLibraryRoot(s.libraryRoot, path)
}

func openLibraryRoot(libraryRoot, path string) (*os.Root, error) {
	base, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return source.OpenDirectory(base, filepath.Clean(path))
}
func (s *Scanner) libraryPath(ctx context.Context, id uuid.UUID) (string, error) {
	var path string
	err := s.pool.QueryRow(ctx, `SELECT root_path FROM qi.libraries WHERE id=$1`, id).Scan(&path)
	return path, err
}

func (s *Scanner) IngestPath(ctx context.Context, lib uuid.UUID, key string) error {
	if !validKey(key) {
		return ErrInvalidInput
	}
	path, err := s.libraryPath(ctx, lib)
	if err != nil {
		return err
	}
	root, err := s.openLibrary(path)
	if err != nil {
		return err
	}
	defer root.Close()
	item, ok, err := source.DiscoverPath(ctx, root, key)
	if err != nil {
		return err
	}
	if !ok {
		// Removing the last image leaves a directory on disk but no gallery.
		st, err := root.Lstat(key)
		if err != nil {
			return err
		}
		if st.IsDir() {
			return s.reconcileMissing(ctx, lib, path, root, missingSelection{key: key})
		}
		return nil
	}
	result, id, err := s.scanItem(ctx, root, path, lib, item, time.Now().Unix())
	if err != nil {
		return err
	}
	if result != "unchanged" && s.AfterPublish != nil {
		s.AfterPublish()
	}
	if result == "created" && s.OnArchivesCreated != nil {
		s.OnArchivesCreated(ctx, lib, []uuid.UUID{id})
	}
	return nil
}

// findMovedArchive handles an out-of-order rename. A matching hash alone
// isn't evidence of a move: keep ordinary on-disk duplicates independent.
// The caller holds the library's publication lock. Only consider candidates
// whose every available location is under the pinned root and actually gone.
func (s *Scanner) findMovedArchive(ctx context.Context, tx pgx.Tx, root *os.Root, path string, lib uuid.UUID, hash []byte, format media.Format, manifest []byte, stamp *int64) (uuid.UUID, uuid.UUID, error) {
	type candidate struct {
		ID, Revision uuid.UUID
		Keys         []string
	}
	rows, err := tx.Query(ctx, `SELECT a.id,r.id,ARRAY(SELECT x.object_key FROM qi.archive_locations x WHERE x.archive_id=a.id AND x.available AND x.storage_root=$2)
 FROM qi.archives a JOIN qi.archive_revisions r ON a.active_revision_id=r.id WHERE a.library_id=$1 AND a.status='ready' AND r.source_sha256=$3 AND r.format=$4 AND r.manifest_sha256=$5
 AND ($6::bigint IS NULL OR EXISTS(SELECT FROM qi.archive_locations x WHERE x.revision_id=r.id AND x.available AND x.source_mtime_ns=$6))
 AND NOT EXISTS(SELECT FROM qi.archive_locations x WHERE x.archive_id=a.id AND x.available AND x.storage_root<>$2)
 ORDER BY a.updated_at DESC,a.id FOR UPDATE OF a SKIP LOCKED`, lib, path, hash, format, manifest, stamp)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	cs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
next:
	for _, c := range cs {
		if len(c.Keys) == 0 {
			continue
		}
		for _, key := range c.Keys {
			if _, err := root.Lstat(key); !errors.Is(err, os.ErrNotExist) {
				continue next
			}
		}
		if err := s.verifyRoot(path, root); err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE qi.archive_locations SET available=false WHERE archive_id=$1 AND available`, c.ID); err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		_, err := tx.Exec(ctx, `UPDATE qi.archives SET status='missing' WHERE id=$1`, c.ID)
		return c.ID, c.Revision, err
	}
	return uuid.Nil, uuid.Nil, pgx.ErrNoRows
}

func (s *Scanner) MarkPathMissing(ctx context.Context, lib uuid.UUID, key string) error {
	if !validKey(key) || key == "." {
		return ErrInvalidInput
	}
	path, err := s.libraryPath(ctx, lib)
	if err != nil {
		return err
	}
	root, err := s.openLibrary(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return s.reconcileMissing(ctx, lib, path, root, missingSelection{key: key, subtree: true})
}

// Re-open the configured root: a descriptor from discovery can outlive a
// rename/unmount. Fail closed on unreadable roots or uncertain file status.
func (s *Scanner) verifyRoot(path string, pinned *os.Root) error {
	current, err := s.openLibrary(path)
	if err != nil {
		return err
	}
	defer current.Close()
	dir, err := current.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	a, err := dir.Stat()
	if err != nil {
		return err
	}
	b, err := pinned.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(a, b) {
		return errors.New("library root replaced")
	}
	_, err = dir.ReadDir(1)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type missingSelection struct {
	// Empty key: full discovery. Otherwise check one empty gallery folder
	// (exact key) or the removed path and its descendants (subtree).
	key     string
	subtree bool
	present []string
	started *time.Time
}

func (s *Scanner) reconcileMissing(ctx context.Context, lib uuid.UUID, path string, root *os.Root, sel missingSelection) error {
	var changed bool
	err := pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT true FROM qi.libraries WHERE id=$1 AND root_path=$2 FOR NO KEY UPDATE`, lib, path).Scan(&ok); err != nil {
			return err
		}
		if err := s.verifyRoot(path, root); err != nil {
			return err
		}
		if sel.key != "" && !sel.subtree {
			// Re-check under the publication lock, and never hide descendant archives.
			_, found, err := source.DiscoverPath(ctx, root, sel.key)
			if err != nil || found {
				return err
			}
		} else if sel.subtree {
			if _, err := root.Lstat(sel.key); err == nil {
				return nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		// starts_with is literal (unlike LIKE, '%' and '_' are ordinary characters).
		locations, err := tx.Exec(ctx, `UPDATE qi.archive_locations x SET available=false WHERE library_id=$1 AND storage_root=$2 AND available
 AND EXISTS (SELECT FROM qi.archives a WHERE a.id=x.archive_id AND a.status='ready') AND
 (($3='' AND NOT(object_key=ANY($4::text[])) AND (last_verified_at IS NULL OR last_verified_at<=$5)) OR ($3<>'' AND (object_key=$3 OR ($6 AND starts_with(object_key,$3||'/')))))`, lib, path, sel.key, sel.present, sel.started, sel.subtree)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE qi.archives a SET status='missing',updated_at=now() WHERE library_id=$1 AND status='ready'
 AND ($3='' OR EXISTS(SELECT FROM qi.archive_locations x WHERE x.archive_id=a.id AND x.storage_root=$2 AND (x.object_key=$3 OR ($4 AND starts_with(x.object_key,$3||'/')))))
 AND NOT EXISTS(SELECT FROM qi.archive_locations x WHERE x.archive_id=a.id AND x.available AND ($3<>'' OR x.storage_root=$2))`, lib, path, sel.key, sel.subtree)
		changed = tag.RowsAffected() > 0 || locations.RowsAffected() > 0
		return err
	})
	if err == nil && changed && s.AfterPublish != nil {
		s.AfterPublish()
	}
	return err
}
