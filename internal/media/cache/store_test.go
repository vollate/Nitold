package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nitold/internal/media"
	"nitold/internal/media/render"
)

// The disk store is codec-independent; return stable, distinguishable bytes.
type echo struct{ calls atomic.Int32 }

func (e *echo) Render(ctx context.Context, b []byte, _ string, _ media.RenderSpec) ([]byte, int, int, string, error) {
	e.calls.Add(1)
	return b, 3, 2, "image/png", ctx.Err()
}

func store(t *testing.T, dir string, quota int64) *Store {
	t.Helper()
	s, err := NewStore(dir, quota, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConcurrentFillAndAtomicPublication(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir, 32<<20)
	spec := media.RenderSpec{PageNo: 1}
	data := bytes.Repeat([]byte("abcd"), 1<<20)
	path := filepath.Join(dir, "blobs", fmt.Sprintf("%x.png", sha256.Sum256(data)))
	var loads atomic.Int32
	render := new(echo)
	entered, release := make(chan struct{}), make(chan struct{})
	load := func(context.Context) ([]byte, string, error) {
		if loads.Add(1) == 1 {
			close(entered)
		}
		<-release
		return data, "image/png", nil
	}
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := s.GetOrRender(context.Background(), spec, load, render)
			if err != nil || a.BlobPath != path || a.Bytes != int64(len(data)) {
				t.Errorf("bad fill: %+v, %v", a, err)
			}
		}()
	}
	<-entered
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := os.Stat(path)
		if err == nil {
			if st.Size() != int64(len(data)) {
				t.Fatal("partially written blob visible")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Microsecond * 50)
	}
	wg.Wait()
	if loads.Load() != 1 || render.calls.Load() != 1 {
		t.Fatal("not singleflight", loads.Load(), render.calls.Load())
	}
	if es, err := os.ReadDir(filepath.Join(dir, "tmp")); err != nil || len(es) != 0 {
		t.Fatalf("unexpected staging files %v, %v", es, err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatal("blob mismatch", err)
	}
	recipePath := filepath.Join(dir, "recipes", media.RecipeHash(spec)+".json")
	// Recover the parsed record and its initial LRU timestamp on restart.
	old := time.Unix(100, 0)
	if err := os.Chtimes(recipePath, old, old); err != nil {
		t.Fatal(err)
	}
	s = store(t, dir, 32<<20)
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := s.GetOrRender(context.Background(), spec, nil, nil)
			if err != nil || a.BlobPath != path || a.Bytes != int64(len(data)) || a.Width != 3 || a.Height != 2 || a.MIME != "image/png" {
				t.Errorf("bad recovered hit: %+v, %v", a, err)
			}
		}()
	}
	wg.Wait()
	st, err := os.Stat(recipePath)
	if err != nil || !st.ModTime().Equal(old) {
		t.Fatalf("hits modified recipe: %v, %v", st, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetOrRender(context.Background(), spec, load, render); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatal("rebuilt blob mismatch", err)
	}
	if loads.Load() != 2 || render.calls.Load() != 2 {
		t.Fatal("missing blob wasn't rebuilt")
	}
}

func TestQuotaLRU(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir, 4000)
	r := new(echo)
	put := func(i int) media.RenderedArtifact {
		a, err := s.GetOrRender(context.Background(), media.RenderSpec{PageNo: i}, func(context.Context) ([]byte, string, error) {
			return bytes.Repeat([]byte{byte(i)}, 800), "image/png", nil
		}, r)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := put(1), put(2)
	put(3)
	put(1)
	put(4)
	if r.calls.Load() != 4 {
		t.Fatal("recent recipe was not a hit")
	}
	if s.used > 3000 {
		t.Fatal("didn't trim to 75%", s.used)
	}
	if _, err := os.Stat(a.BlobPath); err != nil {
		t.Fatal("recently accessed blob evicted", err)
	}
	if _, err := os.Stat(b.BlobPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("oldest blob not evicted", err)
	}
	reopened := store(t, dir, 4000)
	if reopened.used != s.used {
		t.Fatal("disk usage differs after reopen")
	}
}

func TestSharedBlob(t *testing.T) {
	s := store(t, t.TempDir(), 10000)
	r := new(echo)
	for i := range 2 {
		_, err := s.GetOrRender(context.Background(), media.RenderSpec{PageNo: i + 1}, func(context.Context) ([]byte, string, error) { return []byte("shared"), "image/png", nil }, r)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(s.blobs) != 1 || len(s.recipes) != 2 {
		t.Fatal("blob not shared")
	}
	for _, rec := range s.recipes {
		if err := s.dropRecipe(rec); err != nil {
			t.Fatal(err)
		}
		break
	}
	if len(s.blobs) != 1 {
		t.Fatal("eviction removed referenced blob")
	}
}

func TestRecoveryRefusesLinkedDirectory(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	marker := filepath.Join(other, "write-1")
	if err := os.WriteFile(marker, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "tmp")); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(dir, 1<<20, "test", nil); err == nil {
		t.Fatal("accepted symlinked staging directory")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenance(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	const quota = 1 << 20
	s := store(t, dir, quota)
	thumb := media.RenderSpec{PageNo: 1, Preset: media.PresetThumb}
	legacy := thumb
	legacy.PageNo++
	desktop := media.RenderSpec{PageNo: 1, Preset: media.PresetDesktop}
	put := func(spec media.RenderSpec, b string) {
		t.Helper()
		_, err := s.GetOrRender(ctx, spec, func(context.Context) ([]byte, string, error) { return []byte(b), "image/png", nil }, new(echo))
		if err != nil {
			t.Fatal(err)
		}
	}
	put(thumb, "shared")
	put(legacy, "old")
	put(desktop, "shared")
	// Simulate a pre-upgrade recipe, then recover the real on-disk index.
	path := s.path("recipes", media.RecipeHash(legacy)+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte(`,"preset":"thumb"`), nil, 1)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s = store(t, dir, quota)
	initial := s.Stats()
	if initial.QuotaBytes != quota || initial.RecipeCount != 3 || initial.BlobCount != 2 || initial.ThumbRecipeCount != 1 || initial.UsedBytes <= 0 || !s.Has(legacy) || !s.Has(thumb) {
		t.Fatal(initial)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.DeleteSpecs(canceled, []media.RenderSpec{desktop}); !errors.Is(err, context.Canceled) || !s.Has(desktop) {
		t.Fatal(err)
	}
	v, err := s.DeleteSpecs(ctx, []media.RenderSpec{thumb, thumb, {PageNo: 99}})
	if err != nil || v.RemovedRecipes != 1 || v.RemovedBlobs != 0 || v.FreedBytes <= 0 || v.FreedBytes != initial.UsedBytes-s.Stats().UsedBytes || s.Has(thumb) || !s.Has(desktop) {
		t.Fatal(v, err)
	}
	put(thumb, "shared")
	before := s.Stats()
	v, err = s.Clear(ctx, "thumb", []media.RenderSpec{legacy})
	if err != nil || v.RemovedRecipes != 2 || v.RemovedBlobs != 1 || v.FreedBytes != before.UsedBytes-s.Stats().UsedBytes || s.Has(thumb) || s.Has(legacy) || !s.Has(desktop) {
		t.Fatal(v, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path("blobs", "unmanaged"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	before = s.Stats()
	v, err = s.Clear(ctx, "", nil)
	if err != nil || v != (ClearStats{1, 1, before.UsedBytes}) || s.Has(desktop) || store(t, dir, quota).Stats() != (Stats{QuotaBytes: quota}) {
		t.Fatal(v, err)
	}
	if _, err := os.Stat(s.path("blobs", "unmanaged")); err != nil {
		t.Fatal(err)
	}
	v, err = s.Clear(ctx, "", nil)
	if err != nil || v != (ClearStats{}) {
		t.Fatal(v, err)
	}
}

func TestTileRecipes(t *testing.T) {
	s := store(t, t.TempDir(), 1<<20)
	ctx := context.Background()
	im := image.NewGray(image.Rect(0, 0, 8, 8))
	im.Pix[4*im.Stride] = 255
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	load := func(context.Context) ([]byte, string, error) { return b.Bytes(), "image/png", nil }
	var prev string
	for _, y := range []int{0, 4} {
		spec := media.RenderSpec{PageNo: 1, Format: "png", CropY: y, CropW: 8, CropH: 4}
		a, err := s.GetOrRender(ctx, spec, load, render.PureGo{})
		if err != nil {
			t.Fatal(err)
		}
		if a.Width != 8 || a.Height != 4 || a.SHA256 == prev {
			t.Fatal(a)
		}
		prev = a.SHA256
		hit, err := s.GetOrRender(ctx, spec, nil, nil)
		if err != nil || hit != a {
			t.Fatal(hit, err)
		}
	}
}
