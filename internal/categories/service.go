package categories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/authz"
	"quic-image/internal/catalog"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/search"
	"quic-image/internal/storage/pg"
)

type Service struct {
	pool   *pgxpool.Pool
	loader *authz.Loader
	search *search.Service
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader, searcher *search.Service) *Service {
	return &Service{pool, loader, searcher}
}
func actor(user uuid.UUID, p *authz.UserPolicy) bool {
	return user != uuid.Nil && p != nil && p.UserID == user && p.Status == "active"
}
func canEdit(c Category, p *authz.UserPolicy) bool {
	if !p.HasLibraryRead(c.LibraryID) {
		return false
	}
	switch c.Visibility {
	case "personal":
		return c.OwnerUserID != nil && *c.OwnerUserID == p.UserID
	case "shared":
		return p.HasLibraryManage(c.LibraryID)
	case "global":
		return p.Role == authz.RoleAdmin
	}
	return false
}
func nameKey(name string) (string, error) {
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > 300 {
		return "", ErrInvalidInput
	}
	k := catalog.NormalizeKey(name)
	if k == "" {
		return "", ErrInvalidInput
	}
	return k, nil
}
func stored(kind, q string) (json.RawMessage, *int, error) {
	switch kind {
	case "static":
		if q == "" {
			return nil, nil, nil
		}
	case "dynamic":
		a, err := search.Parse(q)
		if err != nil || search.HasCategoryRef(a.Root) {
			return nil, nil, ErrInvalidInput
		}
		raw, err := search.MarshalAST(a.Root)
		v := 1
		return raw, &v, err
	}
	return nil, nil, ErrInvalidInput
}

const fields = `id,library_id,owner_user_id,visibility,kind,name,enabled,query_ast,query_schema_version,row_version,created_at`
const visible = `((visibility='personal' AND owner_user_id=qi.current_user_id()) OR (visibility<>'personal' AND enabled))`

func scan(row pgx.Row) (c Category, err error) {
	err = row.Scan(&c.ID, &c.LibraryID, &c.OwnerUserID, &c.Visibility, &c.Kind, &c.Name, &c.Enabled, &c.QueryAST, &c.QuerySchemaVersion, &c.RowVersion, &c.CreatedAt)
	return
}
func libraryScope(p *authz.UserPolicy) (bool, []uuid.UUID) {
	var ids []uuid.UUID
	for id := range p.Libraries {
		if p.HasLibraryRead(id) {
			ids = append(ids, id)
		}
	}
	return p.Status == "active" && p.Role == authz.RoleAdmin, ids
}
func category(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, id uuid.UUID, write bool) (Category, error) {
	admin, libs := libraryScope(p)
	sql := `SELECT ` + fields + ` FROM qi.categories WHERE id=$1 AND ($2 OR library_id=ANY($3::uuid[]))`
	args := []any{id, admin, libs}
	if write {
		var managed []uuid.UUID
		for _, lib := range libs {
			if p.HasLibraryManage(lib) {
				managed = append(managed, lib)
			}
		}
		sql += ` AND ((visibility='personal' AND owner_user_id=qi.current_user_id()) OR (visibility='global' AND $2) OR (visibility='shared' AND ($2 OR library_id=ANY($4::uuid[])))) FOR UPDATE`
		args = append(args, managed)
	} else {
		sql += " AND " + visible
	}
	return scan(tx.QueryRow(ctx, sql, args...))
}
func (s *Service) write(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, fn func(pgx.Tx, *authz.UserPolicy) error) error {
	if !actor(user, p) {
		return pgx.ErrNoRows
	}
	return s.writeAs(ctx, user, fn)
}

func (s *Service) writeAs(ctx context.Context, user uuid.UUID, fn func(pgx.Tx, *authz.UserPolicy) error) error {
	fresh, err := s.loader.Load(ctx, user)
	if err != nil {
		return err
	}
	err = pg.WithUserTx(ctx, s.pool, user, func(tx pgx.Tx) error { return fn(tx, fresh) })
	var db *pgconn.PgError
	if errors.As(err, &db) {
		switch db.Code {
		case "23505":
			return ErrVersionConflict
		case "23503":
			return pgx.ErrNoRows
		}
	}
	return err
}
func (s *Service) Create(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, in CreateInput) (out Category, err error) {
	key, err := nameKey(in.Name)
	if err != nil {
		return
	}
	raw, v, err := stored(in.Kind, in.Query)
	if err != nil {
		return
	}
	c := Category{LibraryID: in.LibraryID, Visibility: in.Visibility}
	switch in.Visibility {
	case "global":
	case "personal", "shared":
		c.OwnerUserID = &user
	default:
		return out, ErrInvalidInput
	}
	err = s.write(ctx, user, p, func(tx pgx.Tx, p *authz.UserPolicy) error {
		if !canEdit(c, p) {
			return pgx.ErrNoRows
		}
		var e error
		out, e = scan(tx.QueryRow(ctx, `INSERT INTO qi.categories(library_id,owner_user_id,visibility,kind,name,name_key,enabled,query_ast,query_schema_version) VALUES($1,$2,$3,$4,$5,$6,coalesce($7,true),$8,$9) RETURNING `+fields, in.LibraryID, c.OwnerUserID, in.Visibility, in.Kind, in.Name, key, in.Enabled, raw, v))
		if e != nil {
			return e
		}
		return hydrateEdit(ctx, tx, p, &out)
	})
	return
}
func (s *Service) Update(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, in UpdateInput) (out Category, err error) {
	if in.RowVersion < 1 {
		return out, ErrInvalidInput
	}
	err = s.write(ctx, user, p, func(tx pgx.Tx, p *authz.UserPolicy) error {
		c, err := category(ctx, tx, p, id, true)
		if err != nil {
			return err
		}
		if c.RowVersion != in.RowVersion {
			return ErrVersionConflict
		}
		if in.Name != nil {
			c.Name = *in.Name
		}
		key, err := nameKey(c.Name)
		if err != nil {
			return err
		}
		if in.Enabled != nil {
			c.Enabled = *in.Enabled
		}
		if in.Query != nil {
			if c.Kind != "dynamic" {
				return ErrInvalidInput
			}
			c.QueryAST, c.QuerySchemaVersion, err = stored(c.Kind, *in.Query)
			if err != nil {
				return err
			}
		}
		// Baseline RLS WITH CHECK requires the actor to own a changed shared row.
		// Shared ownership therefore follows its last metadata editor (not its readers).
		if c.Visibility == "shared" {
			c.OwnerUserID = &user
		}
		out, err = scan(tx.QueryRow(ctx, `UPDATE qi.categories SET name=$2,name_key=$3,enabled=$4,query_ast=$5,owner_user_id=$6,row_version=row_version+1 WHERE id=$1 AND row_version=$7 RETURNING `+fields, id, c.Name, key, c.Enabled, c.QueryAST, c.OwnerUserID, in.RowVersion))
		if err != nil {
			return err
		}
		return hydrateEdit(ctx, tx, p, &out)
	})
	return
}
func (s *Service) Delete(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) error {
	return s.write(ctx, user, p, func(tx pgx.Tx, p *authz.UserPolicy) error {
		if _, err := category(ctx, tx, p, id, true); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM qi.categories WHERE id=$1`, id)
		return err
	})
}

// members returns the exact same ACL + match predicate for counts and pages.
func members(c *Category, p *authz.UserPolicy) (from, where string, args []any, err error) {
	f := authz.BuildArchiveSQL(*p, []uuid.UUID{c.LibraryID}, false, 1)
	from = ` FROM qi.archives a ` + readmodel.RevisionJoin + readmodel.StateJoin
	args = f.Args
	// A read-only transaction is READ COMMITTED. Do not join new members to
	// the metadata of a category that was disabled or edited after lookup.
	args = append(args, c.ID, c.RowVersion)
	where = f.SQL + fmt.Sprintf(` AND EXISTS(SELECT FROM qi.categories WHERE id=$%d AND row_version=$%d AND `+visible+`)`, len(args)-1, len(args))
	if c.Kind == "static" {
		from += ` JOIN qi.category_archives ca ON ca.archive_id=a.id `
		where += fmt.Sprintf(" AND ca.category_id=$%d", len(args)-1)
		return
	}
	if c.QuerySchemaVersion == nil || *c.QuerySchemaVersion != 1 {
		return "", "", nil, ErrInvalidInput
	}
	e, err := search.UnmarshalAST(c.QueryAST)
	if err != nil {
		return "", "", nil, err
	}
	c.QueryText = search.FormatExpr(e)
	from += readmodel.ProgressJoin
	pred, err := search.CompileExpr(e, len(args)+1)
	if err != nil {
		return "", "", nil, err
	}
	return from, where + " AND " + pred.SQL, append(args, pred.Args...), nil
}
func (s *Service) List(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, lib *uuid.UUID) (out []Category, err error) {
	if !actor(user, p) || lib != nil && !p.HasLibraryRead(*lib) {
		return nil, pgx.ErrNoRows
	}
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		admin, libs := libraryScope(p)
		rows, e := tx.Query(ctx, `SELECT `+fields+` FROM qi.categories WHERE ($1 OR library_id=ANY($2::uuid[])) AND ($3::uuid IS NULL OR library_id=$3) AND `+visible+` ORDER BY name_key,id`, admin, libs, lib)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Category, error) { return scan(r) })
		if e != nil {
			return e
		}
		// Compile the stored predicates in Go but count exclusively in SQL. Send all
		// counts in one batch instead of a network round trip per category.
		batch := new(pgx.Batch)
		for i := range out {
			out[i].CanEdit = canEdit(out[i], p)
			from, where, args, e := members(&out[i], p)
			if e != nil {
				return e
			}
			batch.Queue(`SELECT count(*) `+from+` WHERE `+where, args...)
		}
		if batch.Len() > 0 {
			results := tx.SendBatch(ctx, batch)
			defer results.Close()
			for i := range out {
				if err := results.QueryRow().Scan(&out[i].ArchiveCount); err != nil {
					return err
				}
			}
			return results.Close()
		}
		return nil
	})
	return
}
func (s *Service) ListArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, limit, offset int) (out []catalog.ArchiveSummary, err error) {
	out, _, err = s.ArchivePage(ctx, user, p, id, limit, offset)
	return
}
func (s *Service) ArchivePage(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, limit, offset int) (out []catalog.ArchiveSummary, total int64, err error) {
	if !actor(user, p) {
		return nil, 0, pgx.ErrNoRows
	}
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, 0, ErrInvalidInput
	}
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		c, e := category(ctx, tx, p, id, false)
		if e != nil {
			return e
		}
		if c.Kind == "dynamic" {
			result, e := s.search.CategoryPageTx(ctx, tx, p, c.LibraryID, c.ID, limit, offset)
			out, total = result.Items, result.Total
			return e
		}
		from, where, args, e := members(&c, p)
		if e != nil {
			return e
		}
		if e = tx.QueryRow(ctx, `SELECT count(*) `+from+` WHERE `+where, args...).Scan(&total); e != nil {
			return e
		}
		sql := `SELECT to_jsonb(item)-'position' FROM (SELECT ` + readmodel.SummaryColumns + `,ca.position ` + from + readmodel.ProgressJoin + ` WHERE ` + where + fmt.Sprintf(` ORDER BY ca.position,a.id LIMIT $%d OFFSET $%d) item ORDER BY position,id`, len(args)+1, len(args)+2)
		rows, e := tx.Query(ctx, sql, append(args, limit, offset)...)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, pgx.RowTo[catalog.ArchiveSummary])
		for i := range out {
			out[i].CanManage = p.HasLibraryManage(out[i].LibraryID)
		}
		return e
	})
	return
}

func hydrateEdit(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, c *Category) error {
	c.CanEdit = canEdit(*c, p)
	from, where, args, err := members(c, p)
	if err != nil {
		return err
	}
	return tx.QueryRow(ctx, `SELECT count(*) `+from+` WHERE `+where, args...).Scan(&c.ArchiveCount)
}
