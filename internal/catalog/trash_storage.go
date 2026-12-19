package catalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/media/source"
)

func (s *Service) trashSourceMissing(path, key string) bool {
	if s.libraryRoot == "" || !validKey(key) {
		return false
	}
	root, err := openLibraryRoot(s.libraryRoot, path)
	if err != nil {
		// An offline library is not evidence that a particular file is gone.
		return false
	}
	defer root.Close()
	parent, err := source.OpenDirectory(root, filepath.Dir(key))
	if err == nil {
		defer parent.Close()
		_, err = parent.Lstat(filepath.Base(key))
	}
	return errors.Is(err, os.ErrNotExist)
}

func trashStorageError(err error) error {
	if errors.Is(err, syscall.EROFS) || errors.Is(err, os.ErrPermission) {
		return ErrTrashStorageReadOnly
	}
	return ErrTrashDeleteFailed
}

func (s *Service) deleteTrashSources(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	// Lock the historical as well as the primary locations. Never interpret an
	// old key relative to a new library root after an administrator edits it.
	rows, err := tx.Query(ctx, `SELECT l.root_path,x.storage_root,x.object_key
 FROM qi.archive_locations x JOIN qi.libraries l ON l.id=x.library_id
 WHERE x.archive_id=ANY($1::uuid[]) ORDER BY x.library_id,x.id FOR UPDATE OF x`, ids)
	if err != nil {
		return err
	}
	type location struct{ Root, Storage, Key string }
	locations, err := pgx.CollectRows(rows, pgx.RowToStructByPos[location])
	if err != nil || len(locations) == 0 {
		return err
	}
	paths := make([]string, 0, len(locations))
	for _, loc := range locations {
		if loc.Storage != loc.Root || (loc.Root != "" && !filepath.IsLocal(loc.Root)) || !validKey(loc.Key) || loc.Key == "." {
			return ErrTrashDeleteFailed
		}
		paths = append(paths, "/"+filepath.ToSlash(filepath.Join(loc.Root, loc.Key))+"/")
	}
	// Uniqueness of (library_id, storage_backend, storage_root, object_key)
	// alone doesn't protect overlapping libraries or other archives nested in
	// gallery directories. Match whole path components (including the final
	// slash) via the SP-GiST prefix index, collapsing repeated / and ./.
	var shared bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT FROM unnest($2::text[]) target(path) JOIN qi.archive_locations x
 ON regexp_replace('/'||x.storage_root||'/'||x.object_key||'/', '/([.]?/)+', '/', 'g') ^@ target.path
 WHERE NOT (x.archive_id=ANY($1::uuid[])))`, ids, paths).Scan(&shared)
	if err != nil {
		return err
	}
	if shared {
		return ErrTrashDeleteFailed
	}
	for _, loc := range locations {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, err := openLibraryRoot(s.libraryRoot, loc.Root)
		if err != nil {
			return trashStorageError(err)
		}
		err = removeAllInRoot(root, loc.Key)
		root.Close()
		if err != nil {
			return trashStorageError(err)
		}
	}
	return nil
}

// Pin intermediate directories too: os.Root alone permits links to siblings
// inside its tree. Only unlink a final symlink; never open its target.
func removeAllInRoot(root *os.Root, rel string) error {
	if !validKey(rel) || rel == "." {
		return os.ErrInvalid
	}
	if dir := filepath.Dir(rel); dir != "." {
		parent, err := source.OpenDirectory(root, dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer parent.Close()
		root, rel = parent, filepath.Base(rel)
	}
	err := removeTrashEntry(root, rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func removeTrashEntry(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return root.Remove(name)
	}
	dir, err := source.OpenDirectory(root, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := removeAllInRoot(dir, entry.Name()); err != nil {
			return err
		}
	}
	return root.Remove(name)
}
