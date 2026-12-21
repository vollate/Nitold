package catalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestWatchFilesystem(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "books")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.Mkdir(dir, 0700))
	must(os.WriteFile(filepath.Join(dir, "before.cbz"), nil, 0600))
	id := uuid.New()
	syncs := make(chan struct{}, 4)
	events := make(chan string, 32)
	callback := func(prefix string) func(context.Context, uuid.UUID, string) error {
		return func(_ context.Context, lib uuid.UUID, key string) error {
			if lib != id {
				t.Error(lib)
			}
			events <- prefix + key
			return nil
		}
	}
	w := &Watcher{base: base, debounce: 80 * time.Millisecond, interval: time.Hour, reload: make(chan struct{}, 1), libraries: func(context.Context) ([]watchRoot, error) {
		syncs <- struct{}{}
		return []watchRoot{{id, "books"}}, nil
	}, ingest: callback("+"), missing: callback("-")}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			must(err)
		case <-time.After(2 * time.Second):
			t.Error("watch did not stop")
		}
	}()
	wait := func(ch <-chan struct{}) {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("watch not ready")
		}
	}
	wait(syncs)
	w.Reload()
	wait(syncs)
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timeout waiting for %s", want)
		}
	}
	write := func(key string) { t.Helper(); must(os.WriteFile(filepath.Join(dir, key), []byte("content"), 0600)) }
	expect("+before.cbz")
	write("file.zip.part")
	must(os.Rename(filepath.Join(dir, "file.zip.part"), filepath.Join(dir, "book.cbz")))
	expect("+book.cbz")
	outside := filepath.Join(base, "outside")
	must(os.WriteFile(outside, nil, 0600))
	must(os.Rename(outside, filepath.Join(dir, "moved.zip")))
	expect("+moved.zip")
	must(os.MkdirAll(filepath.Join(outside, "pictures"), 0700))
	must(os.WriteFile(filepath.Join(outside, "pictures", "01.jpg"), nil, 0600))
	must(os.WriteFile(filepath.Join(outside, "album.zip"), nil, 0600))
	must(os.Rename(outside, filepath.Join(dir, "tree")))
	expect("+tree/album.zip")
	expect("+tree/pictures")
	expect("+tree")
	write("tree/pictures/02.jpg")
	expect("+tree/pictures")
	write("file.zip")
	time.Sleep(20 * time.Millisecond)
	write("file.zip")
	expect("+file.zip")
	must(os.Remove(filepath.Join(dir, "file.zip")))
	expect("-file.zip")
	must(os.Mkdir(filepath.Join(dir, "new"), 0700))
	expect("+new")
	write("new/next.zip")
	expect("+new/next.zip")
	write("new/image.jpg")
	expect("+new")
	must(os.Rename(dir, dir+"-offline"))
	select {
	case got := <-events:
		t.Fatal("event for offline root", got)
	case <-time.After(2 * w.debounce):
	}
}
