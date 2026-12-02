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

	"quic-image/internal/auth"
	"quic-image/internal/authz"
	"quic-image/internal/catalog"
	"quic-image/internal/jobs/jobstest"
	"quic-image/internal/media"
	"quic-image/internal/media/source"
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
	w, err := z.Create("p1.jpg")
	must(err)
	must(png.Encode(w, image.NewGray(image.Rect(0, 0, 1, 20000))))
	must(z.Close())
	must(os.WriteFile(filepath.Join(dir, "main", "test.zip"), b.Bytes(), 0600))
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
	must(pool.QueryRow(ctx, `SELECT r.archive_id, p.width=0 AND p.height=0 AND p.content_sha256 IS NULL,r.source_fingerprint->>'prefix_sha1',r.source_fingerprint->>'hash_mode' FROM qi.archive_revisions r JOIN qi.archive_pages p ON p.revision_id=r.id`).Scan(&id, &empty, &prefix, &mode))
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
}
