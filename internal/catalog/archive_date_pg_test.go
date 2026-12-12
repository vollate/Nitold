package catalog_test

import (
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
	"nitold/internal/media/source"
)

func TestArchiveDate(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, sql, args...); must(err) }
	var lib, admin uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO qi.libraries(name) VALUES('test') RETURNING id`).Scan(&lib))
	must(pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name,role) VALUES('boss','Boss','admin') RETURNING id`).Scan(&admin))
	loader := authz.NewLoader(pool)
	p, err := loader.Load(ctx, admin)
	must(err)
	service := catalog.NewService(pool, loader, auth.ErrForbidden)
	dir := t.TempDir()
	sc := catalog.NewScanner(pool, new(scanFixture), dir)
	scan := func(s *catalog.Scanner, created int) {
		t.Helper()
		rep, err := s.ScanLibrary(ctx, lib)
		must(err)
		if rep.Created != created || rep.Failed != 0 {
			t.Fatal(rep)
		}
	}
	mtime := time.Unix(1500000000, 123456000)
	file := filepath.Join(dir, "a.zip")
	must(os.WriteFile(file, []byte("abc"), 0600))
	must(os.Chtimes(file, mtime, mtime))
	scan(sc, 1)
	var id uuid.UUID
	must(pool.QueryRow(ctx, `SELECT id FROM qi.archives`).Scan(&id))
	checkDate := func(want time.Time, untag bool) {
		t.Helper()
		d, err := service.GetArchive(ctx, admin, p, id)
		must(err)
		for _, l := range d.Labels {
			if l.IsSystem || l.NormalizedKey == ":untag" {
				t.Fatalf("internal label exposed: %+v", l)
			}
		}
		var gate bool
		must(pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id
 WHERE al.archive_id=$1 AND l.normalized_key=':untag' AND l.is_system)`, id).Scan(&gate))
		if !d.CreatedAt.Equal(want) || d.IsUntagged != untag || gate != untag {
			t.Fatalf("created=%v is_untagged=%v gate=%v labels=%v, want %v untag=%v", d.CreatedAt, d.IsUntagged, gate, d.Labels, want, untag)
		}
	}
	patch := func(add, remove []string) {
		t.Helper()
		must(service.UpdateArchive(ctx, admin, p, id, catalog.UpdateArchiveInput{AddLabels: add, RemoveLabels: remove}))
	}
	checkDate(mtime, true)
	mtime = mtime.Add(time.Minute)
	must(os.Chtimes(file, mtime, mtime))
	exec(`UPDATE qi.libraries SET auto_timestamp_new_archives=true`)
	scan(sc, 0)
	checkDate(mtime, true) // enabling the option is not retroactive
	patch([]string{"timestamp:-1", "timestamp:0", "timestamp:nan", "timestamp:99999999999999999999999"}, nil)
	checkDate(mtime, true)
	patch([]string{"date_added:9", "timestamp:1700000000123"}, nil)
	checkDate(time.UnixMilli(1700000000123), true)
	patch([]string{"artist:test"}, nil)
	checkDate(time.UnixMilli(1700000000123), false)
	patch([]string{"timestamp:17"}, nil)
	checkDate(time.Unix(17, 0), false)
	patch(nil, []string{"timestamp:17", "timestamp:1700000000123", "artist:test"})
	checkDate(time.Unix(9, 0), true)
	patch(nil, []string{"date_added:9"})
	checkDate(mtime, true)
	exec(`UPDATE qi.archive_locations SET source_mtime_ns=NULL`)
	checkDate(mtime, true)

	must(os.WriteFile(filepath.Join(dir, "b.zip"), []byte("def"), 0600))
	start := time.Now().Unix()
	scan(sc, 1)
	must(pool.QueryRow(ctx, `SELECT id FROM qi.archives WHERE title='b'`).Scan(&id))
	d, err := service.GetArchive(ctx, admin, p, id)
	must(err)
	tag := fmt.Sprintf("date_added:%d", d.CreatedAt.Unix())
	if d.CreatedAt.Unix() < start || d.CreatedAt.Unix() > time.Now().Unix() || len(d.Labels) != 1 || d.Labels[0].NormalizedKey != tag {
		t.Fatal(d.CreatedAt, d.Labels)
	}
	checkDate(time.Unix(d.CreatedAt.Unix(), 0), true)
	patch(nil, []string{tag})
	scan(sc, 0) // even an explicitly removed stamp stays removed
	d, err = service.GetArchive(ctx, admin, p, id)
	must(err)
	if len(d.Labels) != 0 || !d.IsUntagged {
		t.Fatal(d.Labels, d.IsUntagged)
	}

	// Real folder discovery uses the latest image mtime, not the scan time.
	exec(`UPDATE qi.libraries SET auto_timestamp_new_archives=false`)
	folderRoot := t.TempDir()
	path := filepath.Join(folderRoot, "page.png")
	img, err := os.Create(path)
	must(err)
	must(png.Encode(img, image.NewGray(image.Rect(0, 0, 2, 2))))
	must(img.Close())
	must(os.Chtimes(path, mtime, mtime))
	folder := catalog.NewScanner(pool, source.Opener{}, folderRoot)
	scan(folder, 1)
	must(pool.QueryRow(ctx, `SELECT archive_id FROM qi.archive_locations WHERE object_key='.'`).Scan(&id))
	checkDate(mtime, true)
	mtime = mtime.Add(time.Hour)
	must(os.Chtimes(path, mtime, mtime))
	scan(folder, 0)
	checkDate(mtime, true)
}
