package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nitold/internal/auth"
	"nitold/internal/cache"
	"nitold/internal/catalog"
)

// Explicit projections: never serialize a users row (it contains a password hash).
const usersSQL = `SELECT u.id,u.login_key AS login,u.display_name AS name,u.role,u.status,
 ARRAY(SELECT jsonb_build_object('id',g.id,'name_key',g.name_key,'display_name',g.display_name) FROM qi.groups g JOIN qi.group_members m ON m.group_id=g.id WHERE m.user_id=u.id ORDER BY g.name_key) AS groups FROM qi.users u ORDER BY u.login_key`
const groupsSQL = `SELECT g.id,g.name_key,g.display_name,ARRAY(SELECT m.user_id FROM qi.group_members m WHERE m.group_id=g.id ORDER BY m.user_id) AS member_ids FROM qi.groups g ORDER BY g.name_key`
const libsSQL = `SELECT b.id,b.name,b.root_path,b.default_label_visible,b.auto_timestamp_new_archives,ARRAY(SELECT jsonb_strip_nulls(jsonb_build_object('id',g.id,'user_id',g.user_id,'group_id',g.group_id,'can_manage',g.can_manage)) FROM qi.library_grants g WHERE g.library_id=b.id ORDER BY g.id) AS grants FROM qi.libraries b ORDER BY b.name,b.id`
const labelsSQL = `SELECT l.id,l.namespace_id,n.name AS namespace,l.name,l.normalized_key,l.is_system FROM qi.labels l JOIN qi.namespaces n ON n.id=l.namespace_id ORDER BY l.normalized_key`
const targetCols = `t.id,t.library_id,t.label_id,l.normalized_key AS label_key,t.namespace_id,n.name_key AS namespace_key`
const targetJoins = ` t LEFT JOIN qi.labels l ON l.id=t.label_id LEFT JOIN qi.namespaces n ON n.id=t.namespace_id ORDER BY t.id`

func (a *API) adminRoutes(r chi.Router) {
	r.Get("/system", a.system)
	r.Post("/system/tls-reload", a.reloadTLS)
	for route, stmt := range map[string]string{
		"/users": usersSQL, "/groups": groupsSQL, "/libraries": libsSQL, "/labels": labelsSQL,
		"/label-gates": "SELECT " + targetCols + " FROM qi.label_gates" + targetJoins,
		"/label-rules": "SELECT " + targetCols + ",t.user_id,t.group_id,t.effect FROM qi.label_rules" + targetJoins,
	} {
		r.Get(route, handle(a.adminList(stmt)))
	}
	r.Patch("/users/{id}", handle(a.updateUser))
	r.Patch("/groups/{id}", handle(a.updateGroup))
	r.Patch("/users/{id}/role", handle(a.role))
	r.Post("/libraries", handle(a.library))
	r.Patch("/libraries/{id}", handle(a.updateLibrary))
	r.Delete("/libraries/{id}", handle(a.deleteLibrary))
	r.Delete("/libraries/{id}/grants/{grantId}", handle(a.removePolicy(`DELETE FROM qi.library_grants WHERE library_id=$1 AND id=$2`)))
	r.Delete("/label-gates/{id}", handle(a.removePolicy(`DELETE FROM qi.label_gates WHERE id=$1`)))
	r.Delete("/label-rules/{id}", handle(a.removePolicy(`DELETE FROM qi.label_rules WHERE id=$1`)))
}
func (a *API) adminList(stmt string) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		var v []json.RawMessage
		err := a.adminTx(r, func(tx pgx.Tx) error {
			if stmt == labelsSQL && a.Redis.GetJSON(r.Context(), a.Redis.LabelsDictKey(), &v) == nil {
				return nil
			}
			rows, err := tx.Query(r.Context(), `SELECT jsonb_strip_nulls(to_jsonb(x)) FROM (`+stmt+`) x`)
			if err != nil {
				return err
			}
			v, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
			if err == nil && stmt == labelsSQL {
				_ = a.Redis.SetJSON(r.Context(), a.Redis.LabelsDictKey(), v, cache.LabelsDictTTL)
			}
			return err
		})
		return items(w, v, err)
	}
}
func (a *API) removePolicy(stmt string) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r)
		if err != nil {
			return err
		}
		args := []any{id}
		if v := chi.URLParam(r, "grantId"); v != "" {
			grant, err := uuid.Parse(v)
			if err != nil {
				return pgx.ErrNoRows
			}
			args = append(args, grant)
		}
		err = a.adminTx(r, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), stmt, args...)
			if err == nil && tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
			return err
		})
		return a.policyChanged(w, err)
	}
}
func (a *API) role(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Role string `json:"role"`
	}
	if err = decode(w, r, &in); err != nil {
		return err
	}
	if err = a.Auth.UpdateUserRole(r.Context(), actor(r).User.ID, id, in.Role); err != nil {
		return err
	}
	var u auth.User
	err = a.Pool.QueryRow(r.Context(), `SELECT id,login_key,display_name,role,status FROM qi.users WHERE id=$1`, id).Scan(&u.ID, &u.LoginKey, &u.DisplayName, &u.Role, &u.Status)
	if err != nil {
		return err
	}
	respond(w, 200, userDTO(u))
	return nil
}

// Check the raw string before unmarshalling: encoding/json otherwise silently
// replaces invalid UTF-8 bytes with the replacement character.
func renameName(w http.ResponseWriter, r *http.Request) (string, error) {
	var fields map[string]json.RawMessage
	if err := decode(w, r, &fields); err != nil {
		return "", err
	}
	raw := fields["name"]
	var name string
	if len(fields) != 1 || !utf8.Valid(raw) || json.Unmarshal(raw, &name) != nil {
		return "", auth.ErrInvalidInput
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > 200 {
		return "", auth.ErrInvalidInput
	}
	return name, nil
}

func auditRename(r *http.Request, tx pgx.Tx, objectType string, id uuid.UUID) error {
	_, err := tx.Exec(r.Context(), `INSERT INTO qi.audit_events(actor_user_id,action,object_type,object_id,outcome)
    VALUES ($1,$2,$3,$4,'allowed')`, actor(r).User.ID, objectType+".update", objectType, id.String())
	return err
}

func (a *API) updateUser(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	name, err := renameName(w, r)
	if err != nil {
		return err
	}
	var u auth.User
	err = a.adminTx(r, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `UPDATE qi.users SET display_name=$2, updated_at=now() WHERE id=$1
    RETURNING id,login_key,display_name,role,status`, id, name).Scan(&u.ID, &u.LoginKey, &u.DisplayName, &u.Role, &u.Status); err != nil {
			return err
		}
		return auditRename(r, tx, "user", id)
	})
	if err != nil {
		return err
	}
	a.Cache.InvalidateUser(id)
	respond(w, 200, userDTO(u))
	return nil
}

func (a *API) updateGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	name, err := renameName(w, r)
	if err != nil {
		return err
	}
	key := catalog.NormalizeKey(name)
	if key == "" || utf8.RuneCountInString(key) > 128 {
		return auth.ErrInvalidInput
	}
	err = a.adminTx(r, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `UPDATE qi.groups SET name_key=$2, display_name=$3 WHERE id=$1
    RETURNING id,name_key,display_name`, id, key, name).Scan(&id, &key, &name); err != nil {
			return err
		}
		return auditRename(r, tx, "group", id)
	})
	if err != nil {
		return err
	}
	respond(w, 200, map[string]any{"id": id, "name_key": key, "display_name": name})
	return nil
}

// A PATCH field may be absent, but an explicit JSON null is not a valid
// replacement for a non-nullable column.
type patchField[T any] struct{ value *T }

func (p *patchField[T]) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, &p.value); err != nil {
		return err
	}
	if p.value == nil {
		return auth.ErrInvalidInput
	}
	return nil
}

func (a *API) updateLibrary(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in *struct {
		Name           patchField[string] `json:"name"`
		RootPath       patchField[string] `json:"root_path"`
		AutoTimestamp  patchField[bool]   `json:"auto_timestamp_new_archives"`
		DefaultVisible patchField[bool]   `json:"default_label_visible"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in == nil {
		return auth.ErrInvalidInput
	}
	if name := in.Name.value; name != nil {
		*name = strings.TrimSpace(*name)
		if *name == "" || utf8.RuneCountInString(*name) > 300 {
			return auth.ErrInvalidInput
		}
	}
	if path := in.RootPath.value; path != nil && (strings.HasPrefix(*path, "/") || strings.Contains(*path, "..") || utf8.RuneCountInString(*path) > 1024) {
		return auth.ErrInvalidInput
	}

	ctx := r.Context()
	var name, root string
	var visible, autoTimestamp, rootChanged bool
	err = a.adminTx(r, func(tx pgx.Tx) error {
		if in.RootPath.value != nil {
			if err := tx.QueryRow(ctx, `SELECT root_path <> $2 FROM qi.libraries WHERE id=$1 FOR NO KEY UPDATE`, id, in.RootPath.value).Scan(&rootChanged); err != nil {
				return err
			}
		}
		err := tx.QueryRow(ctx, `UPDATE qi.libraries SET name=coalesce($2,name), root_path=coalesce($3,root_path),
    default_label_visible=coalesce($4,default_label_visible), auto_timestamp_new_archives=coalesce($5,auto_timestamp_new_archives), updated_at=now() WHERE id=$1
    RETURNING name, root_path, default_label_visible, auto_timestamp_new_archives`, id, in.Name.value, in.RootPath.value, in.DefaultVisible.value, in.AutoTimestamp.value).Scan(&name, &root, &visible, &autoTimestamp)
		if err != nil {
			return err
		}
		return auditLibrary(r, tx, "library.update", id, &id)
	})
	if err != nil {
		return err
	}
	a.Cache.InvalidateAllPolicies()
	a.Watcher.Reload()
	if rootChanged {
		a.locations.clear()
	}
	respond(w, 200, map[string]any{"id": id, "name": name, "root_path": root, "default_label_visible": visible, "auto_timestamp_new_archives": autoTimestamp})
	return nil
}

func auditLibrary(r *http.Request, tx pgx.Tx, action string, id uuid.UUID, libraryID *uuid.UUID) error {
	_, err := tx.Exec(r.Context(), `INSERT INTO qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome)
    VALUES($1,$2,$3,'library',$4,'allowed')`, actor(r).User.ID, libraryID, action, id.String())
	return err
}

func (a *API) deleteLibrary(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	err = a.adminTx(r, func(tx pgx.Tx) error {
		var deleted bool
		if err := tx.QueryRow(r.Context(), `SELECT qi.delete_library($1)`, id).Scan(&deleted); err != nil {
			return err
		}
		if !deleted {
			return pgx.ErrNoRows
		}
		return auditLibrary(r, tx, "library.delete", id, nil)
	})
	if err != nil {
		var db *pgconn.PgError
		if errors.As(err, &db) && db.Code == "55006" {
			problem(w, 409, "library_busy")
			return nil
		}
		return err
	}
	a.Watcher.Reload()
	a.catalogChanged(r.Context())
	a.locations.clear()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
