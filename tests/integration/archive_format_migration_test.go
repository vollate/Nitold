package integration

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"nitold/internal/catalog"
	"nitold/internal/media"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
	"nitold/migrations"
)

func TestArchiveFormatMigration(t *testing.T) {
	owner := os.Getenv("NITOLD_TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("requires integration PostgreSQL")
	}
	ctx := t.Context()
	cfg, admin := database(t, owner, "")
	conn, err := pgx.ParseConfig(admin)
	check(t, err)
	db := stdlib.OpenDB(*conn)
	defer db.Close()
	m, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	check(t, err)
	_, err = m.DownTo(ctx, 9)
	check(t, err)
	pool, err := pg.NewPool(ctx, cfg.DatabaseURL)
	check(t, err)
	defer pool.Close()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	check(t, err)
	defer root.Close()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	page, err := z.Create("cover.png")
	check(t, err)
	check(t, png.Encode(page, image.NewGray(image.Rect(0, 0, 1, 1))))
	check(t, z.Close())
	const name = "book.rar"
	check(t, os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0600))
	o := source.Opener{}
	scan, err := o.FastScan(ctx, root, name, media.FormatRAR)
	check(t, err)
	st, err := root.Stat(name)
	check(t, err)
	var lib, id, old uuid.UUID
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.libraries(name) VALUES ('migration') RETURNING id`).Scan(&lib))
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,'book','book') RETURNING id`, lib).Scan(&id))
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_sha256,manifest_sha256,source_bytes,page_count,budget_checked,source_fingerprint) VALUES($1,1,'rar',$2,$2,$3,1,true,'{"hash_mode":"prefix512k"}') RETURNING id`, id, scan.SourceSHA256[:], st.Size()).Scan(&old))
	_, err = pool.Exec(ctx, `INSERT INTO qi.archive_pages(archive_id,revision_id,page_no,source_member_key,media_type,width,height) VALUES($1,$2,1,'cover.png','image/png',0,0)`, id, old)
	check(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO qi.archive_locations(archive_id,revision_id,library_id,storage_root,object_key,is_primary,source_size,source_mtime_ns) SELECT $1,$2,id,root_path,$4,true,$5,$6 FROM qi.libraries WHERE id=$3`, id, old, lib, name, st.Size(), st.ModTime().UnixNano())
	check(t, err)
	_, err = pool.Exec(ctx, `SELECT qi.publish_revision($1,$2)`, id, old)
	check(t, err)
	_, err = m.UpTo(ctx, 10)
	check(t, err)
	var intact bool
	check(t, pool.QueryRow(ctx, `SELECT NOT container_probed AND source_size=$1 AND source_mtime_ns=$2 FROM qi.archive_locations`, st.Size(), st.ModTime().UnixNano()).Scan(&intact))
	if !intact {
		t.Fatal("migration changed verification metadata or failed to invalidate shortcut")
	}
	// A v10 scan could have cached a partial manifest. The v11 invalidation
	// must also recheck previously probed locations without a file touch.
	_, err = pool.Exec(ctx, `UPDATE qi.archive_locations SET container_probed=true`)
	check(t, err)
	_, err = m.Up(ctx)
	check(t, err)
	scanner := catalog.NewScanner(pool, o, dir)
	rep, err := scanner.ScanLibrary(ctx, lib)
	check(t, err)
	if rep.Updated != 1 || rep.Failed != 0 {
		t.Fatal(rep)
	}
	check(t, pool.QueryRow(ctx, `SELECT x.container_probed AND a.active_revision_id <> $1 AND r.format='zip' AND old.format='rar' AND old.source_sha256=r.source_sha256 FROM qi.archives a JOIN qi.archive_revisions r ON a.active_revision_id=r.id JOIN qi.archive_revisions old ON old.id=$1 JOIN qi.archive_locations x ON x.revision_id=r.id`, old).Scan(&intact))
	if !intact {
		t.Fatal("wrong revision after format correction")
	}
	rep, err = scanner.ScanLibrary(ctx, lib)
	check(t, err)
	if rep.Skipped != 1 || rep.Failed != 0 {
		t.Fatal(rep)
	}

	// A pre-migration *full hash* can also match while its old member keys
	// differ. A legacy adapter must actually list pages on the forced recheck.
	full := sha256.Sum256(b.Bytes())
	var legacy uuid.UUID
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_sha256,manifest_sha256,source_bytes,page_count,budget_checked) VALUES($1,3,'zip',$2,$2,$3,1,true) RETURNING id`, id, full[:], st.Size()).Scan(&legacy))
	_, err = pool.Exec(ctx, `INSERT INTO qi.archive_pages(archive_id,revision_id,page_no,source_member_key,media_type,width,height) VALUES($1,$2,1,'old.png','image/png',1,1)`, id, legacy)
	check(t, err)
	_, err = pool.Exec(ctx, `UPDATE qi.archive_locations SET revision_id=$1,container_probed=false`, legacy)
	check(t, err)
	_, err = pool.Exec(ctx, `SELECT qi.publish_revision($1,$2)`, id, legacy)
	check(t, err)
	legacyScanner := catalog.NewScanner(pool, struct{ media.SourceOpener }{o}, dir)
	rep, err = legacyScanner.ScanLibrary(ctx, lib)
	check(t, err)
	if rep.Updated != 1 || rep.Failed != 0 {
		t.Fatal(rep)
	}
	var key string
	check(t, pool.QueryRow(ctx, `SELECT p.source_member_key FROM qi.archives a JOIN qi.archive_pages p ON p.revision_id=a.active_revision_id WHERE a.id=$1`, id).Scan(&key))
	if key != "cover.png" {
		t.Fatal(key)
	}
}
