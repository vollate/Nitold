package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/storage/pg"
)

var ErrInvalidOptions = errors.New("invalid search options")

type Options struct {
	Q             string
	LibraryID     *uuid.UUID
	Sort, Order   string
	Limit, Offset int
	Cursor        string
}
type Result struct {
	Total      int64                    `json:"total"`
	Items      []catalog.ArchiveSummary `json:"items"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}
type Service struct {
	pool      *pgxpool.Pool
	cursorKey []byte
}

// NewService retains the M1 offset-only constructor.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }
func NewServiceWithCursorKey(pool *pgxpool.Pool, key []byte) *Service {
	return &Service{pool: pool, cursorKey: bytes.Clone(key)}
}
func compile(p authz.UserPolicy, o Options) (string, []any, error) {
	ast, err := Parse(o.Q)
	if err != nil {
		return "", nil, err
	}
	return query(p, o, ast.Root, nil, nil)
}
func pageSize(o Options) int {
	if o.Limit == 0 {
		return 24
	}
	return o.Limit
}

type sortSpec struct{ column, sqlType string }

var sorts = map[string]sortSpec{
	"updated_at": {"a.updated_at", "timestamptz"}, "created_at": {"a.created_at", "timestamptz"},
	"page_count": {"r.page_count", "integer"}, "title": {"a.title_sort", "text"}, "last_read_at": {"s.last_read_at", "timestamptz"},
	// A stable shuffle per user: random() would reshuffle on every page and cursor seek.
	"random": {"hashtextextended(a.id::text, (SELECT hashtext(qi.current_user_id()::text)))", "bigint"},
}

func (o Options) validate() error {
	if _, ok := sorts[o.Sort]; o.Sort != "" && !ok {
		return ErrInvalidOptions
	}
	if o.Order != "" && o.Order != "asc" && o.Order != "desc" {
		return ErrInvalidOptions
	}
	if pageSize(o) < 1 || pageSize(o) > 100 || o.Offset < 0 || o.Cursor != "" && o.Offset != 0 {
		return ErrInvalidOptions
	}
	return nil
}
func query(p authz.UserPolicy, o Options, expr Expr, after *cursor, resolve resolver) (string, []any, error) {
	if err := o.validate(); err != nil {
		return "", nil, err
	}
	scope := cursorScope(p.UserID, o)
	sort := sorts[scope.Sort]
	dir := " DESC"
	if scope.Order == "asc" {
		dir = " ASC"
	}
	var libs []uuid.UUID
	if o.LibraryID != nil {
		libs = []uuid.UUID{*o.LibraryID}
	}
	f := authz.BuildArchiveSQL(p, libs, false, 1)
	cond, err := compileExpr(expr, len(f.Args)+1, resolve)
	if err != nil {
		return "", nil, err
	}
	args := append(f.Args, cond.Args...)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	seek := ""
	if after != nil {
		op := ">"
		if scope.Order == "desc" {
			op = "<"
		}
		id := bind(after.LastID)
		if after.LastSortVal == nil {
			seek = " WHERE sort_key IS NULL AND id" + op + id
		} else {
			val := bind(*after.LastSortVal) + "::text::" + sort.sqlType
			seek = " WHERE (sort_key,id)" + op + "(" + val + "," + id + ") OR sort_key IS NULL"
		}
	}
	order := "sort_key" + dir + " NULLS LAST,id" + dir
	// matched defines the ACL-filtered total before the seek. Hydrate only
	// page-sized results, retaining the DB's exact sort values for the next seek.
	sql := `WITH matched AS MATERIALIZED (
 SELECT a.id,` + sort.column + ` AS sort_key FROM qi.archives a ` + readmodel.RevisionJoin + readmodel.StateJoin + readmodel.ProgressJoin + `
 WHERE ` + f.SQL + ` AND ` + cond.SQL + `), page AS (
 SELECT * FROM matched ` + seek + ` ORDER BY ` + order + ` LIMIT (` + bind(pageSize(o)) + `::integer+1) OFFSET ` + bind(o.Offset) + `)
 SELECT (SELECT count(*) FROM matched),coalesce(jsonb_agg(to_jsonb(item)-'sort_key' ORDER BY ` + order + `),'[]'),
 coalesce(jsonb_agg(sort_key::text ORDER BY ` + order + `),'[]') FROM (
 SELECT page.sort_key,` + readmodel.SummaryColumns + ` FROM page JOIN qi.archives a ON a.id=page.id ` + readmodel.RevisionJoin + readmodel.StateJoin + readmodel.ProgressJoin + `) item`
	return sql, args, nil
}
func (s *Service) Search(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, o Options) (out Result, err error) {
	if p == nil || userID != p.UserID || p.Status != "active" {
		return out, pgx.ErrNoRows
	}
	if len(o.Q) > 4096 {
		return out, ErrInvalidQuery
	}
	scope := cursorScope(userID, o)
	var after *cursor
	if o.Cursor != "" {
		after, err = decodeCursor(s.cursorKey, o.Cursor, scope)
		if err != nil {
			return out, err
		}
	}
	if err = o.validate(); err != nil {
		return out, err
	}
	ast, err := Parse(o.Q)
	if err != nil {
		return out, err
	}
	err = pg.WithUserReadTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		var e error
		out, e = s.run(ctx, tx, p, o, ast.Root, after)
		return e
	})
	return
}

// CategoryPageTx evaluates a category in the caller's already user-scoped
// transaction, rechecking category visibility at execution. Used for dynamic lists.
func (s *Service) CategoryPageTx(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, lib, id uuid.UUID, limit, offset int) (Result, error) {
	if p == nil || p.Status != "active" || !p.HasLibraryRead(lib) {
		return Result{}, pgx.ErrNoRows
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT true WHERE qi.current_user_id()=$1`, p.UserID).Scan(&ok); err != nil {
		return Result{}, err
	}
	o := Options{Q: "category:" + id.String(), LibraryID: &lib, Limit: limit, Offset: offset}
	return s.run(ctx, tx, p, o, TermExpr{Category, id.String()}, nil)
}
func (s *Service) run(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, o Options, e Expr, after *cursor) (out Result, err error) {
	sql, args, err := query(*p, o, e, after, categoryResolver(ctx, tx, *p, o.LibraryID))
	if err != nil {
		return out, err
	}
	var keys []*string
	if err := tx.QueryRow(ctx, sql, args...).Scan(&out.Total, &out.Items, &keys); err != nil {
		return out, err
	}
	n := pageSize(o)
	if len(out.Items) > n {
		out.Items = out.Items[:n]
		if len(s.cursorKey) > 0 {
			out.NextCursor = encodeCursor(s.cursorKey, cursor{cursorScope(p.UserID, o), keys[n-1], out.Items[n-1].ID})
		}
	}
	for i := range out.Items {
		out.Items[i].CanManage = p.HasLibraryManage(out.Items[i].LibraryID)
	}
	return out, nil
}

// Autocomplete reuses catalog's ACL-scoped canonical/alias prefix and counts.
func (s *Service) Autocomplete(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string) ([]catalog.LabelDTO, error) {
	return s.SuggestLabels(ctx, userID, p, libraryID, prefix, 100)
}
func (s *Service) SuggestLabels(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string, limit int) ([]catalog.LabelDTO, error) {
	if p == nil || p.UserID != userID || p.Status != "active" {
		return nil, pgx.ErrNoRows
	}
	return catalog.NewService(s.pool, authz.NewLoader(s.pool), auth.ErrForbidden).SuggestLabels(ctx, p, libraryID, prefix, limit)
}
