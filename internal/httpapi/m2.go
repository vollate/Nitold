package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"nitold/internal/auth"
	"nitold/internal/authz"
)

// scoped resolves the policy once, using primary authorization for mutations.
// Collection endpoints have a nil id; malformed resource IDs never reach services.
type scope struct {
	context.Context
	user, id uuid.UUID
	policy   *authz.UserPolicy
}
type scopedEndpoint func(scope, http.ResponseWriter, *http.Request) error

func (a *API) scoped(fn scopedEndpoint) http.HandlerFunc {
	return withPolicy(fn, a.policy)
}

func (a *API) primaryPolicy(r *http.Request) (*authz.UserPolicy, error) {
	return a.ACL.Load(r.Context(), actor(r).User.ID)
}

func withPolicy(fn scopedEndpoint, policy func(*http.Request) (*authz.UserPolicy, error)) http.HandlerFunc {
	return handle(func(w http.ResponseWriter, r *http.Request) error {
		p, err := policy(r)
		if err != nil {
			return err
		}
		s := scope{Context: r.Context(), user: p.UserID, policy: p}
		if chi.URLParam(r, "id") != "" {
			s.id, err = pathID(r)
			if err != nil {
				return err
			}
		}
		return fn(s, w, r)
	})
}
func pagination(r *http.Request) (limit, offset int, err error) {
	limit = 100
	q := r.URL.Query()
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			return 0, 0, auth.ErrInvalidInput
		}
	}
	if q.Has("offset") {
		offset, err = strconv.Atoi(q.Get("offset"))
		if err != nil || offset < 0 {
			return 0, 0, auth.ErrInvalidInput
		}
	}
	return
}
func reply(w http.ResponseWriter, status int, v any, err error) error {
	if err != nil {
		return err
	}
	if status == 204 {
		w.WriteHeader(status)
	} else {
		respond(w, status, v)
	}
	return nil
}
func (a *API) catalogChanged(ctx context.Context) {
	a.Cache.InvalidateAllPolicies()
	_ = a.Redis.Delete(context.WithoutCancel(ctx), a.Redis.LabelsDictKey())
}
func (a *API) m2Reads(r chi.Router) {
	r.Get("/archives/missing", a.scoped(a.listMissing))
	r.Get("/cache/stats", a.scoped(a.cacheStats))
	r.Get("/jobs", withPolicy(a.listJobs, a.primaryPolicy))
	r.Get("/jobs/{id}", withPolicy(a.oneJob, a.primaryPolicy))
	r.Get("/jobs/{id}/events", a.scoped(a.events))
	r.Get("/categories", a.scoped(a.listCategories))
	r.Get("/categories/{id}/archives", a.scoped(a.categoryPage))
	r.Get("/me/favorites", a.scoped(a.favorites))
	r.Get("/me/bookmarks", a.scoped(a.allBookmarks))
	r.Get("/me/preferences", a.scoped(a.preferences))
	r.Get("/archives/{id}/bookmarks", a.scoped(a.bookmarks))
	r.Get("/archives/{id}/note", a.scoped(a.note))
	r.Get("/archives/{id}/reader-settings", a.scoped(a.readerSettings))
}
func (a *API) m2Writes(r chi.Router) {
	// Batch services load the policy once from the primary; don't pre-load it via scoped.
	r.Post("/categories/{id}/archives/remove", handle(a.removeMembers))
	r.Post("/categories/memberships", handle(a.memberships))
	r.Post("/archives/batch-labels", handle(a.batchLabels))
	r.Put("/archives/batch-favorite", handle(a.batchFavorite))
	r.Put("/archives/batch-read-status", handle(a.batchReadStatus))
	r.Post("/libraries/{id}/scan-jobs", a.scoped(a.enqueueScan))
	r.Post("/jobs/covers", a.scoped(a.enqueueCovers))
	r.Get("/archives/trash", withPolicy(a.listTrash, a.primaryPolicy))
	r.Delete("/archives/{id}", a.scoped(a.trashArchive))
	r.Post("/archives/trash", a.scoped(a.trashBatch("trashed", a.Catalog.TrashArchives)))
	r.Post("/archives/trash/restore", a.scoped(a.trashBatch("restored", a.Catalog.RestoreTrashedArchives)))
	r.Post("/archives/trash/delete", a.scoped(a.trashBatch("deleted", a.Catalog.PurgeTrashedArchives)))
	r.Post("/archives/trash/empty", a.scoped(a.emptyTrash))
	r.Post("/archives/missing/delete", a.scoped(a.deleteMissing))
	r.Post("/archives/missing/clear", a.scoped(a.clearMissing))
	r.Post("/cache/clear", a.scoped(a.clearCache))
	r.Post("/jobs/{id}/cancel", a.scoped(a.oneJob))
	r.Post("/categories", a.scoped(a.createCategory))
	r.Patch("/categories/{id}", a.scoped(a.updateCategory))
	r.Delete("/categories/{id}", a.scoped(a.deleteCategory))
	r.Post("/categories/{id}/archives", a.scoped(a.editMembers))
	r.Put("/categories/{id}/order", a.scoped(a.editMembers))
	r.Delete("/categories/{id}/archives/{archiveId}", a.scoped(a.removeMember))
	r.Put("/archives/{id}/favorite", a.scoped(a.favorite))
	r.Delete("/archives/{id}/favorite", a.scoped(a.favorite))
	r.Post("/archives/{id}/bookmarks", a.scoped(a.bookmarks))
	r.Delete("/bookmarks/{id}", a.scoped(a.deleteBookmark))
	r.Put("/archives/{id}/note", a.scoped(a.note))
	r.Delete("/archives/{id}/note", a.scoped(a.note))
	r.Put("/me/preferences", a.scoped(a.preferences))
	r.Put("/archives/{id}/reader-settings", a.scoped(a.readerSettings))
}
