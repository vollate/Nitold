package catalog_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media"
	"nitold/internal/media/source"
)

// Use real discovery and filesystem metadata, but count (or block) decoder opens.
type scanFixture struct {
	fixture
	opens  atomic.Int32
	onOpen func(context.Context, string) error
}

func (*scanFixture) Discover(ctx context.Context, root *os.Root) ([]media.DiscoveredItem, error) {
	return (source.Opener{}).Discover(ctx, root)
}
func (f *scanFixture) OpenContext(ctx context.Context, root *os.Root, path string, format media.Format) (media.MediaSource, error) {
	f.opens.Add(1)
	if f.onOpen != nil {
		if err := f.onOpen(ctx, path); err != nil {
			return nil, err
		}
	}
	return f.Open(root, path, format)
}
func newScanFixture(t *testing.T) (*catalog.Scanner, *scanFixture, uuid.UUID, string) {
	t.Helper()
	pool := jobstest.Pool(t)
	var lib uuid.UUID
	if err := pool.QueryRow(context.Background(), `INSERT INTO qi.libraries(name) VALUES('scan') RETURNING id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	f := new(scanFixture)
	return catalog.NewScanner(pool, f, root), f, lib, root
}
func TestScanProgressAndFastSkip(t *testing.T) {
	sc, f, lib, dir := newScanFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() (catalog.ScanReport, []catalog.ScanProgress) {
		t.Helper()
		var events []catalog.ScanProgress
		rep, err := sc.ScanLibraryProgress(ctx, lib, func(p catalog.ScanProgress) { events = append(events, p) })
		if err != nil {
			t.Fatal(err)
		}
		return rep, events
	}
	write("a.zip", "a")
	write("b.zip", "b")
	rep, _ := scan()
	if rep.Created != 2 || f.opens.Load() != 2 {
		t.Fatal(rep)
	}
	rep, _ = scan()
	if rep.Skipped != 2 || f.opens.Load() != 2 {
		t.Fatalf("unchanged inputs reopened: %+v opens=%d", rep, f.opens.Load())
	}
	path := filepath.Join(dir, "a.zip")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Change only size, keeping the original mtime.
	write("a.zip", "aa")
	if err = os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	write("c.zip", "c")
	write("bad.zip", "\x00")
	rep, events := scan()
	if f.opens.Load() != 5 || rep.Created != 1 || rep.Updated != 1 || rep.Skipped != 1 || rep.Failed != 1 {
		t.Fatal(rep, events)
	}
	if len(events) != 6 || events[0] != (catalog.ScanProgress{Total: 4, Discovered: 4}) || events[1] != (catalog.ScanProgress{Total: 4, Discovered: 4, RelPath: "a.zip"}) {
		t.Fatal(events)
	}
	counts := catalog.ScanProgress{Total: 4, Discovered: 4}
	seen := map[string]bool{}
	for _, p := range events[2:] {
		if seen[p.RelPath] {
			t.Fatal(p)
		}
		seen[p.RelPath] = true
		counts.Done++
		counts.RelPath = p.RelPath
		switch p.RelPath {
		case "a.zip":
			counts.Updated++
		case "b.zip":
			counts.Skipped++
		case "c.zip":
			counts.Created++
		case "bad.zip":
			counts.Failed++
		default:
			t.Fatal(p)
		}
		if p != counts {
			t.Fatalf("got %+v, want %+v", p, counts)
		}
	}
	if err = os.Remove(filepath.Join(dir, "bad.zip")); err != nil {
		t.Fatal(err)
	}
	// Touch without changing contents, then confirm the refreshed mtime is reused.
	later := st.ModTime().Add(time.Minute)
	if err = os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rep, _ = scan()
		if rep.Skipped != 3 || f.opens.Load() != 6 {
			t.Fatal(rep, f.opens.Load())
		}
	}
}
func TestCommittedImportsSurviveCancellation(t *testing.T) {
	sc, _, lib, dir := newScanFixture(t)
	var seen []uuid.UUID
	sc.OnArchivesCreated = func(ctx context.Context, got uuid.UUID, ids []uuid.UUID) {
		if _, bounded := ctx.Deadline(); ctx.Err() != nil || !bounded || got != lib {
			t.Errorf("invalid delivery context: %v, bounded=%v, lib=%s", ctx.Err(), bounded, got)
		}
		seen = append(seen, ids...)
	}
	for _, key := range []string{"a.zip", "b.zip"} {
		if err := os.WriteFile(filepath.Join(dir, key), []byte(key), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := sc.ScanLibraryWithProgress(ctx, lib, func(int, int, string) { cancel() })
	if !errors.Is(err, context.Canceled) || r.Created != 1 || len(seen) != 1 {
		t.Fatal(r, err, seen)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	sc.AfterPublish = stop
	if err := sc.IngestPath(ctx, lib, "b.zip"); err != nil || len(seen) != 2 || seen[0] == seen[1] {
		t.Fatal(err, seen)
	}
	r, err = sc.ScanLibrary(t.Context(), lib)
	if err != nil || r.Skipped != 2 || len(seen) != 2 {
		t.Fatal(r, err, seen)
	}
}

func TestScanDeliversFullChunksBeforeFinish(t *testing.T) {
	sc, _, lib, dir := newScanFixture(t)
	for i := range 201 {
		key := fmt.Sprintf("%03d.zip", i)
		if err := os.WriteFile(filepath.Join(dir, key), []byte(key), 0600); err != nil {
			t.Fatal(err)
		}
	}
	seen := make(map[uuid.UUID]bool)
	complete := false
	sc.OnArchivesCreated = func(ctx context.Context, _ uuid.UUID, ids []uuid.UUID) {
		if ctx.Err() != nil || !complete && len(ids) != 200 || complete && len(ids) != 1 {
			t.Errorf("unexpected delivery at complete=%v: %d, %v", complete, len(ids), ctx.Err())
		}
		for _, id := range ids {
			if id == uuid.Nil || seen[id] {
				t.Errorf("invalid or duplicate ID %s", id)
			}
			seen[id] = true
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := sc.ScanLibraryProgress(ctx, lib, func(p catalog.ScanProgress) {
		if p.Done == 201 {
			complete = true
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || r.Created != 201 || len(seen) != 201 {
		t.Fatal(r, err, len(seen))
	}
}

func TestScanWorkersAndCancellation(t *testing.T) {
	sc, f, lib, dir := newScanFixture(t)
	for i := range 10 {
		path := filepath.Join(dir, fmt.Sprintf("%02d.zip", i))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := os.Truncate(path, 32<<20); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct{ concurrency, want int }{{0, 2}, {20, 8}} {
		t.Run(fmt.Sprint(tc.concurrency), func(t *testing.T) {
			sc.Concurrency = tc.concurrency
			started := make(chan struct{}, 10)
			f.onOpen = func(ctx context.Context, _ string) error { started <- struct{}{}; <-ctx.Done(); return ctx.Err() }
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			var events []catalog.ScanProgress
			go func() {
				_, err := sc.ScanLibraryProgress(ctx, lib, func(p catalog.ScanProgress) { events = append(events, p) })
				done <- err
			}()
			for range tc.want {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("workers did not open concurrently")
				}
			}
			select {
			case <-started:
				t.Fatal("concurrency cap exceeded")
			case <-time.After(30 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("workers ignored cancellation")
			}
			if len(events) != 3 || events[0].RelPath != "" || events[1].RelPath != "00.zip" || events[2] != (catalog.ScanProgress{Total: 10, Discovered: 10, RelPath: "01.zip"}) {
				t.Fatal(events)
			}
		})
	}
}
