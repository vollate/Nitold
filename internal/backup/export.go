package backup

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/search"
)

func Counts(ctx context.Context, tx pgx.Tx) (v Stats, err error) {
	err = tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM qi.libraries),(SELECT count(*) FROM qi.archives),
 (SELECT count(*) FROM qi.labels),(SELECT count(*) FROM qi.categories),(SELECT count(*) FROM qi.users),(SELECT count(*) FROM qi.groups)`).Scan(&v.Libraries, &v.Archives, &v.Labels, &v.Categories, &v.Users, &v.Groups)
	return
}

// Each projection below is an allowlist paired with a concrete wire type.
// Never select whole table rows (including via row_to_json).
func project[T any](batch *pgx.Batch, dest *[]T, sql string, args ...any) {
	batch.Queue(sql, args...).Query(func(rows pgx.Rows) error {
		var err error
		*dest, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T])
		return err
	})
}

const archiveFrom = ` FROM qi.archives a LEFT JOIN qi.archive_revisions r ON r.id=a.active_revision_id AND r.archive_id=a.id
 LEFT JOIN LATERAL (SELECT object_key FROM qi.archive_locations WHERE archive_id=a.id AND revision_id IS NOT DISTINCT FROM a.active_revision_id
 ORDER BY available DESC,is_primary DESC,id LIMIT 1) x ON true
 WHERE ($1::uuid IS NULL OR a.library_id=$1) ORDER BY a.id`
const archiveLabelFrom = ` FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id WHERE al.archive_id=a.id`
const categorySQL = `SELECT c.id,c.library_id,u.login_key,c.visibility,c.kind,c.name,c.enabled,c.query_ast,
 ARRAY(SELECT archive_id FROM qi.category_archives WHERE category_id=c.id ORDER BY position,archive_id)
 FROM qi.categories c LEFT JOIN qi.users u ON u.id=c.owner_user_id WHERE ($1::uuid IS NULL OR c.library_id=$1) ORDER BY c.id`
const principals = ` LEFT JOIN qi.users u ON u.id=t.user_id LEFT JOIN qi.groups g ON g.id=t.group_id`
const targets = ` LEFT JOIN qi.labels l ON l.id=t.label_id LEFT JOIN qi.namespaces n ON n.id=t.namespace_id`
const policyScope = ` WHERE ($1::uuid IS NULL OR t.library_id IS NULL OR t.library_id=$1) ORDER BY t.id`

func queryText(cats []Category) error {
	for i, c := range cats {
		if c.Kind == "dynamic" {
			expr, err := search.UnmarshalAST(c.QueryAST)
			if err != nil {
				return err
			}
			cats[i].QueryText = search.FormatExpr(expr)
		}
	}
	return nil
}

func Nitold(ctx context.Context, tx pgx.Tx, lib *uuid.UUID, personal bool, at time.Time) (Document, error) {
	d := Document{SchemaVersion: 1, ExportedAt: at.UTC(), IncludePersonal: personal}
	var b pgx.Batch
	project(&b, &d.Libraries, `SELECT id,name,root_path,default_label_visible,auto_timestamp_new_archives FROM qi.libraries WHERE ($1::uuid IS NULL OR id=$1) ORDER BY id`, lib)
	project(&b, &d.Namespaces, `SELECT id,name,name_key FROM qi.namespaces ORDER BY id`)
	project(&b, &d.Labels, `SELECT l.id,n.name,l.name,l.normalized_key,l.is_system FROM qi.labels l JOIN qi.namespaces n ON n.id=l.namespace_id ORDER BY l.id`)
	project(&b, &d.LabelAliases, `SELECT label_id,namespace_key,name_key,normalized_key FROM qi.label_aliases ORDER BY normalized_key`)
	project(&b, &d.Archives, `SELECT a.id,a.library_id,a.title,a.description,a.source_url,a.cover_page_no,a.created_at,a.updated_at,
 r.format,encode(r.source_sha256,'hex'),x.object_key,ARRAY(SELECT l.normalized_key`+archiveLabelFrom+` ORDER BY l.normalized_key)`+archiveFrom, lib)
	project(&b, &d.Categories, categorySQL, lib)
	project(&b, &d.Groups, `SELECT g.id,g.name_key,g.display_name,ARRAY(SELECT u.login_key FROM qi.group_members m JOIN qi.users u ON u.id=m.user_id WHERE m.group_id=g.id ORDER BY u.login_key) FROM qi.groups g ORDER BY g.id`)
	project(&b, &d.LibraryGrants, `SELECT t.library_id,u.login_key,g.name_key,t.can_manage FROM qi.library_grants t`+principals+policyScope, lib)
	project(&b, &d.LabelGates, `SELECT t.library_id,l.normalized_key,n.name_key FROM qi.label_gates t`+targets+policyScope, lib)
	project(&b, &d.LabelRules, `SELECT t.library_id,l.normalized_key,n.name_key,u.login_key,g.name_key,t.effect FROM qi.label_rules t`+targets+principals+policyScope, lib)
	if personal {
		d.Personal = &Personal{}
		personalQueries(&b, d.Personal, lib)
	}
	if err := tx.SendBatch(ctx, &b).Close(); err != nil {
		return Document{}, err
	}
	return d, queryText(d.Categories)
}

func personalQueries(b *pgx.Batch, p *Personal, lib *uuid.UUID) {
	const scope = ` JOIN qi.users u ON u.id=t.user_id JOIN qi.archives a ON a.id=t.archive_id
 WHERE ($1::uuid IS NULL OR a.library_id=$1) ORDER BY u.login_key,t.archive_id`
	project(b, &p.Favorites, `SELECT u.login_key,t.archive_id FROM qi.user_favorites t`+scope, lib)
	project(b, &p.Bookmarks, `SELECT u.login_key,t.archive_id,t.page_no,t.note FROM qi.user_bookmarks t`+scope+`,t.page_no,t.id`, lib)
	project(b, &p.Notes, `SELECT u.login_key,t.archive_id,t.body FROM qi.user_notes t`+scope, lib)
	// Progress is archive-level on the wire. Keep state-only read statuses,
	// including archives without progress on their active revision.
	project(b, &p.Progress, `WITH pages AS (SELECT p.user_id,p.archive_id,p.current_page,p.furthest_page FROM qi.user_revision_progress p
 JOIN qi.archives a ON a.id=p.archive_id AND a.active_revision_id=p.revision_id),
 t AS (SELECT user_id,archive_id,p.current_page,p.furthest_page,coalesce(s.read_status,'unread') AS status FROM qi.user_archive_state s FULL JOIN pages p USING(user_id,archive_id))
 SELECT u.login_key,t.archive_id,t.current_page,t.furthest_page,t.status FROM t`+scope, lib)
}
