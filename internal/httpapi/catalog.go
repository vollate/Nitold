package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog"
	"nitold/internal/storage/pg"
)

// Mutations lock the admin row through commit. Reads authorize and project
// data from the same read-only snapshot with the admin as the RLS actor.
func (a *API) adminTx(r *http.Request, fn func(pgx.Tx) error) error {
	ctx := r.Context()
	id := actor(r).User.ID
	withTx := pg.WithUserTx
	check := `SELECT true FROM qi.users WHERE id=$1 AND status='active' AND role='admin'`
	if readMethod(r) {
		withTx = pg.WithUserSnapshot
	} else {
		check += ` FOR SHARE`
	}
	return withTx(ctx, a.Pool, id, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, check, id).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrForbidden
		}
		if err != nil {
			return err
		}
		return fn(tx)
	})
}

func (a *API) group(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	var id uuid.UUID
	err := a.adminTx(r, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `INSERT INTO qi.groups(name_key,display_name) VALUES ($1,$2) RETURNING id`, catalog.NormalizeKey(in.Name), in.Name).Scan(&id)
	})
	if err != nil {
		return err
	}
	respond(w, 201, map[string]any{"id": id})
	return nil
}

func (a *API) member(w http.ResponseWriter, r *http.Request) error {
	group, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		User uuid.UUID `json:"user_id"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	err = a.adminTx(r, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `INSERT INTO qi.group_members(group_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, group, in.User)
		return err
	})
	return a.policyChanged(w, err)
}

func (a *API) library(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name           string           `json:"name"`
		RootPath       string           `json:"root_path"`
		DefaultVisible *bool            `json:"default_label_visible"`
		AutoTimestamp  patchField[bool] `json:"auto_timestamp_new_archives"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	var id uuid.UUID
	var autoTimestamp bool
	err := a.adminTx(r, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `INSERT INTO qi.libraries(name,default_label_visible,created_by,root_path,auto_timestamp_new_archives) VALUES($1,coalesce($2,true),$3,$4,coalesce($5,false)) RETURNING id,auto_timestamp_new_archives`, in.Name, in.DefaultVisible, actor(r).User.ID, in.RootPath, in.AutoTimestamp.value).Scan(&id, &autoTimestamp)
	})
	if err != nil {
		return err
	}
	a.Watcher.Reload()
	respond(w, 201, map[string]any{"id": id, "auto_timestamp_new_archives": autoTimestamp})
	return nil
}

type subject struct {
	User  *uuid.UUID `json:"user_id"`
	Group *uuid.UUID `json:"group_id"`
}

func (s subject) principal() authz.Principal {
	return authz.Principal{UserID: s.User, GroupID: s.Group}
}

type target struct {
	Library   *uuid.UUID `json:"library_id"`
	Label     *int64     `json:"label_id"`
	Namespace *int64     `json:"namespace_id"`
}

func (a *API) policyChanged(w http.ResponseWriter, err error) error {
	if err != nil {
		return err
	}
	a.Cache.InvalidateAllPolicies()
	w.WriteHeader(204)
	return nil
}

func (a *API) grant(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		subject
		Manage bool `json:"can_manage"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	return a.policyChanged(w, a.ACL.GrantLibrary(r.Context(), actor(r).User.ID, id, in.principal(), in.Manage))
}

func (a *API) gate(w http.ResponseWriter, r *http.Request) error {
	var in target
	if err := decode(w, r, &in); err != nil {
		return err
	}
	return a.policyChanged(w, a.ACL.AddLabelGate(r.Context(), actor(r).User.ID, authz.LabelGate{LibraryID: in.Library, LabelID: in.Label, NamespaceID: in.Namespace}))
}

func (a *API) rule(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		target
		subject
		Effect string `json:"effect"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	return a.policyChanged(w, a.ACL.AddLabelRule(r.Context(), actor(r).User.ID, in.principal(), authz.LabelRule{LibraryID: in.Library, LabelID: in.Label, NamespaceID: in.Namespace, Effect: in.Effect}))
}

func (a *API) readPolicy(ctx context.Context, id uuid.UUID) (*authz.UserPolicy, error) {
	gen := a.Cache.Generation()
	if v, ok := a.Cache.GetPolicy(id); ok {
		return v.Policy.(*authz.UserPolicy), nil
	}
	p, err := a.ACL.Load(ctx, id)
	if err == nil {
		a.Cache.PutPolicy(id, cache.PolicyEntry{Policy: p}, gen)
	}
	return p, err
}

func (a *API) archives(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := a.readPolicy(ctx, actor(r).User.ID)
	if err != nil {
		return err
	}
	if !p.HasLibraryRead(id) {
		return pgx.ErrNoRows
	}
	var exists bool
	if err = a.Pool.QueryRow(ctx, `SELECT true FROM qi.libraries WHERE id=$1`, id).Scan(&exists); err != nil {
		return err
	}
	filter := authz.BuildArchiveSQL(*p, []uuid.UUID{id}, false, 1)
	rows, err := a.Pool.Query(ctx, `SELECT a.id,a.title FROM qi.archives a WHERE `+filter.SQL+` ORDER BY a.title_sort,a.id LIMIT 100`, filter.Args...)
	if err != nil {
		return err
	}
	type archive struct {
		ID    uuid.UUID `json:"id"`
		Title string    `json:"title"`
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[archive])
	if err != nil {
		return err
	}
	respond(w, 200, map[string]any{"archives": out})
	return nil
}
