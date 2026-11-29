package authz

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
)

type CompiledFilter struct {
	SQL         string
	Args        []any
	AlwaysFalse bool
}

func none() CompiledFilter { return CompiledFilter{SQL: "FALSE", AlwaysFalse: true} }

type binder struct {
	start int
	args  []any
}

func (b *binder) param(arg any) string {
	b.args = append(b.args, arg)
	return fmt.Sprintf("$%d", b.start+len(b.args)-1)
}

// match emits only nonempty, non-null ID arrays: ANY never yields UNKNOWN.
func (b *binder) match(t targets) string {
	var parts []string
	if len(t.labels) > 0 {
		parts = append(parts, "l.id = ANY("+b.param(slices.Sorted(maps.Keys(t.labels)))+"::bigint[])")
	}
	if len(t.namespaces) > 0 {
		parts = append(parts, "l.namespace_id = ANY("+b.param(slices.Sorted(maps.Keys(t.namespaces)))+"::bigint[])")
	}
	if len(parts) == 0 {
		return "FALSE"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

const attached = "SELECT 1 FROM qi.archive_labels al JOIN qi.labels l ON l.id = al.label_id WHERE al.archive_id = a.id"

func (b *binder) library(id uuid.UUID, d bool, v visibility) string {
	clause := "a.library_id = " + b.param(id) + "::uuid"
	denied := b.match(v.denied)
	var blocked string
	if d {
		// denied OR (gated AND NOT allowed); no need to visit ordinary labels.
		gated := b.match(v.gated)
		if gated == "FALSE" && denied == "FALSE" {
			return clause
		}
		blocked = denied
		if gated != "FALSE" {
			blocked += " OR (" + gated + " AND NOT " + b.match(v.allowed) + ")"
		}
	} else {
		clause += " AND EXISTS (SELECT 1 FROM qi.archive_labels al WHERE al.archive_id = a.id)"
		blocked = "NOT (" + b.match(v.allowed) + " AND NOT " + denied + ")"
	}
	return clause + " AND NOT EXISTS (" + attached + " AND (" + blocked + "))"
}

// BuildArchiveSQL returns a WHERE predicate for qi.archives a. Catalog queries
// include ready archives only, even for admins. nil filter means unrestricted;
// a non-nil empty filter means no libraries. start is the first (1-based) bind.
func BuildArchiveSQL(p UserPolicy, libraryFilter []uuid.UUID, requireManage bool, start int) CompiledFilter {
	if start < 1 || (libraryFilter != nil && len(libraryFilter) == 0) {
		return none()
	}
	b := binder{start: start}
	sql := "a.status = 'ready'"
	if p.admin() {
		if libraryFilter != nil {
			sql += " AND a.library_id = ANY(" + b.param(libraryFilter) + "::uuid[])"
		}
	} else {
		if !p.scoped() || (requireManage && p.Role != RoleManager) {
			return none()
		}
		var ids []uuid.UUID
		for id, s := range p.Libraries {
			if requireManage && !s.CanManage || libraryFilter != nil && !slices.Contains(libraryFilter, id) {
				continue
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return none()
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		clauses := make([]string, 0, len(ids))
		for _, id := range ids {
			clauses = append(clauses, "("+b.library(id, p.Libraries[id].DefaultLabelVisible, p.visibility(id))+")")
		}
		sql += " AND (" + strings.Join(clauses, " OR ") + ")"
	}
	return CompiledFilter{SQL: sql, Args: b.args}
}

// BuildVisibleLabelsSQL returns a WHERE predicate for qi.labels l. A label must
// occur on at least one visible archive; an otherwise visible co-label cannot
// disclose a hidden archive. For counts, aggregate archive_labels joined to
// archives filtered with BuildArchiveSQL, never unfiltered global counts.
func BuildVisibleLabelsSQL(p UserPolicy, libraryFilter []uuid.UUID, start int) CompiledFilter {
	f := BuildArchiveSQL(p, libraryFilter, false, start)
	if !f.AlwaysFalse {
		f.SQL = "EXISTS (SELECT 1 FROM qi.archive_labels vl JOIN qi.archives a ON a.id = vl.archive_id WHERE vl.label_id = l.id AND " + f.SQL + ")"
	}
	return f
}
