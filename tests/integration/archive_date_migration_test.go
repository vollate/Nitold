package integration

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"quic-image/internal/storage/pg"
	"quic-image/migrations"
)

// Upgrade actual v4 rows, including two cases not produced by a normal scan:
// timestamp-only metadata with no :untag, and an archive with no date source.
func TestArchiveDateMigration(t *testing.T) {
	owner := os.Getenv("QI_TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("set QI_TEST_DATABASE_URL for migration upgrade test")
	}
	ctx := t.Context()
	cfg, admin := database(t, owner, "") // disposable DB; no Redis needed
	conn, err := pgx.ParseConfig(admin)
	check(t, err)
	db := stdlib.OpenDB(*conn)
	defer db.Close()
	m, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	check(t, err)
	_, err = m.DownTo(ctx, 4)
	check(t, err)
	pool, err := pg.NewPool(ctx, cfg.DatabaseURL)
	check(t, err)
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO qi.libraries(name) VALUES('backfill');
        INSERT INTO qi.archives(library_id,title,title_sort,created_at,updated_at)
          SELECT id,title,title,to_timestamp(1),to_timestamp(500) FROM qi.libraries CROSS JOIN unnest(ARRAY['tag','file','none']) title;
        INSERT INTO qi.archive_locations(archive_id,library_id,storage_root,object_key,source_mtime_ns)
          SELECT id,library_id,'',title,2000000000 FROM qi.archives WHERE title<>'none';
        INSERT INTO qi.namespaces(name,name_key) VALUES('date_added','date_added');
        INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key)
          SELECT id,name_key,'1700000000123','1700000000123' FROM qi.namespaces WHERE name_key='date_added';
        INSERT INTO qi.archive_labels(archive_id,label_id,created_at)
          SELECT a.id,l.id,to_timestamp(500) FROM qi.archives a,qi.labels l WHERE a.title='tag' AND l.namespace_key='date_added'`)
	check(t, err)
	_, err = pool.Exec(ctx, `UPDATE qi.archives SET updated_at = to_timestamp(500)`)
	check(t, err)
	_, err = m.UpTo(ctx, 5)
	check(t, err)
	var dates []int64
	err = pool.QueryRow(ctx, `SELECT array_agg((extract(epoch FROM created_at)*1000)::bigint ORDER BY title) FROM qi.archives`).Scan(&dates)
	check(t, err)
	if len(dates) != 3 || dates[0] != 2000 || dates[1] != 1000 || dates[2] != 1700000000123 {
		t.Fatal(dates)
	}
	var updated []int64
	err = pool.QueryRow(ctx, `SELECT array_agg(extract(epoch FROM updated_at)::bigint ORDER BY title) FROM qi.archives`).Scan(&updated)
	check(t, err)
	if len(updated) != 3 || updated[0] != 500 || updated[1] != 500 || updated[2] != 500 {
		t.Fatalf("00005 clobbered updated_at: %v", updated)
	}
	var untag int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM qi.archive_labels a JOIN qi.labels l ON l.id=a.label_id WHERE l.normalized_key=':untag'`).Scan(&untag)
	check(t, err)
	if untag != 3 {
		t.Fatal("archive(s) lost :untag after upgrade", untag)
	}
	// Simulate an already-applied older 00005 run that clobbered updated_at to
	// match the retroactively inserted system ':untag' timestamp, then verify
	// 00006 restores it without disturbing newly created archives.
	_, err = pool.Exec(ctx, `UPDATE qi.archives a
        SET updated_at = al.created_at
        FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id
        WHERE al.archive_id = a.id AND l.normalized_key = ':untag' AND a.title = 'tag'`)
	check(t, err)
	_, err = m.Up(ctx)
	check(t, err)
	err = pool.QueryRow(ctx, `SELECT array_agg(extract(epoch FROM updated_at)::bigint ORDER BY title) FROM qi.archives`).Scan(&updated)
	check(t, err)
	if len(updated) != 3 || updated[0] != 500 || updated[1] != 500 || updated[2] != 500 {
		t.Fatalf("00006 did not restore clobbered updated_at: %v", updated)
	}
	var privileged bool
	err = pool.QueryRow(ctx, `SELECT has_function_privilege(current_user,'qi.refresh_archive_date(uuid)','execute')`).Scan(&privileged)
	check(t, err)
	if privileged {
		t.Fatal("qi_app should not directly execute the definer helper")
	}

	// A caller-set deletion marker cannot suppress updates to a still-live archive.
	_, err = pool.Exec(ctx, `SELECT set_config('qi.deleting_library_id',(SELECT id::text FROM qi.libraries),true);
		DELETE FROM qi.archive_labels WHERE label_id IN (SELECT id FROM qi.labels WHERE namespace_key='date_added')`)
	check(t, err)
	var fallback bool
	check(t, pool.QueryRow(ctx, `SELECT created_at=to_timestamp(2) FROM qi.archives WHERE title='tag'`).Scan(&fallback))
	if !fallback {
		t.Fatal("ordinary deletion skipped date refresh")
	}

	// Count actual trigger work, not wall time. Enable function stats only
	// for this transaction, then execute the public API as the runtime role.
	tx, err := db.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `SET LOCAL track_functions='pl'; SET LOCAL ROLE qi_app;
		SELECT qi.delete_library(id) FROM qi.libraries; RESET ROLE`)
	check(t, err)
	var changes, refreshes int
	check(t, tx.QueryRowContext(ctx, `SELECT coalesce(sum(calls) FILTER (WHERE funcname='archive_date_changed'),0),
		coalesce(sum(calls) FILTER (WHERE funcname='refresh_archive_date'),0) FROM pg_stat_xact_user_functions WHERE schemaname='qi'`).Scan(&changes, &refreshes))
	if changes == 0 || refreshes != 0 {
		t.Fatalf("library deletion: %d trigger calls, %d date refreshes", changes, refreshes)
	}
}
