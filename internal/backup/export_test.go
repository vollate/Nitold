package backup

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/importer/lrr"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/storage/pg"
)

func TestDocumentSchema(t *testing.T) {
	d := Document{SchemaVersion: 1, IncludePersonal: true, Libraries: []Library{{}}, Namespaces: []Namespace{{}}, Labels: []Label{{}}, LabelAliases: []LabelAlias{{}}, Archives: []Archive{{}}, Categories: []Category{{}}, Groups: []Group{{}}, LibraryGrants: []LibraryGrant{{}}, LabelGates: []LabelGate{{}}, LabelRules: []LabelRule{{}}, Personal: &Personal{Favorites: []Favorite{{}}, Bookmarks: []Bookmark{{}}, Notes: []Note{{}}, Progress: []Progress{{}}}}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"password_hash", "sessions", "invitations", "csrf", "plugin_secrets", "vault", "wrapped_dek", "token_hash"} {
		if strings.Contains(strings.ToLower(string(raw)), key) {
			t.Errorf("sensitive field %s: %s", key, raw)
		}
	}
	d.Personal = nil
	raw, err = json.Marshal(d)
	if err != nil || bytes.Contains(raw, []byte(`"personal":`)) {
		t.Fatal(string(raw), err)
	}
}
func TestLRRRoundTrip(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	sha := strings.Repeat("fa", 20)
	digest := strings.Repeat("ab", 32)
	rows := []lrrRow{{a, "One", sha, digest, "books/one.zip", "artist:alice, :comic"}, {b, "Two", "", digest, "other/two.pdf", ""}, {c, "Copy", sha, digest, "copy.zip", ""}}
	cats := []Category{{ID: uuid.New(), Name: "Ordered", ArchiveIDs: []uuid.UUID{b, a, c}}, {ID: uuid.New(), Name: "Dynamic", QueryText: "artist:alice"}}
	raw, err := json.Marshal(lrrDocument(rows, cats))
	if err != nil {
		t.Fatal(err)
	}
	v, err := lrr.ParseBackup(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Archives) != 3 || v.Archives[0].ArcID != sha || v.Archives[0].Tags != rows[0].Tags || v.Archives[1].Filename != "two.pdf" || v.Archives[1].ArcID != digest[:40] || len(v.Categories) != 2 || strings.Join(v.Categories[0].Archives, ",") != strings.Join([]string{digest[:40], sha, v.Archives[2].ArcID}, ",") || v.Categories[1].Search != "artist:alice" {
		t.Fatalf("%s", raw)
	}
}

func TestScopedExport(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user, other, lib, lib2, a, b := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO qi.users(id,login_key,display_name,role,password_hash) VALUES($1,'admin','A','admin','secret-hash'),($2,'reader','R','user','reader-hash')`, user, other)
	exec(`INSERT INTO qi.libraries(id,name) VALUES($1,'First'),($2,'Second')`, lib, lib2)
	exec(`INSERT INTO qi.archives(id,library_id,title,title_sort) VALUES($1,$2,'One','one'),($3,$4,'Two','two')`, a, lib, b, lib2)
	exec(`INSERT INTO qi.library_grants(library_id,user_id,can_manage) VALUES($1,$2,true),($3,$2,true)`, lib, user, lib2)
	exec(`INSERT INTO qi.label_rules(user_id,namespace_id,effect) SELECT $1,id,'allow' FROM qi.namespaces`, other)
	for _, id := range []uuid.UUID{user, other} {
		err := pg.WithUserTx(ctx, pool, id, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO qi.user_favorites(user_id,archive_id) VALUES($1,$2),($1,$3)`, id, a, b); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO qi.user_notes(user_id,archive_id,body) VALUES($1,$2,'note')`, id, a); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO qi.user_archive_state(user_id,archive_id,read_status) VALUES($1,$2,'read')`, id, a); err != nil {
				return err
			}
			var cat uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO qi.categories(library_id,owner_user_id,visibility,kind,name,name_key) VALUES($1,$2,'personal','static','Ordered','ordered') RETURNING id`, lib, id).Scan(&cat); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO qi.category_archives(category_id,library_id,archive_id) VALUES($1,$2,$3)`, cat, lib, a)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	err := pg.WithUserSnapshot(ctx, pool, user, func(tx pgx.Tx) error {
		d, err := Nitold(ctx, tx, &lib, true, time.Now())
		if err != nil {
			return err
		}
		if len(d.Archives) != 1 || d.Archives[0].ID != a || len(d.Categories) != 1 || len(d.Categories[0].ArchiveIDs) != 1 || d.Categories[0].ArchiveIDs[0] != a || len(d.Libraries) != 1 || len(d.LibraryGrants) != 1 || len(d.LabelRules) != 1 || len(d.Personal.Favorites) != 1 || d.Personal.Favorites[0].UserLogin != "admin" || len(d.Personal.Notes) != 1 || len(d.Personal.Progress) != 1 || d.Personal.Progress[0].ReadStatus != "read" {
			t.Fatalf("%+v %+v", d, d.Personal)
		}
		v, err := LRR(ctx, tx, &lib)
		if err != nil {
			return err
		}
		if len(v.Archives) != 1 || v.Archives[0].Tags != "" || len(v.Categories) != 1 || v.Categories[0].Archives[0] != v.Archives[0].ArcID {
			t.Fatalf("%+v", v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
