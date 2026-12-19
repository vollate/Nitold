package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/authz"
)

func TestRemoveAllInRoot(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	must(err)
	defer root.Close()
	must(os.MkdirAll(filepath.Join(base, "book", "part"), 0700))
	must(os.Mkdir(filepath.Join(base, "safe"), 0700))
	for _, key := range []string{"file.zip", "book/part/1.jpg", "safe/keep"} {
		must(os.WriteFile(filepath.Join(base, key), []byte("ok"), 0600))
	}
	outside := t.TempDir()
	must(os.WriteFile(filepath.Join(outside, "keep"), []byte("ok"), 0600))
	must(os.Symlink(outside, filepath.Join(base, "book", "outside")))
	must(os.Symlink("../safe", filepath.Join(base, "book", "inside")))
	must(os.Symlink("safe", filepath.Join(base, "link")))
	must(os.Symlink("missing", filepath.Join(base, "dangling")))
	for _, key := range []string{"", ".", "..", "../x", outside, "book/../safe", "book//part", "link/keep"} {
		if err := removeAllInRoot(root, key); err == nil {
			t.Fatalf("accepted %q", key)
		}
	}
	for _, key := range []string{"file.zip", "book", "link", "dangling", "gone/file"} {
		must(removeAllInRoot(root, key))
		must(removeAllInRoot(root, key))
		if _, err := root.Lstat(key); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(key, err)
		}
	}
	for _, path := range []string{filepath.Join(base, "safe", "keep"), filepath.Join(outside, "keep")} {
		if b, err := os.ReadFile(path); err != nil || string(b) != "ok" {
			t.Fatal(path, err)
		}
	}
}

func TestTrashStorageErrors(t *testing.T) {
	for err, want := range map[error]error{syscall.EROFS: ErrTrashStorageReadOnly, syscall.EACCES: ErrTrashStorageReadOnly, syscall.EPERM: ErrTrashStorageReadOnly, syscall.EIO: ErrTrashDeleteFailed} {
		if got := trashStorageError(&os.PathError{Op: "remove", Err: err}); got != want {
			t.Fatal(err, got)
		}
	}
}

func TestTrashGuards(t *testing.T) {
	ctx := t.Context()
	forbidden := errors.New("forbidden")
	s := NewService(nil, nil, forbidden)
	id, lib, other := uuid.New(), uuid.New(), uuid.New()
	p := &authz.UserPolicy{UserID: id, Status: "active", Role: authz.RoleManager, Libraries: map[uuid.UUID]authz.LibraryScope{lib: {CanManage: true}}}
	if _, err := s.EmptyTrash(ctx, id, p, nil); !errors.Is(err, forbidden) {
		t.Fatal(err)
	}
	if _, err := s.EmptyTrash(ctx, id, p, &other); !errors.Is(err, forbidden) {
		t.Fatal(err)
	}
	if _, _, err := s.ListTrashedArchives(ctx, p, &other, "", 10, 0, 0); !errors.Is(err, forbidden) {
		t.Fatal(err)
	}
	for _, ids := range [][]uuid.UUID{nil, {uuid.Nil}, {id, id}, make([]uuid.UUID, 201)} {
		for _, fn := range []func() (int, error){
			func() (int, error) { return s.TrashArchives(ctx, id, p, ids) },
			func() (int, error) { return s.RestoreTrashedArchives(ctx, id, p, ids) },
			func() (int, error) { return s.PurgeTrashedArchives(ctx, id, p, ids) },
		} {
			if _, err := fn(); !errors.Is(err, ErrInvalidInput) {
				t.Fatal(err)
			}
		}
	}
	p.Role = authz.RoleUser
	if _, err := s.RestoreTrashedArchives(ctx, id, p, []uuid.UUID{id}); !errors.Is(err, forbidden) {
		t.Fatal(err)
	}
	if _, err := s.PurgeTrashedArchives(ctx, id, p, []uuid.UUID{id}); !errors.Is(err, forbidden) {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{0, -time.Hour} {
		if n, err := s.PurgeExpiredTrash(ctx, d); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	}
}
