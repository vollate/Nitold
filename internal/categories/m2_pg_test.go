package categories_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/authz"
	"quic-image/internal/categories"
	"quic-image/internal/personal"
	"quic-image/internal/search"
	"quic-image/internal/storage/pg"
)

// Exercise the production role, FORCE RLS, and PostgreSQL's real collation,
// keyset comparisons, alias joins and CAS. No network or developer database.
func TestM2Postgres(t *testing.T) {
	if os.Getenv("QI_M2_TEST_PG") != "1" {
		t.Skip("set QI_M2_TEST_PG=1 for private Unix-socket PostgreSQL")
	}
	ctx := context.Background()
	data := filepath.Join(t.TempDir(), "pg")
	run := func(cmd string, args ...string) {
		t.Helper()
		if b, err := exec.Command(cmd, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", cmd, err, b)
		}
	}
	run("initdb", "-D", data, "-U", "postgres", "--auth=trust", "--no-locale", "-E", "UTF8")
	run("pg_ctl", "-D", data, "-l", filepath.Join(data, "log"), "-o", "-c listen_addresses='' -k .", "-w", "start")
	t.Cleanup(func() { run("pg_ctl", "-D", data, "-m", "immediate", "-w", "stop") })
	dsn := "host='" + data + "' sslmode=disable dbname=postgres user="
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%v; want %v", err, want)
		}
	}
	ok(pg.RunMigrations(ctx, dsn+"postgres"))
	run("psql", "-X", "-h", data, "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", "ALTER ROLE qi_app LOGIN")
	pool, err := pg.NewPool(ctx, dsn+"qi_app")
	ok(err)
	defer pool.Close()
	id := func(sql string, args ...any) uuid.UUID {
		t.Helper()
		var v uuid.UUID
		ok(pool.QueryRow(ctx, sql, args...).Scan(&v))
		return v
	}
	execSQL := func(sql string, args ...any) { t.Helper(); _, e := pool.Exec(ctx, sql, args...); ok(e) }
	lib := id(`INSERT INTO qi.libraries(name,root_path)VALUES('first','one') RETURNING id`)
	lib2 := id(`INSERT INTO qi.libraries(name,root_path)VALUES('second','two') RETURNING id`)
	newUser := func(role string) uuid.UUID {
		return id(`INSERT INTO qi.users(login_key,display_name,role)VALUES($1,$1,$2) RETURNING id`, role, role)
	}
	reader, mgr, admin := newUser("user"), newUser("manager"), newUser("admin")
	execSQL(`INSERT INTO qi.library_grants(library_id,user_id,can_manage) VALUES ($1,$2,false),($1,$3,true)`, lib, reader, mgr)
	loader := authz.NewLoader(pool)
	load := func(id uuid.UUID) *authz.UserPolicy { p, e := loader.Load(ctx, id); ok(e); return p }
	rp, mp, ap := load(reader), load(mgr), load(admin)
	ss := search.NewServiceWithCursorKey(pool, []byte("local-test-secret"))
	cs := categories.NewService(pool, loader, ss)
	ps := personal.NewService(pool, loader)
	book := func(lib uuid.UUID, title string) (uuid.UUID, uuid.UUID) {
		a := id(`INSERT INTO qi.archives(library_id,title,title_sort)VALUES($1,$2,lower($2)) RETURNING id`, lib, title)
		r := id(`INSERT INTO qi.archive_revisions(archive_id,revision_no,format,manifest_sha256,source_bytes,page_count,budget_checked)VALUES($1,1,'zip',decode(repeat('ab',32),'hex'),1,1,true) RETURNING id`, a)
		execSQL(`INSERT INTO qi.archive_pages(archive_id,revision_id,page_no,source_member_key,media_type,width,height)VALUES($1,$2,1,'1','image/jpeg',1,1)`, a, r)
		execSQL(`SELECT qi.publish_revision($1,$2)`, a, r)
		return a, r
	}
	a, rev := book(lib, "Twin")
	b, _ := book(lib, "Twin")
	c, _ := book(lib, "Other")
	outside, _ := book(lib2, "Twin")
	execSQL(`INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key) SELECT id,'','real','real' FROM qi.namespaces WHERE name_key=''`)
	execSQL(`INSERT INTO qi.archive_labels(archive_id,label_id) SELECT $1,id FROM qi.labels WHERE normalized_key=':real'`, a)
	execSQL(`INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) SELECT id,'artist','ali_%' FROM qi.labels WHERE normalized_key=':real'`)
	find := func(user *authz.UserPolicy, q string) search.Result {
		v, e := ss.Search(ctx, user.UserID, user, search.Options{Q: q})
		ok(e)
		return v
	}
	labels, err := ss.Autocomplete(ctx, reader, rp, nil, "artist:ali_")
	ok(err)
	if len(labels) != 1 || labels[0].ArchiveCount != 1 {
		t.Fatal(labels)
	}
	ok(ps.SetFavorite(ctx, reader, rp, a, true))
	v := find(rp, `(artist:ali_%* OR *absent*) favorite:true NOT untag`)
	if v.Total != 1 || v.Items[0].ID != a || !v.Items[0].IsFavorite {
		t.Fatal(v)
	}
	if find(mp, `favorite:true`).Total != 0 {
		t.Fatal("favorite leaked")
	}
	fav, err := ps.ListFavorites(ctx, reader, rp, 10, 0)
	ok(err)
	if len(fav) != 1 || fav[0].ID != a || !fav[0].IsFavorite {
		t.Fatal(fav)
	}
	_, err = ps.OpenArchive(ctx, reader, rp, a)
	ok(err)
	ok(ps.SetReadStatus(ctx, reader, rp, b, "read"))
	for _, sort := range []string{"title", "page_count", "created_at", "updated_at", "last_read_at"} {
		for _, order := range []string{"asc", "desc"} {
			o := search.Options{LibraryID: &lib, Sort: sort, Order: order}
			all, e := ss.Search(ctx, reader, rp, o)
			ok(e)
			o.Limit = 1
			for n := 0; n < 3; n++ {
				one, e := ss.Search(ctx, reader, rp, o)
				ok(e)
				if one.Total != 3 || len(one.Items) != 1 || one.Items[0].ID != all.Items[n].ID || (one.NextCursor != "") != (n < 2) {
					t.Fatalf("%s/%s page %d = %+v", sort, order, n, one)
				}
				o.Cursor = one.NextCursor
			}
		}
	}
	create := func(p *authz.UserPolicy, vis, kind, name, q string) categories.Category {
		c, e := cs.Create(ctx, p.UserID, p, categories.CreateInput{LibraryID: lib, Visibility: vis, Kind: kind, Name: name, Query: q})
		ok(e)
		return c
	}
	shared := create(mp, "shared", "static", "Order", "")
	dyn := create(ap, "global", "dynamic", "Smart", `favorite:true OR title:"Other"`)
	otherLibCategory, e := cs.Create(ctx, admin, ap, categories.CreateInput{LibraryID: lib2, Visibility: "global", Kind: "dynamic", Name: "Smart", Query: "title:Twin"})
	ok(e)
	if got := find(ap, "category:Smart"); got.Total != 2 {
		t.Fatal("dynamic predicates crossed library boundaries", got)
	}
	if got := find(rp, "category:"+otherLibCategory.ID.String()); got.Total != 0 {
		t.Fatal(got)
	}
	mine := create(rp, "personal", "dynamic", "Mine", "untag")
	if find(mp, "category:"+mine.ID.String()).Total != 0 {
		t.Fatal("personal category leak")
	}
	_, err = cs.ListArchives(ctx, admin, ap, mine.ID, 1, 0)
	expect(err, pgx.ErrNoRows)
	ok(cs.AddArchives(ctx, mgr, mp, shared.ID, []uuid.UUID{b, a, c}))
	expect(cs.AddArchives(ctx, mgr, mp, shared.ID, []uuid.UUID{outside}), pgx.ErrNoRows)
	expect(cs.RemoveArchive(ctx, reader, rp, shared.ID, b), pgx.ErrNoRows)
	ok(cs.ReorderArchives(ctx, mgr, mp, shared.ID, []uuid.UUID{c, a, b}))
	ordered, err := cs.ListArchives(ctx, reader, rp, shared.ID, 10, 0)
	ok(err)
	if len(ordered) != 3 || ordered[0].ID != c || ordered[1].ID != a {
		t.Fatal(ordered)
	}
	for _, tc := range []struct {
		q string
		n int64
	}{{`category:"sMaRt"`, 2}, {`category:` + shared.ID.String(), 3}, {`category:mine`, 2}} {
		if got := find(rp, tc.q); got.Total != tc.n {
			t.Fatal(tc, got)
		}
	}
	dv, err := cs.ListArchives(ctx, reader, rp, dyn.ID, 5, 0)
	ok(err)
	if len(dv) != 2 {
		t.Fatal(dv)
	}
	updatedName := "Renamed"
	_, err = cs.Update(ctx, mgr, mp, dyn.ID, categories.UpdateInput{Name: &updatedName, RowVersion: 1})
	expect(err, pgx.ErrNoRows)
	updated, err := cs.Update(ctx, admin, ap, shared.ID, categories.UpdateInput{Name: &updatedName, RowVersion: 1})
	ok(err)
	if updated.RowVersion != 2 || updated.Name != updatedName {
		t.Fatal(updated)
	}
	_, err = cs.Update(ctx, admin, ap, shared.ID, categories.UpdateInput{Name: &updatedName, RowVersion: 1})
	expect(err, categories.ErrVersionConflict)
	off := false
	_, err = cs.Update(ctx, mgr, mp, shared.ID, categories.UpdateInput{Enabled: &off, RowVersion: 2})
	ok(err)
	if find(rp, "category:"+shared.ID.String()).Total != 0 {
		t.Fatal("disabled category leak")
	}
	_, err = cs.ListArchives(ctx, reader, rp, shared.ID, 10, 0)
	expect(err, pgx.ErrNoRows)
	on := true
	_, err = cs.Update(ctx, mgr, mp, shared.ID, categories.UpdateInput{Enabled: &on, RowVersion: 3})
	ok(err)
	mark, err := ps.AddBookmark(ctx, reader, rp, a, rev, 1, "private")
	ok(err)
	_, err = ps.AddBookmark(ctx, reader, rp, a, rev, 1, "")
	expect(err, personal.ErrVersionConflict)
	my, err := ps.ListBookmarks(ctx, reader, rp, a)
	ok(err)
	if len(my) != 1 || my[0].ID != mark.ID {
		t.Fatal(my)
	}
	their, err := ps.ListAllBookmarks(ctx, mgr, mp, 10, 0)
	ok(err)
	if len(their) != 0 {
		t.Fatal(their)
	}
	expect(ps.DeleteBookmark(ctx, mgr, mark.ID), pgx.ErrNoRows)
	note, err := ps.UpsertNote(ctx, reader, rp, a, "private", 0)
	ok(err)
	if note.RowVersion != 1 {
		t.Fatal(note)
	}
	_, err = ps.GetNote(ctx, mgr, mp, a)
	expect(err, pgx.ErrNoRows)
	_, err = ps.UpsertNote(ctx, reader, rp, a, "oops", 0)
	expect(err, personal.ErrVersionConflict)
	note, err = ps.UpsertNote(ctx, reader, rp, a, "second", 1)
	ok(err)
	if note.RowVersion != 2 {
		t.Fatal(note)
	}
	note, err = ps.GetNote(ctx, reader, rp, a)
	ok(err)
	if note.Body != "second" {
		t.Fatal(note)
	}
	// Both writers have observed the same row version; only one may commit.
	races := make(chan error, 2)
	for _, v := range []string{"writer A", "writer B"} {
		go func(body string) { _, err := ps.UpsertNote(ctx, reader, rp, a, body, note.RowVersion); races <- err }(v)
	}
	first, second := <-races, <-races
	if first != nil {
		first, second = second, first
	}
	ok(first)
	expect(second, personal.ErrVersionConflict)
	pref, err := ps.GetPreferences(ctx, reader)
	ok(err)
	if pref.RowVersion != 0 || string(pref.UISettings) != "{}" {
		t.Fatal(pref)
	}
	settings := json.RawMessage(`{"rtl":true}`)
	_, err = ps.UpdatePreferences(ctx, reader, settings, settings, 1)
	expect(err, personal.ErrVersionConflict)
	pref, err = ps.UpdatePreferences(ctx, reader, settings, settings, 0)
	ok(err)
	_, err = ps.UpdatePreferences(ctx, reader, settings, settings, 0)
	expect(err, personal.ErrVersionConflict)
	_, err = ps.UpdatePreferences(ctx, reader, settings, settings, pref.RowVersion)
	ok(err)
	ars, err := ps.GetArchiveReaderSettings(ctx, reader, rp, a)
	ok(err)
	if ars.RowVersion != 0 {
		t.Fatal(ars)
	}
	ars, err = ps.UpdateArchiveReaderSettings(ctx, reader, rp, a, settings, 0)
	ok(err)
	_, err = ps.UpdateArchiveReaderSettings(ctx, reader, rp, a, settings, 7)
	expect(err, personal.ErrVersionConflict)
	_, err = ps.UpdateArchiveReaderSettings(ctx, reader, rp, a, json.RawMessage(`{}`), ars.RowVersion)
	ok(err)
	// Hide archive a. No count, autocomplete, static/dynamic page, bookmark or
	// favorite may disclose it. Writes must not trust the stale supplied policy.
	execSQL(`INSERT INTO qi.label_gates(library_id,label_id) SELECT $1,id FROM qi.labels WHERE normalized_key=':real'`, lib)
	expect(ps.SetFavorite(ctx, reader, rp, a, false), pgx.ErrNoRows)
	expect(cs.RemoveArchive(ctx, mgr, mp, shared.ID, a), pgx.ErrNoRows)
	rp = load(reader)
	mp = load(mgr)
	list, err := cs.List(ctx, reader, rp, nil)
	ok(err)
	if len(list) != 3 {
		t.Fatal(list)
	}
	for _, ct := range list {
		want := int64(2)
		if ct.ID == dyn.ID {
			want = 1
		}
		if ct.ArchiveCount != want {
			t.Fatal(ct)
		}
	}
	if got := find(rp, "category:"+shared.ID.String()); got.Total != 2 {
		t.Fatal(got)
	}
	labels, err = ss.Autocomplete(ctx, reader, rp, nil, "artist:ali")
	ok(err)
	if len(labels) > 0 {
		t.Fatal(labels)
	}
	fav, err = ps.ListFavorites(ctx, reader, rp, 10, 0)
	ok(err)
	if len(fav) != 0 {
		t.Fatal(fav)
	}
	my, err = ps.ListAllBookmarks(ctx, reader, rp, 10, 0)
	ok(err)
	if len(my) != 0 {
		t.Fatal(my)
	}
	_, err = ps.ListBookmarks(ctx, reader, rp, a)
	expect(err, pgx.ErrNoRows)
	expect(ps.DeleteBookmark(ctx, reader, mark.ID), pgx.ErrNoRows)
	_, err = ps.GetNote(ctx, reader, rp, a)
	expect(err, pgx.ErrNoRows)
	_, err = ps.GetArchiveReaderSettings(ctx, reader, rp, a)
	expect(err, pgx.ErrNoRows)
	execSQL(`DELETE FROM qi.label_gates`)
	rp = load(reader)
	ok(ps.DeleteBookmark(ctx, reader, mark.ID))
	ok(ps.DeleteNote(ctx, reader, rp, a))
	ok(ps.SetFavorite(ctx, reader, rp, a, false))
	ok(cs.RemoveArchive(ctx, admin, ap, shared.ID, a))
	ok(cs.Delete(ctx, mgr, mp, shared.ID))
	list, err = cs.List(ctx, reader, rp, &lib)
	ok(err)
	if slices.ContainsFunc(list, func(c categories.Category) bool { return c.ID == shared.ID }) {
		t.Fatal(list)
	}
}
