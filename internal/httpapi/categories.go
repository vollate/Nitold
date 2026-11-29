package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/categories"
)

func (a *API) listCategories(s scope, w http.ResponseWriter, r *http.Request) error {
	lib, e := libraryFilter(r)
	if e != nil {
		return e
	}
	v, e := a.Categories.List(s, s.user, s.policy, lib)
	return items(w, v, e)
}
func (a *API) createCategory(s scope, w http.ResponseWriter, r *http.Request) error {
	var in categories.CreateInput
	if e := decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Categories.Create(s, s.user, s.policy, in)
	return reply(w, 201, v, e)
}
func (a *API) updateCategory(s scope, w http.ResponseWriter, r *http.Request) error {
	var in categories.UpdateInput
	if e := decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Categories.Update(s, s.user, s.policy, s.id, in)
	return reply(w, 200, v, e)
}
func (a *API) deleteCategory(s scope, w http.ResponseWriter, r *http.Request) error {
	return reply(w, 204, nil, a.Categories.Delete(s, s.user, s.policy, s.id))
}
func (a *API) categoryPage(s scope, w http.ResponseWriter, r *http.Request) error {
	l, o, e := pagination(r)
	if e != nil {
		return e
	}
	v, n, e := a.Categories.ArchivePage(s, s.user, s.policy, s.id, l, o)
	return reply(w, 200, map[string]any{"total": n, "items": v}, e)
}
func (a *API) editMembers(s scope, w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IDs []uuid.UUID `json:"archive_ids"`
	}
	if e := decode(w, r, &in); e != nil {
		return e
	}
	if r.Method == "PUT" {
		return reply(w, 204, nil, a.Categories.ReorderArchives(s, s.user, s.policy, s.id, in.IDs))
	}
	n, e := a.Categories.AddMembers(s, s.user, s.policy, s.id, in.IDs)
	return reply(w, 200, map[string]any{"added": n}, e)
}
func (a *API) removeMember(s scope, w http.ResponseWriter, r *http.Request) error {
	id, e := uuid.Parse(chi.URLParam(r, "archiveId"))
	if e != nil {
		return pgx.ErrNoRows
	}
	return reply(w, 204, nil, a.Categories.RemoveArchive(s, s.user, s.policy, s.id, id))
}
