package integration

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/authz"
)

// Start with the canonical verifier fixtures: Lib A contains one published
// comedy + rating:r18 archive. Alice is a reader, mgr can manage A and see r18.
func testACL(t *testing.T, p *pgxpool.Pool) {
	ctx := t.Context()
	query := func(dst any, q string, args ...any) { t.Helper(); check(t, p.QueryRow(ctx, q, args...).Scan(dst)) }
	exec := func(q string, args ...any) { t.Helper(); _, err := p.Exec(ctx, q, args...); check(t, err) }
	var admin, mgr, user, group, a, b uuid.UUID
	query(&admin, `SELECT id FROM qi.users WHERE role='admin'`)
	query(&mgr, `SELECT id FROM qi.users WHERE role='manager'`)
	query(&user, `SELECT id FROM qi.users WHERE role='user'`)
	query(&group, `SELECT id FROM qi.groups WHERE name_key='readers'`)
	query(&a, `SELECT id FROM qi.libraries`)
	query(&b, `INSERT INTO qi.libraries(name,default_label_visible) VALUES('strict',false) RETURNING id`)
	l := authz.NewLoader(p)
	readers := authz.Principal{GroupID: &group}
	check(t, l.GrantLibrary(ctx, admin, b, readers, false))
	check(t, l.GrantLibrary(ctx, admin, b, authz.Principal{UserID: &mgr}, false))
	var normal, gore, untag int64
	query(&normal, `SELECT id FROM qi.labels WHERE normalized_key=':comedy'`)
	query(&untag, `SELECT id FROM qi.labels WHERE normalized_key=':untag'`)
	exec(`INSERT INTO qi.namespaces(name,name_key) VALUES('Content','content')`)
	query(&gore, `INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key) SELECT id,name_key,'Gore','gore' FROM qi.namespaces WHERE name_key='content' RETURNING id`)
	check(t, l.AddLabelRule(ctx, admin, readers, authz.LabelRule{LabelID: &gore, Effect: "deny"}))
	check(t, l.AddLabelRule(ctx, admin, readers, authz.LabelRule{LabelID: &normal, Effect: "allow"}))
	type archive struct{ id, lib uuid.UUID }
	archives := []archive{}
	var first uuid.UUID
	query(&first, `SELECT id FROM qi.archives`)
	archives = append(archives, archive{first, a})
	var changing uuid.UUID
	for _, lib := range []uuid.UUID{a, b} {
		for _, label := range []int64{0, normal, gore} {
			id := publishSample(t, p, lib)
			if label != 0 {
				exec(`INSERT INTO qi.archive_labels(archive_id,label_id) VALUES($1,$2)`, id, label)
			} else if lib == a {
				changing = id
			}
			archives = append(archives, archive{id, lib})
		}
	}
	checks := 0
	// For each policy, compare complete filtered result sets (including exclusion
	// of archives in the other library) with the independent per-archive evaluator.
	compare := func(wantChanging bool) {
		t.Helper()
		for _, uid := range []uuid.UUID{admin, mgr, user} {
			pol, err := l.Load(ctx, uid)
			check(t, err)
			if uid == mgr && (!pol.HasLibraryManage(a) || pol.HasLibraryManage(b)) {
				t.Fatal("manager grant mismatch")
			}
			for _, lib := range []uuid.UUID{a, b} {
				for _, manage := range []bool{false, true} {
					f := authz.BuildArchiveSQL(*pol, []uuid.UUID{lib}, manage, 1)
					rows, err := p.Query(ctx, `SELECT a.id FROM qi.archives a WHERE `+f.SQL, f.Args...)
					check(t, err)
					ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
					check(t, err)
					for _, ar := range archives {
						rows, err := p.Query(ctx, `SELECT l.id,l.namespace_id FROM qi.labels l JOIN qi.archive_labels al ON al.label_id=l.id WHERE al.archive_id=$1`, ar.id)
						check(t, err)
						labels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[authz.Label])
						check(t, err)
						goRead := pol.CanReadArchive(ar.lib, "ready", labels)
						if uid == user && ar.id == changing && goRead != wantChanging {
							t.Fatal("wrong :untag transition")
						}
						want := goRead
						if manage {
							want = pol.CanManageArchive(ar.lib, "ready", labels)
						}
						if slices.Contains(ids, ar.id) != (lib == ar.lib && want) {
							t.Fatalf("SQL/Go mismatch: role=%s lib=%v archive=%v manage=%t", pol.Role, lib, ar.id, manage)
						}
						checks++
					}
				}
			}
		}
	}
	compare(true)
	check(t, l.AddLabelGate(ctx, admin, authz.LabelGate{LabelID: &untag}))
	compare(false)
	exec(`INSERT INTO qi.archive_labels(archive_id,label_id) VALUES($1,$2)`, changing, normal)
	compare(true)
	t.Logf("%d read/manage SQL vs evaluator comparisons matched", checks)
}

func publishSample(t *testing.T, p *pgxpool.Pool, lib uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	var id, rid uuid.UUID
	check(t, p.QueryRow(ctx, `INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,'sample','sample') RETURNING id`, lib).Scan(&id))
	check(t, p.QueryRow(ctx, `INSERT INTO qi.archive_revisions(archive_id,revision_no,format,manifest_sha256,source_bytes,page_count,budget_checked) VALUES($1,1,'zip',decode(repeat('ab',32),'hex'),1,1,true) RETURNING id`, id).Scan(&rid))
	_, err := p.Exec(ctx, `INSERT INTO qi.archive_pages(archive_id,revision_id,page_no,source_member_key,media_type,width,height) VALUES($1,$2,1,'p','image/jpeg',1,1)`, id, rid)
	check(t, err)
	_, err = p.Exec(ctx, `SELECT qi.publish_revision($1,$2)`, id, rid)
	check(t, err)
	return id
}
