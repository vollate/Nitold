package httpapi

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/media"
	"nitold/internal/search"
)

// Read grants may be briefly cached; a mutation always starts with primary policy.
func (a *API) policy(r *http.Request) (*authz.UserPolicy, error) {
	uid := actor(r).User.ID
	if readMethod(r) {
		return a.readPolicy(r.Context(), uid)
	}
	return a.ACL.Load(r.Context(), uid)
}
func (a *API) scopedID(r *http.Request) (uuid.UUID, *authz.UserPolicy, error) {
	id, err := pathID(r)
	if err != nil {
		return id, nil, err
	}
	p, err := a.policy(r)
	return id, p, err
}
func libraryFilter(r *http.Request) (*uuid.UUID, error) {
	q := r.URL.Query()
	if q.Get("library_id") == "" {
		return nil, nil
	}
	id, err := uuid.Parse(q.Get("library_id"))
	if err != nil {
		return nil, auth.ErrInvalidInput
	}
	return &id, nil
}
func items(w http.ResponseWriter, v any, err error) error {
	if err != nil {
		return err
	}
	respond(w, 200, map[string]any{"items": v})
	return nil
}
func (a *API) libraries(w http.ResponseWriter, r *http.Request) error {
	p, err := a.policy(r)
	if err != nil {
		return err
	}
	v, err := a.Catalog.ListLibraries(r.Context(), p)
	return items(w, v, err)
}
func (a *API) scan(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	if !p.HasLibraryRead(id) {
		return pgx.ErrNoRows
	}
	if !p.HasLibraryManage(id) {
		return auth.ErrForbidden
	}
	v, err := a.Scanner.ScanLibrary(r.Context(), id)
	if err != nil {
		return err
	}
	// A scan can outlive the library grant that authorized its start.
	p, err = a.primaryPolicy(r)
	if err != nil {
		return err
	}
	if !p.HasLibraryRead(id) {
		return pgx.ErrNoRows
	}
	if !p.HasLibraryManage(id) {
		return auth.ErrForbidden
	}
	respond(w, 200, v)
	return nil
}
func (a *API) labels(w http.ResponseWriter, r *http.Request) error {
	lib, err := libraryFilter(r)
	if err != nil {
		return err
	}
	p, err := a.policy(r)
	if err != nil {
		return err
	}
	limit, _, err := pagination(r)
	if err != nil {
		return err
	}
	v, err := a.Search.SuggestLabels(r.Context(), p.UserID, p, lib, r.URL.Query().Get("q"), limit)
	return items(w, v, err)
}
func (a *API) searchArchives(w http.ResponseWriter, r *http.Request) error {
	lib, err := libraryFilter(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	o := search.Options{LibraryID: lib, Q: q.Get("q"), Sort: q.Get("sort"), Order: q.Get("order"), Cursor: q.Get("cursor")}
	if q.Has("limit") {
		o.Limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || o.Limit < 1 || o.Limit > 100 {
			return search.ErrInvalidOptions
		}
	}
	if q.Has("offset") {
		o.Offset, err = strconv.Atoi(q.Get("offset"))
		if err != nil || o.Offset < 0 {
			return search.ErrInvalidOptions
		}
	}
	p, err := a.policy(r)
	if err != nil {
		return err
	}
	v, err := a.Search.Search(r.Context(), p.UserID, p, o)
	if err != nil {
		return err
	}
	respond(w, 200, v)
	return nil
}
func (a *API) archiveDetail(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	v, err := a.Catalog.GetArchive(r.Context(), p.UserID, p, id)
	if err != nil {
		return err
	}
	for i := range v.Pages {
		page := &v.Pages[i]
		if !page.OriginalOnly {
			page.Tiles = media.ComputeTiles(page.Width, page.Height)
		}
	}
	respond(w, 200, struct {
		catalog.ArchiveSummary
		SourceURL  *string           `json:"source_url"`
		RowVersion int64             `json:"row_version"`
		Pages      []catalog.PageDTO `json:"pages"`
	}{v.ArchiveSummary, v.SourceURL, v.RowVersion, v.Pages})
	return nil
}
func (a *API) patchArchive(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	var in catalog.UpdateArchiveInput
	if err = decode(w, r, &in); err != nil {
		return err
	}
	if err = a.Catalog.UpdateArchive(r.Context(), p.UserID, p, id, in); err != nil {
		return err
	}
	a.catalogChanged(r.Context())
	return a.archiveDetail(w, r)
}
func (a *API) openArchive(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	v, err := a.Personal.OpenArchive(r.Context(), p.UserID, p, id)
	if err != nil {
		return err
	}
	respond(w, 200, map[string]any{"archive_id": id, "revision_id": v.RevisionID, "row_version": v.RowVersion, "current_page": v.CurrentPage, "furthest_page": v.FurthestPage, "read_status": v.ReadStatus, "continuity": v.Continuity, "is_new": v.IsNew})
	return nil
}
func (a *API) progress(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	var in struct {
		Revision uuid.UUID `json:"revision_id"`
		Current  int       `json:"current_page"`
		Offset   float64   `json:"page_offset"`
		Version  int64     `json:"row_version"`
	}
	if err = decode(w, r, &in); err != nil {
		return err
	}
	if in.Revision == uuid.Nil {
		return auth.ErrInvalidInput
	}
	v, err := a.Personal.UpdateProgress(r.Context(), p.UserID, p, id, in.Revision, in.Current, in.Offset, in.Version)
	if err != nil {
		return err
	}
	respond(w, 200, map[string]any{"revision_id": v.RevisionID, "current_page": v.CurrentPage, "furthest_page": v.FurthestPage, "read_status": v.ReadStatus, "row_version": v.RowVersion})
	return nil
}
func (a *API) readStatus(w http.ResponseWriter, r *http.Request) error {
	id, p, err := a.scopedID(r)
	if err != nil {
		return err
	}
	var in struct {
		Status string `json:"read_status"`
	}
	if err = decode(w, r, &in); err != nil {
		return err
	}
	if err = a.Personal.SetReadStatus(r.Context(), p.UserID, p, id, in.Status); err != nil {
		return err
	}
	respond(w, 200, in)
	return nil
}
