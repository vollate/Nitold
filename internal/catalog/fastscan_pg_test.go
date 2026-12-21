package catalog_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media"
	"nitold/internal/media/source"
)

type failedProbe struct {
	t     *testing.T
	calls int
}

func (f *failedProbe) ProbeDimensions(ctx context.Context, _ *os.Root, _ string, _ media.Format, _ []media.PageInfo) ([]media.PageDimension, error) {
	f.calls++
	if end, ok := ctx.Deadline(); !ok || time.Until(end) > 3*time.Second {
		f.t.Fatal("unbounded probe")
	}
	return nil, context.DeadlineExceeded
}

func TestWatcherPublishesNestedImports(t *testing.T) {
	pool := jobstest.Pool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var lib uuid.UUID
	must(pool.QueryRow(ctx, `insert into qi.libraries(name) values('books') returning id`).Scan(&lib))
	root := t.TempDir()
	var pngData, archive bytes.Buffer
	must(png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 1, 1))))
	z := zip.NewWriter(&archive)
	member, err := z.Create("page.png")
	must(err)
	_, err = member.Write(pngData.Bytes())
	must(err)
	must(z.Close())
	must(os.WriteFile(filepath.Join(root, "offline.cbz"), archive.Bytes(), 0600))
	sc := catalog.NewScanner(pool, source.Opener{}, root)
	created := make(chan uuid.UUID, 8)
	sc.OnArchivesCreated = func(_ context.Context, got uuid.UUID, ids []uuid.UUID) {
		if got != lib {
			t.Errorf("wrong library %s", got)
		}
		for _, id := range ids {
			created <- id
		}
	}
	watch := catalog.NewWatcher(sc, 50*time.Millisecond, time.Hour)
	done := make(chan error, 1)
	go func() { done <- watch.Run(ctx) }()
	defer func() { cancel(); must(<-done) }()
	expect := func(key string) {
		t.Helper()
		select {
		case id := <-created:
			var got string
			must(pool.QueryRow(ctx, `select object_key from qi.archive_locations where archive_id=$1 and available`, id).Scan(&got))
			if got != key {
				t.Fatalf("got %q want %q", got, key)
			}
		case <-ctx.Done():
			t.Fatal("missing import", key)
		}
	}
	expect("offline.cbz")
	stage := filepath.Join(root, "copy.tmp")
	must(os.MkdirAll(filepath.Join(stage, "gallery"), 0700))
	must(os.WriteFile(filepath.Join(stage, "gallery", "01.png"), pngData.Bytes(), 0600))
	must(os.Rename(stage, filepath.Join(root, "books")))
	expect("books/gallery")
	file := filepath.Join(root, "books", "new.cbz")
	must(os.WriteFile(file+".part", archive.Bytes(), 0600))
	must(os.Rename(file+".part", file))
	expect("books/new.cbz")
	r, err := sc.ScanLibrary(ctx, lib)
	must(err)
	if r.Skipped != 3 || len(created) != 0 {
		t.Fatal(r, len(created))
	}
}

func TestFastManifestAndLazyDimensions(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var lib, reader uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO qi.libraries(name,root_path) VALUES('comics','main') RETURNING id`).Scan(&lib))
	must(pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name) VALUES('read','R') RETURNING id`).Scan(&reader))
	_, err := pool.Exec(ctx, `INSERT INTO qi.library_grants(library_id,user_id) VALUES($1,$2)`, lib, reader)
	must(err)
	dir := t.TempDir()
	must(os.Mkdir(filepath.Join(dir, "main"), 0700))
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create(`.\` + "\x95\x5c" + `\p1.jfif`) // legacy name with a multibyte 0x5c trail and Windows separators
	must(err)
	must(png.Encode(w, image.NewGray(image.Rect(0, 0, 1, 20000))))
	must(z.Close())
	must(os.WriteFile(filepath.Join(dir, "main", "test.rar"), b.Bytes(), 0600))
	o := source.Opener{}
	s := catalog.NewScanner(pool, o, dir)
	rep, err := s.ScanLibrary(ctx, lib)
	must(err)
	if rep.Created != 1 {
		t.Fatalf("scan: %+v", rep)
	}
	var id uuid.UUID
	var empty bool
	var prefix, mode string
	var key string
	must(pool.QueryRow(ctx, `SELECT source_member_key FROM qi.archive_pages`).Scan(&key))
	if key != "%95%5C/p1.jfif" {
		t.Fatalf("noncanonical stored ZIP key %q", key)
	}
	must(pool.QueryRow(ctx, `SELECT r.archive_id, r.format='zip' AND p.width=0 AND p.height=0 AND p.content_sha256 IS NULL,r.source_fingerprint->>'prefix_sha1',r.source_fingerprint->>'hash_mode' FROM qi.archive_revisions r JOIN qi.archive_pages p ON p.revision_id=r.id`).Scan(&id, &empty, &prefix, &mode))
	if !empty || prefix != fmt.Sprintf("%x", sha1.Sum(b.Bytes())) || mode != "prefix512k" {
		t.Fatal(empty, prefix, mode)
	}
	for _, set := range []string{"width=1", "width=1,height=1,source_bytes=100000", "width=1,height=1,source_member_key='other'", "width=1,height=1,source_member_index=NULL", "width=1,height=1,content_sha256=decode(repeat('00',32),'hex')", `width=1,height=1,locator='{"bad":true}'`, "page_no=2,width=1,height=1", "media_type='image/gif'"} {
		if _, err := pool.Exec(ctx, `UPDATE qi.archive_pages SET `+set); err == nil {
			t.Errorf("allowed immutable update %s", set)
		}
	}
	loader := authz.NewLoader(pool)
	policy, err := loader.Load(ctx, reader)
	must(err)
	service := catalog.NewService(pool, loader, auth.ErrForbidden)
	failed := &failedProbe{t: t}
	service.SetDimensionProber(failed, dir)
	detail, err := service.GetArchive(ctx, reader, policy, id)
	must(err)
	if failed.calls != 1 || detail.Pages[0].Width != 0 {
		t.Fatal(detail.Pages, failed.calls)
	}
	service.SetDimensionProber(o, dir)
	detail, err = service.GetArchive(ctx, reader, policy, id)
	must(err)
	p := detail.Pages[0]
	if p.Width != 1 || p.Height != 20000 || p.MediaType != "image/png" || len(media.ComputeTiles(p.Width, p.Height)) == 0 {
		t.Fatal(p)
	}
	service.SetDimensionProber(failed, dir)
	detail, err = service.GetArchive(ctx, reader, policy, id)
	must(err)
	if failed.calls != 1 || detail.Pages[0].Height != 20000 {
		t.Fatal("not persisted")
	}
	if _, err := pool.Exec(ctx, `UPDATE qi.archive_pages SET height=100`); err == nil {
		t.Fatal("re-probe on ready revision allowed")
	}
	rep, err = s.ScanLibrary(ctx, lib)
	must(err)
	if rep.Skipped != 1 {
		t.Fatal(rep)
	}
	// A file with a new mtime can have different bytes beyond the fingerprint.
	// Don't publish the new stat under an old revision/cache key.
	path := filepath.Join(dir, "main", "test.rar")
	st, err := os.Stat(path)
	must(err)
	later := st.ModTime().Add(time.Minute)
	must(os.Chtimes(path, later, later))
	rep, err = s.ScanLibrary(ctx, lib)
	must(err)
	if rep.Updated != 1 {
		t.Fatal(rep)
	}
	var active uuid.UUID
	must(pool.QueryRow(ctx, `SELECT active_revision_id FROM qi.archives WHERE id=$1`, id).Scan(&active))
	if active == detail.ActiveRevisionID {
		t.Fatal("reused prefix-only revision after mtime changed")
	}
}
