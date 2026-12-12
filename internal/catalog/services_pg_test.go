package catalog_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/media"
	"nitold/internal/personal"
	"nitold/internal/search"
	"nitold/internal/storage/pg"
)

// One manifest page per input byte. A zero byte simulates an unreadable page.
// Independent of the worker implementation; exercises the media contracts only.
type fixture struct{}

func (fixture) Discover(context.Context, *os.Root) ([]media.DiscoveredItem, error) {
	return []media.DiscoveredItem{{RelPath: "book", Title: "夏日 Book", Format: media.FormatFolder, SizeBytes: 2}}, nil
}
func (fixture) Open(root *os.Root, path string, _ media.Format) (media.MediaSource, error) {
	f, e := root.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(f)
	return fixtureSource(b), e
}

type fixtureSource []byte

func (s fixtureSource) Format() media.Format { return media.FormatFolder }
func (s fixtureSource) Close() error         { return nil }
func (s fixtureSource) OpenPage(context.Context, string) (io.ReadCloser, string, int64, error) {
	return nil, "", 0, errors.New("unused")
}
func (s fixtureSource) SourceSHA256(context.Context) ([32]byte, error) { return sha256.Sum256(s), nil }
func (s fixtureSource) ListPages(context.Context) ([]media.PageInfo, error) {
	var pages []media.PageInfo
	for i, b := range s {
		if b == 0 {
			return nil, errors.New("unreadable page")
		}
		pages = append(pages, media.PageInfo{PageNo: i + 1, MemberIndex: i, MemberKey: fmt.Sprint(i), Width: 1, Height: 1, SourceBytes: 1, MediaType: "image/png", ContentSHA256: sha256.Sum256([]byte{b})})
	}
	return pages, nil
}

// Opt-in, no developer credentials, sockets or externally managed containers.
func TestCatalogReaderPostgres(t *testing.T) {
	if os.Getenv("NITOLD_M1_TEST_PG") != "1" {
		t.Skip("set NITOLD_M1_TEST_PG=1 to use local PostgreSQL binaries")
	}
	ctx := context.Background()
	work := t.TempDir()
	data := filepath.Join(work, "db")
	run := func(cmd string, args ...string) {
		t.Helper()
		if out, err := exec.Command(cmd, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, out)
		}
	}
	run("initdb", "-D", data, "-U", "postgres", "--auth=trust", "--no-locale", "-E", "UTF8")
	run("pg_ctl", "-D", data, "-l", filepath.Join(data, "log"), "-o", "-c listen_addresses='' -k .", "-w", "start")
	t.Cleanup(func() { run("pg_ctl", "-D", data, "-m", "immediate", "-w", "stop") })
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dsn := "host='" + data + "' dbname=postgres sslmode=disable user="
	ok(pg.RunMigrations(ctx, dsn+"postgres"))
	run("psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", data, "-U", "postgres", "-d", "postgres", "-c", "ALTER ROLE qi_app LOGIN")
	pool, err := pg.NewPool(ctx, dsn+"qi_app")
	ok(err)
	defer pool.Close()
	sql := func(stmt string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, stmt, args...); ok(err) }
	var lib, reader, manager uuid.UUID
	ok(pool.QueryRow(ctx, `INSERT INTO qi.libraries(name,root_path) VALUES('books','main') RETURNING id`).Scan(&lib))
	ok(pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name,role) VALUES('mgr','M','manager') RETURNING id`).Scan(&manager))
	ok(pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name) VALUES('reader','R') RETURNING id`).Scan(&reader))
	sql(`INSERT INTO qi.library_grants(library_id,user_id,can_manage) VALUES($1,$2,true),($1,$3,false)`, lib, manager, reader)
	loader := authz.NewLoader(pool)
	cs := catalog.NewService(pool, loader, auth.ErrForbidden)
	ss := search.NewService(pool)
	ps := personal.NewService(pool, loader)
	mp, err := loader.Load(ctx, manager)
	ok(err)
	rp, err := loader.Load(ctx, reader)
	ok(err)
	base := t.TempDir()
	ok(os.Mkdir(filepath.Join(base, "main"), 0700))
	book := filepath.Join(base, "main/book")
	write := func(v string) { t.Helper(); ok(os.WriteFile(book, []byte(v), 0600)) }
	sc := catalog.NewScanner(pool, fixture{}, base)
	scan := func() catalog.ScanReport { t.Helper(); r, err := sc.ScanLibrary(ctx, lib); ok(err); return r }
	write("ab")
	if r := scan(); r.Created != 1 {
		t.Fatal(r)
	}
	if r := scan(); r.Skipped != 1 {
		t.Fatal(r)
	}
	find := func(p *authz.UserPolicy, q string, off int) search.Result {
		t.Helper()
		r, err := ss.Search(ctx, p.UserID, p, search.Options{Q: q, LibraryID: &lib, Sort: "title", Order: "asc", Offset: off})
		ok(err)
		return r
	}
	expect := func(err, target error) {
		t.Helper()
		if !errors.Is(err, target) {
			t.Fatalf("got %v; want %v", err, target)
		}
	}
	r := find(rp, `untag new:true unread:true title:"夏日 Book"`, 0)
	if r.Total != 1 || len(r.Items) != 1 || !r.Items[0].IsNew || r.Items[0].CanManage {
		t.Fatal(r)
	}
	if !r.Items[0].IsUntagged || len(r.Items[0].Labels) != 0 {
		t.Fatal(r.Items[0])
	}
	for _, q := range []string{"", "untag", ":untag"} {
		labels, err := cs.SuggestLabels(ctx, rp, &lib, q, 10)
		ok(err)
		if len(labels) != 0 {
			t.Fatalf("SuggestLabels(%q) exposed internal labels: %+v", q, labels)
		}
	}
	if r := find(rp, "-untag OR :unt*", 0); r.Total != 0 {
		t.Fatal(r)
	}
	id := r.Items[0].ID
	rev := r.Items[0].ActiveRevisionID
	if r := find(rp, "", 24); r.Total != 1 || len(r.Items) != 0 {
		t.Fatal(r)
	}
	d, err := cs.GetArchive(ctx, reader, rp, id)
	ok(err)
	if d.Title != "夏日 Book" || d.PageCount != 2 || len(d.Pages) != 2 || len(d.Labels) != 0 || !d.IsUntagged || d.RowVersion != 0 {
		t.Fatal(d)
	}
	path, key, format, active, err := cs.ResolveArchiveSource(ctx, rp, id, rev)
	ok(err)
	if path != "main" || key != "book" || format != media.FormatFolder || active != rev {
		t.Fatal(path, key, format, active)
	}
	patch := func(in catalog.UpdateArchiveInput) error { return cs.UpdateArchive(ctx, manager, mp, id, in) }
	page := 3
	expect(patch(catalog.UpdateArchiveInput{CoverPageNo: &page}), catalog.ErrInvalidInput)
	expect(cs.UpdateArchive(ctx, reader, rp, id, catalog.UpdateArchiveInput{}), auth.ErrForbidden)
	page = 2
	description, sourceURL := "test description", "https://example.org/book"
	ok(patch(catalog.UpdateArchiveInput{Description: &description, SourceURL: &sourceURL, CoverPageNo: &page, AddLabels: []string{"Artist:Ａｌｉｃｅ"}}))
	expect(patch(catalog.UpdateArchiveInput{RemoveLabels: []string{":UNTAG"}}), catalog.ErrSystemLabelImmutable)
	d, err = cs.GetArchive(ctx, manager, mp, id)
	ok(err)
	if !d.CanManage || d.IsUntagged || len(d.Labels) != 1 || d.Labels[0].NormalizedKey != "artist:alice" {
		t.Fatal(d)
	}
	if d.Description != description || d.SourceURL == nil || *d.SourceURL != sourceURL || d.CoverPageNo == nil || *d.CoverPageNo != page {
		t.Fatalf("missing updated metadata: %+v", d)
	}
	label := d.Labels[0].ID
	sql(`INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) VALUES($1,'artist','a')`, label)
	sql(`INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) VALUES($1,'female','big breasts')`, label)
	for _, q := range []string{"tis lic", "fema big", "ema rea"} { // canonical and alias fragments
		labels, err := cs.SuggestLabels(ctx, rp, &lib, q, 10)
		ok(err)
		if len(labels) != 1 || labels[0].NormalizedKey != "artist:alice" || labels[0].ArchiveCount != 1 {
			t.Fatalf("SuggestLabels(%q) = %+v", q, labels)
		}
	}
	// Tokens from different keys of the same label do not constitute a match.
	mixed, err := cs.SuggestLabels(ctx, rp, &lib, "tis rea", 10)
	ok(err)
	if len(mixed) != 0 {
		t.Fatalf("mixed label/alias fragments matched: %+v", mixed)
	}
	ok(patch(catalog.UpdateArchiveInput{RemoveLabels: []string{"artist:a"}}))
	if r := find(rp, "untag", 0); r.Total != 1 || !r.Items[0].IsUntagged || len(r.Items[0].Labels) != 0 {
		t.Fatal(r)
	}
	// Filtering on the flag must not bypass the internal :untag Gate.
	sql(`INSERT INTO qi.label_gates(label_id) SELECT id FROM qi.labels WHERE normalized_key=':untag'`)
	gated, err := loader.Load(ctx, reader)
	ok(err)
	if r := find(gated, "untag", 0); r.Total != 0 {
		t.Fatal(r)
	}
	_, err = cs.GetArchive(ctx, reader, gated, id)
	expect(err, pgx.ErrNoRows)
	sql(`DELETE FROM qi.label_gates WHERE label_id=(SELECT id FROM qi.labels WHERE normalized_key=':untag')`)
	ok(patch(catalog.UpdateArchiveInput{AddLabels: []string{"artist:a"}}))
	if r := find(rp, "artist:a -untag", 0); r.Total != 1 {
		t.Fatal(r)
	}
	progress, err := ps.OpenArchive(ctx, reader, rp, id)
	ok(err)
	if progress.IsNew || progress.RowVersion != 1 || progress.CurrentPage != nil {
		t.Fatal(progress)
	}
	progress, err = ps.UpdateProgress(ctx, reader, rp, id, rev, 2, .25, 1)
	ok(err)
	if progress.ReadStatus != "read" || progress.RowVersion != 2 {
		t.Fatal(progress)
	}
	_, err = ps.UpdateProgress(ctx, reader, rp, id, rev, 1, 0, 1)
	expect(err, personal.ErrVersionConflict)
	progress, err = ps.UpdateProgress(ctx, reader, rp, id, rev, 1, 0, 2)
	ok(err)
	if progress.ReadStatus != "read" || *progress.FurthestPage != 2 {
		t.Fatal(progress)
	}
	ok(ps.SetReadStatus(ctx, reader, rp, id, "in_progress"))
	if r := find(rp, "new:false unread:false", 0); r.Total != 1 || *r.Items[0].CurrentPage != 1 {
		t.Fatal(r)
	}
	if r := find(mp, "new:true unread:true", 0); r.Total != 1 || r.Items[0].CurrentPage != nil {
		t.Fatal(r)
	}
	write("\x00")
	if r := scan(); r.Failed != 1 {
		t.Fatal(r)
	}
	d, err = cs.GetArchive(ctx, manager, mp, id)
	ok(err)
	if d.ActiveRevisionID != rev {
		t.Fatal(d)
	}
	write("abc")
	if r := scan(); r.Updated != 1 {
		t.Fatal(r)
	}
	d, err = cs.GetArchive(ctx, manager, mp, id)
	ok(err)
	if d.PageCount != 3 || d.ActiveRevisionID == rev || *d.CoverPageNo != 2 {
		t.Fatal(d)
	}
	_, _, _, _, err = cs.ResolveArchiveSource(ctx, rp, id, rev)
	expect(err, pgx.ErrNoRows)
	progress, err = ps.OpenArchive(ctx, reader, rp, id)
	ok(err)
	if progress.Continuity != "hash" || *progress.CurrentPage != 1 {
		t.Fatal(progress)
	}
	// Two devices resume the same version. Only one page turn may commit.
	results := make(chan error, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func(version int64) {
			<-start
			_, e := ps.UpdateProgress(ctx, reader, rp, id, d.ActiveRevisionID, 2, .5, version)
			results <- e
		}(progress.RowVersion)
	}
	close(start)
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, personal.ErrVersionConflict) || b == nil && errors.Is(a, personal.ErrVersionConflict)) {
		t.Fatalf("concurrent progress: %v, %v", a, b)
	}
	var audits int
	ok(pool.QueryRow(ctx, `SELECT count(*) FROM qi.audit_events WHERE action='archive.update' AND actor_user_id=$1 AND object_id=$2`, manager, id.String()).Scan(&audits))
	if audits != 3 {
		t.Fatalf("committed update audit events: %d, want 3", audits)
	}
	sql(`INSERT INTO qi.label_gates(label_id) VALUES($1)`, label)
	_, err = ps.OpenArchive(ctx, reader, rp, id)
	expect(err, pgx.ErrNoRows)
	expect(patch(catalog.UpdateArchiveInput{}), pgx.ErrNoRows)
	rp, err = loader.Load(ctx, reader)
	ok(err)
	labels, err := cs.ListVisibleLabels(ctx, rp, &lib, "")
	ok(err)
	if len(labels) != 0 {
		t.Fatal(labels)
	}
	libs, err := cs.ListLibraries(ctx, rp)
	ok(err)
	if len(libs) != 1 || libs[0].ArchiveCount != 0 {
		t.Fatal(libs)
	}
	if r := find(rp, "", 0); r.Total != 0 {
		t.Fatal(r)
	}
	_, err = cs.GetArchive(ctx, reader, rp, id)
	expect(err, pgx.ErrNoRows)
	_, _, _, _, err = cs.ResolveArchiveSource(ctx, rp, id, d.ActiveRevisionID)
	expect(err, pgx.ErrNoRows)
	// The subroot, not just the object path, must be confined.
	ok(os.Symlink(work, filepath.Join(base, "escape")))
	sql(`UPDATE qi.libraries SET root_path='escape' WHERE id=$1`, lib)
	if _, err = sc.ScanLibrary(ctx, lib); err == nil {
		t.Fatal("followed escaping library root")
	}
}
