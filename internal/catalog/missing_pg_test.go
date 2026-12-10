package catalog_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/storage/pg"
)

func TestMissingPathIsLiteral(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	var lib uuid.UUID
	if err := pool.QueryRow(ctx, `insert into qi.libraries(name) values('shelf') returning id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	sc := catalog.NewScanner(pool, new(scanFixture), base)
	for _, dir := range []string{"s_%", "sAB"} {
		if err := os.Mkdir(filepath.Join(base, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, dir, "a.zip"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := sc.ScanLibrary(ctx, lib)
	if err != nil || report.Created != 2 {
		t.Fatal(report, err)
	}
	if err = os.RemoveAll(filepath.Join(base, "s_%")); err != nil {
		t.Fatal(err)
	}
	if err = sc.MarkPathMissing(ctx, lib, "s_%"); err != nil {
		t.Fatal(err)
	}
	var only string
	if err = pool.QueryRow(ctx, `select object_key from qi.archive_locations where available`).Scan(&only); err != nil || only != "sAB/a.zip" {
		t.Fatal(only, err)
	}
	var n int
	if err = pool.QueryRow(ctx, `select count(*) from qi.archives where status='missing'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestMissingLifecycle(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	dir := filepath.Join(base, "library")
	must(os.Mkdir(dir, 0700))
	var lib uuid.UUID
	must(pool.QueryRow(ctx, `insert into qi.libraries(name,root_path) values('Library','library') returning id`).Scan(&lib))
	sc := catalog.NewScanner(pool, new(scanFixture), base)
	var id uuid.UUID
	var hooks, invalidations int
	sc.OnArchivesCreated = func(_ context.Context, l uuid.UUID, ids []uuid.UUID) {
		hooks++
		if l != lib || len(ids) != 1 {
			t.Fatal(l, ids)
		}
		id = ids[0]
	}
	sc.AfterPublish = func() { invalidations++ }
	scan := func() {
		t.Helper()
		r, err := sc.ScanLibrary(ctx, lib)
		must(err)
		if r.Failed > 0 {
			t.Fatal(r)
		}
	}
	check := func(status string, revs int) {
		t.Helper()
		var got string
		var n int
		must(pool.QueryRow(ctx, `select a.status,count(r.id) from qi.archives a join qi.archive_revisions r on r.archive_id=a.id where a.id=$1 group by a.id`, id).Scan(&got, &n))
		if got != status || n != revs || hooks != 1 {
			t.Fatal(got, n, hooks)
		}
	}
	file := filepath.Join(dir, "a.zip")
	must(os.WriteFile(file, []byte("a"), 0600))
	scan()
	scan()
	check("ready", 1)
	var reader uuid.UUID
	must(pool.QueryRow(ctx, `insert into qi.users(login_key,display_name) values('reader','Reader') returning id`).Scan(&reader))
	must(pg.WithUserTx(ctx, pool, reader, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `insert into qi.user_bookmarks(user_id,archive_id,revision_id,page_no) select $1,id,active_revision_id,1 from qi.archives where id=$2`, reader, id)
		return e
	}))
	bookmarks := func(want int) {
		var n int
		must(pg.WithUserReadTx(ctx, pool, reader, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `select count(*) from qi.user_bookmarks where archive_id=$1`, id).Scan(&n)
		}))
		if n != want {
			t.Fatal("bookmarks", n)
		}
	}
	if err := sc.MarkPathMissing(ctx, lib, "../library"); err == nil {
		t.Fatal("accepted traversal")
	}
	must(sc.MarkPathMissing(ctx, lib, "a.zip"))
	check("ready", 1)
	// The library is offline, not empty. Neither entry point may hide anything.
	must(os.Rename(dir, dir+".offline"))
	if _, err := sc.ScanLibrary(ctx, lib); err == nil {
		t.Fatal("missing root")
	}
	if err := sc.MarkPathMissing(ctx, lib, "a.zip"); err == nil {
		t.Fatal("missing root")
	}
	check("ready", 1)
	must(os.Rename(dir+".offline", dir))
	must(os.Remove(file))
	scan()
	check("missing", 1)
	must(os.WriteFile(file, []byte("a"), 0600))
	must(sc.IngestPath(ctx, lib, "a.zip"))
	check("ready", 1)
	must(os.Remove(file))
	must(sc.MarkPathMissing(ctx, lib, "a.zip"))
	check("missing", 1)
	must(os.WriteFile(file, []byte("abc"), 0600))
	scan()
	check("ready", 2)
	must(os.Rename(file, filepath.Join(dir, "moved.zip")))
	must(sc.MarkPathMissing(ctx, lib, "a.zip"))
	must(sc.IngestPath(ctx, lib, "moved.zip"))
	check("ready", 2)
	if invalidations != 7 {
		t.Fatal("invalidations", invalidations)
	}
	var n int
	remove := func() error {
		return pool.QueryRow(ctx, `select qi.delete_missing_archives($1::uuid[])`, []uuid.UUID{id, id}).Scan(&n)
	}
	must(remove())
	if n != 0 {
		t.Fatal(n)
	}
	// No intervening remove notification: both sides of a move in one scan.
	must(os.Rename(filepath.Join(dir, "moved.zip"), filepath.Join(dir, "again.zip")))
	scan()
	check("ready", 2)
	bookmarks(1)
	must(os.Remove(filepath.Join(dir, "again.zip")))
	scan()
	check("missing", 2)
	_, err := pool.Exec(ctx, `insert into qi.jobs(kind,archive_id,library_id,status,lease_owner,lease_until) values('test',$1,$2,'running',$3,now()+interval '1 minute')`, id, lib, uuid.New())
	must(err)
	err = remove()
	var db *pgconn.PgError
	if !errors.As(err, &db) || db.Code != "55006" {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `delete from qi.jobs where archive_id=$1`, id)
	must(err)
	// The custom setting alone is never authorization to delete published pages.
	_, err = pool.Exec(ctx, `select set_config('qi.deleting_missing_archives','on',true);delete from qi.archive_pages`)
	if err == nil {
		t.Fatal("forged delete scope")
	}
	must(remove())
	if n != 1 {
		t.Fatal(n)
	}
	bookmarks(0)
	must(remove())
	if n != 0 {
		t.Fatal(n)
	}
}
