package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media"
	mc "nitold/internal/media/cache"
	"nitold/internal/media/render"
	"nitold/internal/media/source"
)

func TestCoversGenerate(t *testing.T) {
	pool := jobstest.Pool(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	opener := source.Opener{}
	scanner := catalog.NewScanner(pool, opener, root)
	var pic bytes.Buffer
	check(png.Encode(&pic, image.NewGray(image.Rect(0, 0, 4, 6))))
	lib := func(name string) (uuid.UUID, uuid.UUID) {
		t.Helper()
		check(os.Mkdir(filepath.Join(root, name), 0700))
		check(os.WriteFile(filepath.Join(root, name, "p.png"), pic.Bytes(), 0600))
		var id, rev uuid.UUID
		check(pool.QueryRow(ctx, `INSERT INTO qi.libraries(name,root_path) VALUES($1,$1) RETURNING id`, name).Scan(&id))
		rep, err := scanner.ScanLibrary(ctx, id)
		check(err)
		if rep.Created != 1 {
			t.Fatalf("%+v", rep)
		}
		check(pool.QueryRow(ctx, `SELECT active_revision_id FROM qi.archives WHERE library_id=$1`, id).Scan(&rev))
		return id, rev
	}
	first, rev := lib("first")
	_, other := lib("other")
	s := NewStore(pool, nil)
	r := NewRunner(s, 1)
	art, err := mc.NewStore(t.TempDir(), 1<<20, "test", nil)
	check(err)
	r.RegisterCoversGenerate(root, opener, art, render.PureGo{})
	run := func(library *uuid.UUID, force bool, generated, skipped, failed int) {
		t.Helper()
		j, _, err := s.Enqueue(ctx, EnqueueInput{Kind: KindCoversGenerate, LibraryID: library, Payload: map[string]any{"force": force}})
		check(err)
		owned, err := s.Claim(ctx, uuid.New(), time.Minute)
		check(err)
		r.execute(ctx, *owned)
		j, err = s.Get(ctx, j.ID)
		check(err)
		var report coverReport
		check(json.Unmarshal(j.Result, &report))
		if j.Status != "succeeded" || report.Total != generated+skipped+failed || report.Generated != generated || report.Skipped != skipped || report.Failed != failed || len(report.Errors) != failed {
			t.Fatal(j.Status, report)
		}
		evs, err := s.ListEventsAfter(ctx, j.ID, 0, 10)
		check(err)
		if len(evs) < 2 || evs[0].EventType != "covers.progress" || evs[len(evs)-1].EventType != "covers.completed" {
			t.Fatal(evs)
		}
	}
	run(&first, false, 1, 0, 0)
	specs := media.CoverSpecs(rev, 1)
	if !art.Has(specs[0]) || art.Has(media.CoverSpecs(other, 1)[0]) {
		t.Fatal("library filter")
	}
	run(&first, false, 0, 1, 0)
	// A different cover format is not a hit for JPEG, but force removes it too.
	_, err = art.GetOrRender(ctx, specs[2], func(context.Context) ([]byte, string, error) { return pic.Bytes(), "image/png", nil }, render.PureGo{})
	check(err)
	run(&first, true, 1, 0, 0)
	if art.Has(specs[2]) {
		t.Fatal("force kept PNG")
	}
	check(os.Remove(filepath.Join(root, "first", "p.png")))
	run(nil, true, 1, 0, 1)
	if art.Has(specs[0]) || !art.Has(media.CoverSpecs(other, 1)[0]) {
		t.Fatal("failed archive affected remaining work")
	}
}
