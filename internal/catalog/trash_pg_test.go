package catalog_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/migrations"
)

func TestTrashMigrationRollback(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	// Only the offline migration connection uses the private cluster owner.
	cfg := pool.Config().ConnConfig.Copy()
	cfg.User = "postgres"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	m, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO qi.libraries(name) VALUES('books');
 INSERT INTO qi.archives(library_id,title,title_sort,status,trashed_at) SELECT id,'story','story','trashed',now() FROM qi.libraries`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.DownTo(ctx, 14); err != nil {
		t.Fatal(err)
	}
	var intact bool
	if err := pool.QueryRow(ctx, `SELECT status='missing' AND to_regprocedure('qi.purge_trashed_archives(uuid[])') IS NULL FROM qi.archives`).Scan(&intact); err != nil || !intact {
		t.Fatal(intact, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT qi.delete_library(id) FROM qi.libraries`).Scan(&intact); err != nil || !intact {
		t.Fatal(intact, err)
	}
}

func TestTrashLifecycle(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); must(err) }
	base := t.TempDir()
	dir := filepath.Join(base, "books")
	must(os.Mkdir(dir, 0700))
	file := filepath.Join(dir, "story.zip")
	write := func(content string) { t.Helper(); must(os.WriteFile(file, []byte(content), 0600)) }
	write("abc")
	lib, actor := uuid.New(), uuid.New()
	exec(`INSERT INTO qi.users(id,login_key,display_name,role) VALUES($1,'admin','Admin','admin')`, actor)
	exec(`INSERT INTO qi.libraries(id,name,root_path) VALUES($1,'Books','books')`, lib)
	loader := authz.NewLoader(pool)
	p, err := loader.Load(ctx, actor)
	must(err)
	svc := catalog.NewService(pool, loader, auth.ErrForbidden)
	svc.SetLibraryRoot(base)
	fixture := new(scanFixture)
	sc := catalog.NewScanner(pool, fixture, base)
	scan := func() {
		t.Helper()
		report, err := sc.ScanLibrary(ctx, lib)
		must(err)
		if report.Failed != 0 {
			t.Fatal(report)
		}
	}
	scan()
	var id uuid.UUID
	must(pool.QueryRow(ctx, `SELECT id FROM qi.archives`).Scan(&id))
	ids := []uuid.UUID{id}
	status := func(want string) {
		t.Helper()
		var got string
		var trashedBy *uuid.UUID
		must(pool.QueryRow(ctx, `SELECT status,trashed_by FROM qi.archives WHERE id=$1`, id).Scan(&got, &trashedBy))
		if got != want || (got == "trashed" && (trashedBy == nil || *trashedBy != actor)) || (got != "trashed" && trashedBy != nil) {
			t.Fatal(got, trashedBy)
		}
	}
	job := func() {
		exec(`INSERT INTO qi.jobs(kind,archive_id,library_id,status,lease_owner,lease_until) VALUES('test',$1,$2,'running',gen_random_uuid(),now()+interval '1 minute')`, id, lib)
	}
	job()
	if _, err = svc.TrashArchives(ctx, actor, p, ids); !errors.Is(err, catalog.ErrArchiveBusy) {
		t.Fatal(err)
	}
	status("ready")
	exec(`DELETE FROM qi.jobs`)
	trash := func() {
		t.Helper()
		if n, err := svc.TrashArchives(ctx, actor, p, ids); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		status("trashed")
	}
	trash()
	if data, err := os.ReadFile(file); err != nil || string(data) != "abc" {
		t.Fatal(data, err)
	}
	if _, err := svc.GetArchive(ctx, actor, p, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := svc.TrashArchives(ctx, actor, p, ids); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	items, total, err := svc.ListTrashedArchives(ctx, p, &lib, ".ZIP", 10, 0, time.Hour)
	must(err)
	if total != 1 || len(items) != 1 || items[0].LastPath != "story.zip" || items[0].LibraryName != "Books" || items[0].PageCount != 3 || items[0].ExpiresAt == nil || items[0].ExpiresAt.Sub(items[0].TrashedAt) != time.Hour {
		t.Fatal(items, total)
	}
	opens := fixture.opens.Load()
	write("changed")
	scan()
	must(sc.IngestPath(ctx, lib, "story.zip"))
	if fixture.opens.Load() != opens {
		t.Fatal("reopened trashed source")
	}
	status("trashed")
	if n, err := svc.RestoreTrashedArchives(ctx, actor, p, ids); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	status("ready")
	// Enter the bin after initial lookup but before scanner publication.
	fixture.onOpen = func(ctx context.Context, _ string) error {
		_, err := svc.TrashArchives(ctx, actor, p, ids)
		return err
	}
	scan()
	fixture.onOpen = nil
	status("trashed")
	must(os.Remove(file))
	must(sc.MarkPathMissing(ctx, lib, "story.zip"))
	scan()
	status("trashed")
	if n, err := svc.RestoreTrashedArchives(ctx, actor, p, ids); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	status("missing")
	write("abc")
	scan()
	status("ready")
	trash()
	job()
	if _, err := svc.PurgeTrashedArchives(ctx, actor, p, ids); !errors.Is(err, catalog.ErrArchiveBusy) {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `SELECT qi.purge_trashed_archives($1::uuid[])`, ids)
	var db *pgconn.PgError
	if !errors.As(err, &db) || db.Code != "55006" {
		t.Fatal(err)
	}
	exec(`DELETE FROM qi.jobs`)
	if _, err := pool.Exec(ctx, `SELECT set_config('qi.purging_trashed_archives','on',true); DELETE FROM qi.archive_pages`); err == nil {
		t.Fatal("forged purge scope")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	must(os.Chmod(dir, 0500))
	_, err = svc.PurgeTrashedArchives(ctx, actor, p, ids)
	must(os.Chmod(dir, 0700))
	if !errors.Is(err, catalog.ErrTrashStorageReadOnly) {
		t.Fatal(err)
	}
	status("trashed")
	// The same source can be indexed in a second, overlapping library.
	other := uuid.New()
	exec(`INSERT INTO qi.libraries(id,name) VALUES($1,'Other')`, other)
	exec(`INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,'other','other')`, other)
	exec(`INSERT INTO qi.archive_locations(library_id,archive_id,storage_root,object_key) SELECT library_id,id,'','books/story.zip' FROM qi.archives WHERE library_id=$1`, other)
	if _, err := svc.PurgeTrashedArchives(ctx, actor, p, ids); !errors.Is(err, catalog.ErrTrashDeleteFailed) {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	exec(`SELECT qi.delete_library($1)`, other)
	if n, err := svc.PurgeTrashedArchives(ctx, actor, p, ids); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	scan()
	var count int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM qi.archives`).Scan(&count))
	if count != 0 {
		t.Fatal("resurrected archive")
	}
	must(pool.QueryRow(ctx, `SELECT count(*) FROM qi.audit_events WHERE actor_user_id=$1 AND library_id=$2 AND object_id=$3 AND action IN ('archive.trash','archive.restore','archive.purge')`, actor, lib, id.String()).Scan(&count))
	if count != 6 {
		t.Fatal("audit count", count)
	}
}

func TestTrashExpiryAndDeleteLibrary(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); must(err) }
	root := t.TempDir()
	lib := uuid.New()
	exec(`INSERT INTO qi.libraries(id,name) VALUES($1,'Books')`, lib)
	svc := catalog.NewService(pool, authz.NewLoader(pool), auth.ErrForbidden)
	svc.SetLibraryRoot(root)
	insert := func(key string, age int) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO qi.archives(id,library_id,title,title_sort,status,trashed_at) VALUES($1,$2,$3,$3,'trashed',now()-$4::int*interval '1 day')`, id, lib, key, age)
		exec(`INSERT INTO qi.archive_locations(archive_id,library_id,storage_root,object_key) VALUES($1,$2,'',$3)`, id, lib, key)
		return id
	}
	insert(".", 40) // never delete the library itself
	busy := insert("busy", 39)
	exec(`INSERT INTO qi.jobs(kind,archive_id,library_id,status,lease_owner,lease_until) VALUES('test',$1,$2,'running',gen_random_uuid(),now()+interval '1 minute')`, busy, lib)
	insert("folder", 38)
	insert("folder/keep", 1) // a separate archive inside the purged directory
	must(os.Mkdir(filepath.Join(root, "folder"), 0700))
	must(os.WriteFile(filepath.Join(root, "folder", "keep"), []byte("safe"), 0600))
	insert("old", 31)
	must(os.WriteFile(filepath.Join(root, "old"), []byte("old"), 0600))
	exec(`INSERT INTO qi.archives(library_id,title,title_sort,status,trashed_at) SELECT $1,'expired','expired','trashed',now()-interval '32 days' FROM generate_series(1,100)`, lib)
	if n, err := svc.PurgeExpiredTrash(ctx, 30*24*time.Hour); err != nil || n != 101 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(filepath.Join(root, "old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "folder", "keep")); err != nil {
		t.Fatal(err)
	}
	var count int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM qi.archives WHERE status='trashed'`).Scan(&count))
	if count != 4 {
		t.Fatal(count)
	}
	exec(`DELETE FROM qi.jobs`)
	var deleted bool
	must(pool.QueryRow(ctx, `SELECT qi.delete_library($1)`, lib).Scan(&deleted))
	if !deleted {
		t.Fatal("library with trashed archives not deleted")
	}
}
