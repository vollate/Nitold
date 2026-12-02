package httpapi

import (
	"net/http"

	"github.com/google/uuid"
	"quic-image/internal/auth"
)

type selection struct {
	IDs []uuid.UUID `json:"archive_ids"`
}

func (a *API) removeMembers(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in selection
	if err := decode(w, r, &in); err != nil {
		return err
	}
	n, err := a.Categories.RemoveMembers(r.Context(), actor(r).User.ID, id, in.IDs)
	return reply(w, 200, map[string]int64{"removed": n}, err)
}
func (a *API) memberships(w http.ResponseWriter, r *http.Request) error {
	var in selection
	if err := decode(w, r, &in); err != nil {
		return err
	}
	counts, err := a.Categories.Memberships(r.Context(), actor(r).User.ID, in.IDs)
	return reply(w, 200, map[string]any{"counts": counts}, err)
}
func (a *API) batchLabels(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		selection
		Add    []string `json:"add_labels"`
		Remove []string `json:"remove_labels"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	n, err := a.Catalog.BatchUpdateLabels(r.Context(), actor(r).User.ID, in.IDs, in.Add, in.Remove)
	if err == nil {
		a.catalogChanged(r.Context())
	}
	return reply(w, 200, map[string]int{"updated": n}, err)
}
func (a *API) batchFavorite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		selection
		Favorite *bool `json:"is_favorite"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.Favorite == nil {
		return auth.ErrInvalidInput
	}
	n, err := a.Personal.BatchSetFavorite(r.Context(), actor(r).User.ID, in.IDs, *in.Favorite)
	return reply(w, 200, map[string]int{"updated": n}, err)
}
func (a *API) batchReadStatus(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		selection
		Status string `json:"read_status"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	n, err := a.Personal.BatchSetReadStatus(r.Context(), actor(r).User.ID, in.IDs, in.Status)
	return reply(w, 200, map[string]int{"updated": n}, err)
}
