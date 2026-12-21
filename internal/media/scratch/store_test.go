package scratch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"nitold/internal/media"
)

func testStore(t *testing.T, quota int64) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir(), quota)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestVirtualMemberNameNeverBecomesPath(t *testing.T) {
	s := testStore(t, 0)
	const name = "Vol:1/12:30.png"
	e, err := s.Get(t.Context(), [32]byte{1}, func(w *Writer) error {
		if err := w.Add("skip", 0, nil); err != nil {
			return err
		}
		return w.Add(name, 4, strings.NewReader("page"))
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if files := e.Files(); len(files) != 1 || files[0].Name != name || files[0].Index != 1 {
		t.Fatal(files)
	}
	entries, err := os.ReadDir(e.dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "1" || entries[1].Name() != "manifest" {
		t.Fatal(entries, err)
	}
}

func TestSingleflightAndPublication(t *testing.T) {
	s := testStore(t, 0)
	key := sha256.Sum256([]byte("book"))
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	fill := func(w *Writer) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		if err := w.Add("nested/page.png", 4, strings.NewReader("page")); err != nil {
			return err
		}
		<-release
		return nil
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := s.Get(context.Background(), key, fill)
			if err != nil {
				t.Error(err)
				return
			}
			defer e.Close()
			ms := e.Files()
			if len(ms) != 1 || ms[0].Name != "nested/page.png" {
				t.Error(ms)
				return
			}
			f, err := e.Open(ms[0].Index)
			if err != nil {
				t.Error(err)
				return
			}
			f.Close()
		}()
	}
	<-started
	if _, err := s.Lookup(key); !errors.Is(err, fs.ErrNotExist) {
		t.Error("visible before commit", err)
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate extraction")
	}
}
func TestBudgetRollback(t *testing.T) {
	s := testStore(t, 2048)
	key := [32]byte{1}
	for _, bad := range []func(*Writer) error{func(w *Writer) error { return w.Add("../outside", 0, strings.NewReader("")) }, func(w *Writer) error { return w.Add("/root", 0, strings.NewReader("")) }, func(w *Writer) error { return w.Add("page", 1, strings.NewReader("XX")) }, func(w *Writer) error { return w.Add("page", 3000, strings.NewReader("")) }, func(w *Writer) error { return w.Add("page", media.MaxSourcePageBytes+1, strings.NewReader("")) }, func(w *Writer) error {
		if err := w.Add("ignored", media.MaxArchiveExpandedBytes, nil); err != nil {
			return err
		}
		return w.Add("ignored", 1, nil)
	}, func(w *Writer) error {
		for range media.MaxArchiveEntries {
			if err := w.Add("ignored", 0, nil); err != nil {
				return err
			}
		}
		return w.Add("extra", 0, nil)
	}, func(w *Writer) error {
		w.files = make([]File, media.MaxArchivePages)
		return w.Add("extra", 0, bytes.NewReader(nil))
	}} {
		_, err := s.Get(context.Background(), key, bad)
		if err == nil || s.used != 0 {
			t.Fatal(err, s.used)
		}
		es, err := os.ReadDir(s.dir)
		if err != nil || len(es) != 0 {
			t.Fatal(es, err)
		}
	}
}
func TestPinnedLRU(t *testing.T) {
	s := testStore(t, 140)
	fill := func(w *Writer) error { return w.Add("p", 20, strings.NewReader(strings.Repeat("z", 20))) }
	get := func(k byte) *Entry {
		e, err := s.Get(context.Background(), [32]byte{k}, fill)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	a := get(1)
	get(2).Close()
	get(3).Close()
	if _, err := s.Lookup([32]byte{2}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("did not evict unpinned entry", err)
	}
	a.Close()
	get(1).Close()
	get(4).Close()
	if _, err := s.Lookup([32]byte{3}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("did not evict least recently used", err)
	}
}
func TestRejectLinkedRoot(t *testing.T) {
	base := t.TempDir()
	link := filepath.Join(base, "scratch")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(link, 0); err == nil {
		t.Fatal("followed symlink")
	}
}
