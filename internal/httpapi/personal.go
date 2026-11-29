package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"quic-image/internal/personal"
	"quic-image/internal/search"
)

func (a *API) favorite(s scope, w http.ResponseWriter, r *http.Request) error {
	f := r.Method == "PUT"
	err := a.Personal.SetFavorite(s, s.user, s.policy, s.id, f)
	return reply(w, 200, map[string]bool{"is_favorite": f}, err)
}
func (a *API) favorites(s scope, w http.ResponseWriter, r *http.Request) error {
	l, o, e := pagination(r)
	if e != nil {
		return e
	}
	v, e := a.Search.Search(s, s.user, s.policy, search.Options{Q: "favorite:true", Limit: l, Offset: o})
	return reply(w, 200, v, e)
}
func (a *API) bookmarks(s scope, w http.ResponseWriter, r *http.Request) error {
	if r.Method == "GET" {
		v, e := a.Personal.ListBookmarks(s, s.user, s.policy, s.id)
		return items(w, v, e)
	}
	var in struct {
		Revision uuid.UUID `json:"revision_id"`
		Page     int       `json:"page_no"`
		Note     string    `json:"note"`
	}
	if e := decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Personal.AddBookmark(s, s.user, s.policy, s.id, in.Revision, in.Page, in.Note)
	return reply(w, 201, v, e)
}
func (a *API) deleteBookmark(s scope, w http.ResponseWriter, r *http.Request) error {
	return reply(w, 204, nil, a.Personal.DeleteBookmark(s, s.user, s.id))
}
func (a *API) allBookmarks(s scope, w http.ResponseWriter, r *http.Request) error {
	l, o, e := pagination(r)
	if e != nil {
		return e
	}
	v, e := a.Personal.BookmarksWithArchives(s, s.user, s.policy, l, o)
	return items(w, v, e)
}
func (a *API) note(s scope, w http.ResponseWriter, r *http.Request) error {
	switch r.Method {
	case "GET":
		v, e := a.Personal.NoteOrEmpty(s, s.user, s.policy, s.id)
		return reply(w, 200, v, e)
	case "DELETE":
		return reply(w, 204, nil, a.Personal.DeleteNote(s, s.user, s.policy, s.id))
	}
	var in struct {
		Body    *string `json:"body"`
		Version int64   `json:"row_version"`
	}
	if e := decode(w, r, &in); e != nil {
		return e
	}
	if in.Body == nil {
		return personal.ErrInvalidInput
	}
	v, e := a.Personal.UpsertNote(s, s.user, s.policy, s.id, *in.Body, in.Version)
	return reply(w, 200, v, e)
}
func (a *API) preferences(s scope, w http.ResponseWriter, r *http.Request) error {
	if r.Method == "GET" {
		v, e := a.Personal.GetPreferences(s, s.user)
		return reply(w, 200, v, e)
	}
	var in struct {
		Reader  json.RawMessage `json:"reader_settings"`
		UI      json.RawMessage `json:"ui_settings"`
		Version int64           `json:"row_version"`
	}
	if e := decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Personal.UpdatePreferences(s, s.user, in.Reader, in.UI, in.Version)
	return reply(w, 200, v, e)
}
func (a *API) readerSettings(s scope, w http.ResponseWriter, r *http.Request) error {
	if r.Method == "GET" {
		v, e := a.Personal.GetArchiveReaderSettings(s, s.user, s.policy, s.id)
		return reply(w, 200, v, e)
	}
	var in struct {
		Settings json.RawMessage `json:"settings"`
		Version  int64           `json:"row_version"`
	}
	if e := decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Personal.UpdateArchiveReaderSettings(s, s.user, s.policy, s.id, in.Settings, in.Version)
	return reply(w, 200, v, e)
}
