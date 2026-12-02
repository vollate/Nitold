package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/auth"
	"quic-image/internal/authz"
	"quic-image/internal/catalog"
	"quic-image/internal/storage/pg"
)

// Count client statements, not wall-clock time or server-side trigger work.
// This pool is private to the single synchronous service call under test.
type labelQueryCount struct{ lookups, creates, deletes, inserts int }

func (c *labelQueryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	switch sql := d.SQL; {
	case strings.HasPrefix(sql, "DELETE FROM qi.archive_labels"):
		c.deletes++
	case strings.HasPrefix(sql, "INSERT INTO qi.archive_labels"):
		c.inserts++
	case strings.Contains(sql, "INSERT INTO qi.labels"):
		c.creates++
	case strings.Contains(sql, "FROM qi.label_aliases"):
		c.lookups++
	}
	return ctx
}
func (*labelQueryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestBatchLabelsSetBased(t *testing.T) {
	owner := os.Getenv("QI_TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("requires integration PostgreSQL")
	}
	ctx := t.Context()
	cfg, _ := database(t, owner, "")
	pool, err := pg.NewPool(ctx, cfg.DatabaseURL)
	check(t, err)
	defer pool.Close()
	var lib, actor uuid.UUID
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.libraries(name) VALUES('Shelf') RETURNING id`).Scan(&lib))
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name,role) VALUES('boss','Boss','admin') RETURNING id`).Scan(&actor))
	ids := make([]uuid.UUID, 200)
	for i := range ids {
		ids[i] = publishSample(t, pool, lib)
	}
	exec := func(sql string, args ...any) { t.Helper(); _, e := pool.Exec(ctx, sql, args...); check(t, e) }
	service := catalog.NewService(pool, authz.NewLoader(pool), auth.ErrForbidden)
	_, err = service.BatchUpdateLabels(ctx, actor, ids, []string{"old", "keep"}, nil)
	check(t, err)
	exec(`INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) SELECT id,'', 'alias-'||name_key FROM qi.labels WHERE normalized_key=ANY($1::text[])`, []string{":old", ":keep", ":untag"})
	trace := new(labelQueryCount)
	pc := pool.Config()
	pc.ConnConfig.Tracer = trace
	traced, err := pgxpool.NewWithConfig(ctx, pc)
	check(t, err)
	defer traced.Close()
	batch := catalog.NewService(traced, authz.NewLoader(traced), auth.ErrForbidden)
	// 200 x (50+50) inputs, including normalized duplicates, alias/canonical
	// overlap, a new shared namespace, a missing remove and remove-then-readd.
	add := []string{"alias-keep", "keep", "Artist:One", "artist:Two"}
	remove := []string{"alias-old", "old", "keep"}
	for len(add) < 50 {
		add = append(add, " ARTIST:ONE ")
	}
	for len(remove) < 50 {
		remove = append(remove, fmt.Sprintf("absent:%d", len(remove)))
	}
	n, err := batch.BatchUpdateLabels(ctx, actor, ids, add, remove)
	check(t, err)
	if n != 200 || *trace != (labelQueryCount{lookups: 2, creates: 1, deletes: 1, inserts: 1}) {
		t.Fatalf("updated=%d, label statements=%+v", n, trace)
	}
	assertCounts := func() {
		t.Helper()
		var correct, other, audits, missing int
		check(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE l.normalized_key IN (':keep','artist:one','artist:two') AND al.source='manual' AND al.added_by=$2),count(*) FILTER (WHERE l.normalized_key NOT IN (':keep','artist:one','artist:two')), (SELECT count(*) FROM qi.audit_events WHERE action='archive.batch_update'), (SELECT count(*) FROM qi.namespaces WHERE name_key='absent') FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id WHERE al.archive_id=ANY($1::uuid[])`, ids, actor).Scan(&correct, &other, &audits, &missing))
		if correct != 600 || other != 0 || audits != 2 || missing != 0 {
			t.Fatalf("expected 3 manual labels per archive and no missing-label creation: correct=%d other=%d audits=%d missing=%d", correct, other, audits, missing)
		}
	}
	assertCounts()
	for _, tc := range []struct{ add, remove []string }{{[]string{"bad", "alias-untag"}, []string{"keep"}}, {nil, []string{"keep", "alias-untag"}}} {
		n, err := batch.BatchUpdateLabels(ctx, actor, ids, tc.add, tc.remove)
		if n != 0 || !errors.Is(err, catalog.ErrSystemLabelImmutable) {
			t.Fatalf("system alias: %d, %v", n, err)
		}
	}
	assertCounts()
}
