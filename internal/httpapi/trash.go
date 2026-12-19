package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"nitold/internal/auth"
	"nitold/internal/authz"
)

// LocationsClear invalidates media lookups after background catalog changes.
func (a *API) LocationsClear() { a.locations.clear() }

func (a *API) listTrash(s scope, w http.ResponseWriter, r *http.Request) error {
	lib, err := libraryFilter(r)
	if err != nil {
		return err
	}
	limit, offset, err := pagination(r)
	if err != nil {
		return err
	}
	retention := a.Config.RecycleBinRetention
	items, total, err := a.Catalog.ListTrashedArchives(s, s.policy, lib, r.URL.Query().Get("q"), limit, offset, retention)
	return reply(w, 200, map[string]any{"items": items, "total": total, "retention_seconds": int64(retention / time.Second)}, err)
}

func (a *API) trashArchive(s scope, w http.ResponseWriter, _ *http.Request) error {
	n, err := a.Catalog.TrashArchives(s, s.user, s.policy, []uuid.UUID{s.id})
	return a.trashResult(s, w, "trashed", n, err)
}

func (a *API) trashBatch(key string, fn func(context.Context, uuid.UUID, *authz.UserPolicy, []uuid.UUID) (int, error)) scopedEndpoint {
	return func(s scope, w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs []uuid.UUID `json:"archive_ids"`
		}
		if err := decode(w, r, &in); err != nil {
			return err
		}
		n, err := fn(s, s.user, s.policy, in.IDs)
		return a.trashResult(s, w, key, n, err)
	}
}

func (a *API) emptyTrash(s scope, w http.ResponseWriter, r *http.Request) error {
	var in *struct {
		Lib *uuid.UUID `json:"library_id"`
	}
	if err := decode(w, r, &in); err != nil || in == nil {
		return auth.ErrInvalidInput
	}
	n, err := a.Catalog.EmptyTrash(s, s.user, s.policy, in.Lib)
	return a.trashResult(s, w, "deleted", n, err)
}

func (a *API) trashResult(s scope, w http.ResponseWriter, key string, n int, err error) error {
	if err == nil && n > 0 {
		a.catalogChanged(s)
		a.locations.clear()
	}
	return reply(w, 200, map[string]int{key: n}, err)
}
