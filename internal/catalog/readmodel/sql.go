// Package readmodel shares the catalog and search projections. All callers must
// apply BuildArchiveSQL and execute personal joins inside a user transaction.
package readmodel

const RevisionJoin = ` JOIN qi.archive_revisions r ON r.id=a.active_revision_id AND r.archive_id=a.id `
const StateJoin = ` LEFT JOIN qi.user_archive_state s ON s.archive_id=a.id AND s.user_id=qi.current_user_id() `
const ProgressJoin = ` LEFT JOIN qi.user_revision_progress p ON p.archive_id=a.id AND p.revision_id=r.id AND p.user_id=qi.current_user_id() `
const IsNew = `(s.seen_revision_id IS DISTINCT FROM a.active_revision_id)`
const ReadStatus = `coalesce(s.read_status,'unread')`
const IsFavorite = `EXISTS (SELECT 1 FROM qi.user_favorites uf WHERE uf.archive_id=a.id AND uf.user_id=qi.current_user_id())`
const SummaryColumns = `a.id,a.library_id,a.title,a.description,a.active_revision_id,r.format,r.page_count,a.cover_page_no,a.created_at,a.updated_at,a.is_untagged,
 ` + IsNew + ` AS is_new, ` + ReadStatus + ` AS read_status,p.current_page,p.furthest_page,
 (SELECT coalesce(jsonb_agg(to_jsonb(lb) ORDER BY lb.normalized_key),'[]') FROM (
 SELECT l.id,n.name AS namespace,l.name,l.normalized_key,l.is_system FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id
 JOIN qi.namespaces n ON n.id=l.namespace_id WHERE al.archive_id=a.id AND NOT l.is_system) lb) AS labels, ` + IsFavorite + ` AS is_favorite`
