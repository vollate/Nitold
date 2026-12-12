package search

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/catalog/readmodel"
)

type categoryDef struct {
	ID, LibraryID uuid.UUID
	Kind          string
	AST           []byte
	Version       *int
	RowVersion    int64
}
type resolver func(string) ([]categoryDef, error)

// CompileExpr produces a parameterized predicate for aliases a,r,s,p. It does not
// grant access: callers MUST also apply BuildArchiveSQL. Category references
// require transaction-scoped resolution and are disallowed in stored queries.
func CompileExpr(expr Expr, start int) (authz.CompiledFilter, error) {
	return compileExpr(expr, start, nil)
}
func compileExpr(expr Expr, start int, resolve resolver) (authz.CompiledFilter, error) {
	var f authz.CompiledFilter
	if start < 1 {
		return f, ErrInvalidOptions
	}
	root, err := checked(expr)
	if err != nil {
		return f, err
	}
	c := compiler{start: start, resolve: resolve}
	sql, err := c.expr(root)
	if err != nil {
		return f, err
	}
	f.SQL = sql
	f.Args = c.args
	return f, nil
}

type compiler struct {
	start    int
	args     []any
	resolve  resolver
	expanded int
}

func (c *compiler) bind(v any) string {
	c.args = append(c.args, v)
	return fmt.Sprintf("$%d", c.start+len(c.args)-1)
}
func (c *compiler) expr(n node) (string, error) {
	switch n.Op {
	case "all":
		return "TRUE", nil
	case "and", "or":
		l, err := c.expr(n.Args[0])
		if err != nil {
			return "", err
		}
		r, err := c.expr(n.Args[1])
		if err != nil {
			return "", err
		}
		return "(" + l + " " + strings.ToUpper(n.Op) + " " + r + ")", nil
	case "not":
		p, err := c.expr(n.Args[0])
		return "(NOT (" + p + "))", err
	case "term":
		return c.term(TermExpr{n.Kind, n.Value})
	}
	return "", ErrInvalidQuery
}

var escapeLike = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Replace in one pass: a wildcard '?' becomes SQL '_', but a literal '_' is escaped.
var labelLike = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `*`, `%`, `?`, `_`)

func pattern(v string) string { return "%" + escapeLike.Replace(v) + "%" }
func (c *compiler) term(t TermExpr) (string, error) {
	switch t.Kind {
	case New, Unread, Favorite:
		p := map[Kind]string{New: readmodel.IsNew, Unread: "(" + readmodel.ReadStatus + "='unread')", Favorite: readmodel.IsFavorite}[t.Kind]
		return "(" + p + " = " + c.bind(t.Value == "true") + ")", nil
	case Pages, Read:
		col := "r.page_count"
		if t.Kind == Read {
			col = "coalesce(p.current_page, 0)"
		}
		op, n, err := comparison(t.Value)
		if err != nil {
			return "", err
		}
		return col + op + c.bind(n) + "::bigint", nil
	case Label:
		if t.Value == ":untag" {
			return "a.is_untagged", nil
		}
		op := "="
		v := t.Value
		if strings.ContainsAny(v, "*?") {
			op = " LIKE "
			v = labelLike.Replace(v)
		}
		k := op + c.bind(v)
		return `EXISTS(SELECT FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id WHERE al.archive_id=a.id AND NOT l.is_system AND (l.normalized_key` + k + ` OR EXISTS(SELECT FROM qi.label_aliases x WHERE x.label_id=l.id AND x.normalized_key` + k + `)))`, nil
	case Text, Phrase, Title:
		p := "a.title_sort LIKE " + c.bind(pattern(catalog.NormalizeKey(t.Value)))
		if t.Kind != Title {
			p += " OR a.description ILIKE " + c.bind(pattern(t.Value))
		}
		if t.Kind == Text {
			p += " OR a.search_document @@ plainto_tsquery('simple'," + c.bind(t.Value) + ")"
		}
		return "(" + p + ")", nil
	case Category:
		if c.resolve == nil {
			return "", ErrInvalidQuery
		}
		defs, err := c.resolve(t.Value)
		if err != nil {
			return "", err
		}
		// A repeated name can resolve to many definitions across libraries. Bound
		// the total expansion as well as the size of each individual stored AST.
		c.expanded += len(defs)
		if c.expanded > 128 {
			return "", ErrInvalidQuery
		}
		parts := []string{"FALSE"}
		for _, d := range defs {
			id := c.bind(d.ID)
			guard := `EXISTS(SELECT FROM qi.categories c WHERE c.id=` + id + ` AND c.library_id=a.library_id AND c.row_version=` + c.bind(d.RowVersion) + ` AND ` + categoryVisible + `)`
			var pred string
			if d.Kind == "static" {
				pred = `EXISTS(SELECT FROM qi.category_archives ca WHERE ca.category_id=` + id + ` AND ca.archive_id=a.id)`
			} else {
				if d.Version == nil || *d.Version != 1 {
					return "", ErrInvalidQuery
				}
				e, err := UnmarshalAST(d.AST)
				if err != nil {
					return "", err
				}
				var b budget
				root, err := b.encode(e, 0)
				if err != nil || root.hasCategory() {
					return "", ErrInvalidQuery
				}
				c.expanded += b.nodes - 1
				if c.expanded > 128 {
					return "", ErrInvalidQuery
				}
				pred, err = c.expr(root)
				if err != nil {
					return "", err
				}
			}
			parts = append(parts, "("+guard+" AND "+pred+")")
		}
		return "(" + strings.Join(parts, " OR ") + ")", nil
	}
	return "", ErrInvalidQuery
}

const categoryVisible = `((c.visibility='personal' AND c.owner_user_id=qi.current_user_id()) OR (c.visibility<>'personal' AND c.enabled))`

func categoryResolver(ctx context.Context, tx pgx.Tx, p authz.UserPolicy, lib *uuid.UUID) resolver {
	return func(value string) ([]categoryDef, error) {
		cond := "c.name_key=$1"
		var key any = catalog.NormalizeKey(value)
		if id, err := uuid.Parse(value); err == nil {
			key = id
			cond = "c.id=$1"
		}
		args := []any{key}
		if lib != nil {
			if !p.HasLibraryRead(*lib) {
				return nil, nil
			}
			cond += " AND c.library_id=$2"
			args = append(args, *lib)
		} else if p.Role != authz.RoleAdmin || p.Status != "active" {
			ids := slices.Collect(maps.Keys(p.Libraries))
			cond += " AND c.library_id=ANY($2::uuid[])"
			args = append(args, ids)
		}
		rows, err := tx.Query(ctx, `SELECT c.id,c.library_id,c.kind,c.query_ast,c.query_schema_version,c.row_version FROM qi.categories c WHERE `+categoryVisible+" AND "+cond+" ORDER BY c.id LIMIT 129", args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[categoryDef])
	}
}
