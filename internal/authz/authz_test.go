package authz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/storage/pg"
)

func ptr[T any](v T) *T { return &v }

var libA = uuid.MustParse("11111111-1111-1111-1111-111111111111")
var libB = uuid.MustParse("22222222-2222-2222-2222-222222222222")

func policy(role Role, d bool) UserPolicy {
	return UserPolicy{Role: role, Status: "active", Libraries: map[uuid.UUID]LibraryScope{libA: {libA, true, d}, libB: {libB, false, d}}}
}

func TestRolesAndStatus(t *testing.T) {
	for _, role := range []Role{RoleAdmin, RoleManager, RoleUser, "unknown"} {
		for _, status := range []string{"active", "disabled", ""} {
			p := policy(role, true)
			p.Status = status
			for _, lib := range []uuid.UUID{libA, libB, uuid.Nil} {
				admin := role == RoleAdmin && status == "active"
				read := admin || status == "active" && (role == RoleManager || role == RoleUser) && lib != uuid.Nil
				manage := admin || role == RoleManager && status == "active" && lib == libA
				if p.HasLibraryRead(lib) != read || p.HasLibraryManage(lib) != manage || p.LabelVisible(lib, 1, 1) != read {
					t.Fatalf("%s/%s/%v: incorrect library scope", role, status, lib)
				}
				for _, state := range []string{"ready", "indexing", "failed", "deleted"} {
					if p.CanReadArchive(lib, state, nil) != (admin || read && state == "ready") || p.CanManageArchive(lib, state, nil) != (admin || manage && state == "ready") {
						t.Fatalf("%s/%s/%v/%s: incorrect archive scope", role, status, lib, state)
					}
				}
			}
		}
	}
}

func TestVisibilityTruthTable(t *testing.T) {
	id, ns := int64(101), int64(11)
	labels := []Label{{id, ns}}
	for _, role := range []Role{RoleUser, RoleManager, RoleAdmin} {
		for mask := 0; mask < 16; mask++ {
			d, gate, allow, deny := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0
			p := policy(role, d)
			if gate {
				p.Gates = []LabelGate{{NamespaceID: &ns}}
			}
			if allow {
				p.Rules = append(p.Rules, LabelRule{LibraryID: &libA, LabelID: &id, Effect: "allow"})
			}
			if deny {
				p.Rules = append(p.Rules, LabelRule{NamespaceID: &ns, Effect: "deny"})
			}
			want := role == RoleAdmin || !deny && (allow || d && !gate)
			if p.LabelVisible(libA, id, ns) != want || p.CanReadArchive(libA, "ready", labels) != want || p.CanManageArchive(libA, "ready", labels) != (want && role != RoleUser) {
				t.Fatalf("role=%s default=%t gate=%t allow=%t deny=%t want visible %t", role, d, gate, allow, deny, want)
			}
			if p.CanReadArchive(libA, "ready", nil) != (d || role == RoleAdmin) {
				t.Fatal("unlabelled default")
			}
		}
	}
}

func TestScopesAndUntag(t *testing.T) {
	untag, real := Label{3, 1}, Label{4, 2}
	p := policy(RoleManager, true)
	p.Gates = []LabelGate{{LibraryID: &libA, LabelID: &untag.LabelID}}
	if p.CanReadArchive(libA, "ready", []Label{untag}) || !p.CanReadArchive(libB, "ready", []Label{untag}) {
		t.Fatal("scoped :untag gate")
	}
	if !p.CanReadArchive(libA, "ready", []Label{real}) {
		t.Fatal("real label replaced :untag")
	}
	if p.CanReadArchive(libA, "ready", []Label{real, untag}) {
		t.Fatal("all labels must be visible")
	}
	p.Rules = []LabelRule{{NamespaceID: &untag.NamespaceID, Effect: "allow"}, {LibraryID: &libB, LabelID: &untag.LabelID, Effect: "deny"}}
	if !p.LabelVisible(libA, untag.LabelID, untag.NamespaceID) || p.LabelVisible(libB, untag.LabelID, untag.NamespaceID) {
		t.Fatal("global namespace allow overridden only by scoped deny")
	}
}

func TestSQLComposition(t *testing.T) {
	p := policy(RoleManager, true)
	p.Libraries[libB] = LibraryScope{libB, false, false}
	p.Gates = []LabelGate{{NamespaceID: ptr(int64(90))}}
	p.Rules = []LabelRule{{LabelID: ptr(int64(302)), Effect: "allow"}, {NamespaceID: ptr(int64(91)), Effect: "deny"}}
	f := BuildArchiveSQL(p, nil, false, 5)
	for _, frag := range []string{"a.status = 'ready'", "a.library_id = $5::uuid", " OR ", "NOT EXISTS", "JOIN qi.labels l", "l.namespace_id = ANY(", "l.id = ANY(", " AND EXISTS (", "al.archive_id = a.id"} {
		if !strings.Contains(f.SQL, frag) {
			t.Fatalf("missing %q in %s", frag, f.SQL)
		}
	}
	if strings.Contains(f.SQL, "302") || strings.Contains(f.SQL, libA.String()) {
		t.Fatal("inlined values")
	}
	seen := regexp.MustCompile(`\$\d+`).FindAllString(f.SQL, -1)
	if len(seen) != len(f.Args) {
		t.Fatalf("%v vs %v", seen, f.Args)
	}
	for i := range f.Args {
		key := fmt.Sprintf("$%d", i+5)
		found := false
		for _, s := range seen {
			if s == key {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %s", key)
		}
	}
	if f.Args[0] != libA || !reflect.DeepEqual(f, BuildArchiveSQL(p, nil, false, 5)) {
		t.Fatal("unstable compilation")
	}
	m := BuildArchiveSQL(p, nil, true, 1)
	if len(m.Args) == 0 || m.Args[0] != libA || strings.Contains(m.SQL, " AND EXISTS (") {
		t.Fatal("manage scope")
	}
	v := BuildVisibleLabelsSQL(p, nil, 5)
	if !strings.Contains(v.SQL, f.SQL) || !strings.Contains(v.SQL, "vl.label_id = l.id") || !reflect.DeepEqual(v.Args, f.Args) {
		t.Fatal("labels not constrained by archive predicate")
	}
	admin := policy(RoleAdmin, true)
	a := BuildArchiveSQL(admin, []uuid.UUID{libB}, true, 7)
	if a.SQL != "a.status = 'ready' AND a.library_id = ANY($7::uuid[])" || len(a.Args) != 1 {
		t.Fatal(a)
	}
	for _, f := range []CompiledFilter{BuildArchiveSQL(admin, []uuid.UUID{}, false, 1), BuildArchiveSQL(p, []uuid.UUID{libB}, true, 1), BuildArchiveSQL(policy(RoleUser, true), nil, true, 1), BuildArchiveSQL(UserPolicy{}, nil, false, 1), BuildVisibleLabelsSQL(p, []uuid.UUID{uuid.Nil}, 1), BuildVisibleLabelsSQL(admin, nil, 0)} {
		if !f.AlwaysFalse || f.SQL != "FALSE" || len(f.Args) > 0 {
			t.Fatal(f)
		}
	}
}

// NITOLD_AUTHZ_TEST_PG=1 runs against a throwaway Unix-socket-only cluster. No
// developer DSN, container or existing service is used.
func TestPostgresPolicy(t *testing.T) {
	if os.Getenv("NITOLD_AUTHZ_TEST_PG") != "1" {
		t.Skip("set NITOLD_AUTHZ_TEST_PG=1 to run with local PostgreSQL binaries")
	}
	ctx := context.Background()
	run := func(cmd string, args ...string) {
		t.Helper()
		if out, err := exec.Command(cmd, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, out)
		}
	}
	data := filepath.Join(t.TempDir(), "pg")
	run("initdb", "-D", data, "-U", "postgres", "--auth=trust", "--no-locale", "-E", "UTF8")
	run("pg_ctl", "-D", data, "-l", filepath.Join(data, "test.log"), "-o", "-c listen_addresses='' -k .", "-w", "start")
	t.Cleanup(func() { run("pg_ctl", "-D", data, "-m", "immediate", "-w", "stop") })
	run("psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", data, "-U", "postgres", "-d", "postgres", "-f", "../../docs/architecture/schema.postgres.sql", "-f", "../../tests/sql/verify_baseline.sql", "-c", "ALTER ROLE qi_app LOGIN")
	pool, err := pg.NewPool(ctx, "host='"+data+"' dbname=postgres user=qi_app sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	l := NewLoader(pool)
	checkErr := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(stmt string, dest any, args ...any) {
		t.Helper()
		checkErr(pool.QueryRow(ctx, stmt, args...).Scan(dest))
	}
	execSQL := func(stmt string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, stmt, args...); checkErr(err) }
	var admin, alice, mgr, grp, lib uuid.UUID
	var rating, r18, comedy, untag int64
	scalar(`SELECT id FROM qi.users WHERE login_key='admin'`, &admin)
	scalar(`SELECT id FROM qi.users WHERE login_key='alice'`, &alice)
	scalar(`SELECT id FROM qi.users WHERE login_key='mgr'`, &mgr)
	scalar(`SELECT id FROM qi.groups`, &grp)
	scalar(`SELECT id FROM qi.libraries`, &lib)
	scalar(`SELECT id FROM qi.namespaces WHERE name_key='rating'`, &rating)
	scalar(`SELECT id FROM qi.labels WHERE normalized_key='rating:r18'`, &r18)
	scalar(`SELECT id FROM qi.labels WHERE normalized_key=':comedy'`, &comedy)
	scalar(`SELECT id FROM qi.labels WHERE normalized_key=':untag'`, &untag)
	load := func(id uuid.UUID) *UserPolicy { t.Helper(); p, err := l.Load(ctx, id); checkErr(err); return p }
	check := func(p *UserPolicy, visible bool) {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT al.label_id,l.namespace_id FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id`)
		checkErr(err)
		labels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Label])
		checkErr(err)
		if got := p.CanReadArchive(lib, "ready", labels); got != visible {
			t.Fatalf("evaluator visible=%t, want %t", got, visible)
		}
		f := BuildArchiveSQL(*p, []uuid.UUID{lib}, false, 1)
		var got bool
		scalar(`SELECT EXISTS (SELECT 1 FROM qi.archives a WHERE `+f.SQL+`)`, &got, f.Args...)
		if got != visible {
			t.Fatalf("SQL visible=%t, want %t: %s %v", got, visible, f.SQL, f.Args)
		}
		f = BuildVisibleLabelsSQL(*p, []uuid.UUID{lib}, 1)
		var count int
		scalar(`SELECT count(*) FROM qi.labels l WHERE `+f.SQL, &count, f.Args...)
		want := 0
		if visible {
			want = len(labels)
		}
		if count != want {
			t.Fatalf("label cloud count=%d want %d", count, want)
		}
	}
	check(load(admin), true)
	check(load(mgr), true)
	check(load(alice), false)
	user, group := Principal{UserID: &alice}, Principal{GroupID: &grp}
	allow := LabelRule{LibraryID: &lib, LabelID: &r18, Effect: "allow"}
	deny := LabelRule{NamespaceID: &rating, Effect: "deny"}
	if err := l.AddLabelRule(ctx, mgr, user, allow); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("manager changed ACL: %v", err)
	}
	checkErr(l.AddLabelRule(ctx, admin, user, allow))
	check(load(alice), true)
	checkErr(l.AddLabelRule(ctx, admin, group, deny))
	check(load(alice), false)
	check(load(mgr), true)
	checkErr(l.RemoveLabelRule(ctx, admin, group, deny))
	check(load(alice), true)
	execSQL(`UPDATE qi.libraries SET default_label_visible=false`)
	check(load(alice), false)
	checkErr(l.AddLabelRule(ctx, admin, group, LabelRule{LabelID: &comedy, Effect: "allow"}))
	check(load(alice), true)
	// A namespace gate continues to match labels created after snapshot loading.
	execSQL(`UPDATE qi.libraries SET default_label_visible=true`)
	gate := LabelGate{LibraryID: &lib, NamespaceID: &rating}
	checkErr(l.AddLabelGate(ctx, admin, gate))
	p := load(alice)
	check(p, true)
	execSQL(`INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key) VALUES($1,'rating','Later','later')`, rating)
	execSQL(`INSERT INTO qi.archive_labels(archive_id,label_id) SELECT a.id,l.id FROM qi.archives a CROSS JOIN qi.labels l WHERE l.name_key='later'`)
	check(p, false)
	checkErr(l.RemoveLabelGate(ctx, admin, gate))
	check(load(alice), true)
	gate = LabelGate{LabelID: &untag}
	checkErr(l.AddLabelGate(ctx, admin, gate))
	p = load(alice)
	execSQL(`DELETE FROM qi.archive_labels`)
	check(p, false)
	execSQL(`INSERT INTO qi.archive_labels(archive_id,label_id) SELECT id,$1 FROM qi.archives`, comedy)
	check(p, true)
	checkErr(l.RevokeLibrary(ctx, admin, lib, group))
	check(load(alice), false)
	checkErr(l.GrantLibrary(ctx, admin, lib, user, false))
	check(load(alice), true)
	checkErr(l.GrantLibrary(ctx, admin, lib, group, true))
	checkErr(l.GrantLibrary(ctx, admin, lib, user, false))
	execSQL(`UPDATE qi.users SET role='manager' WHERE id=$1`, alice)
	if !load(alice).HasLibraryManage(lib) {
		t.Fatal("group can_manage must union with user grant")
	}
	execSQL(`UPDATE qi.users SET status='disabled' WHERE id=$1`, alice)
	if p, err := l.Load(ctx, alice); p != nil || !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("inactive load: %v, %v", p, err)
	}
}
