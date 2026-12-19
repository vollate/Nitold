// Package httpapi exposes the JSON and authenticated media APIs. Only explicitly marked read routes may use cached credentials.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog"
	"nitold/internal/categories"
	"nitold/internal/config"
	"nitold/internal/importer/lrr"
	"nitold/internal/jobs"
	"nitold/internal/media"
	mc "nitold/internal/media/cache"
	"nitold/internal/personal"
	"nitold/internal/plugins"
	"nitold/internal/search"
	"nitold/internal/tlsutil"
	"nitold/web"
)

type API struct {
	Watcher    *catalog.Watcher
	Plugins    *plugins.Service
	TLS        *tlsutil.Reloader
	locations  locationCache
	downloads  downloadTickets
	Categories *categories.Service
	Jobs       *jobs.Store
	Imports    *lrr.Service
	Catalog    *catalog.Service
	Scanner    *catalog.Scanner
	Search     *search.Service
	Personal   *personal.Service
	Sources    media.SourceOpener
	Artifacts  *mc.Store
	Renderer   media.Renderer
	Config     config.Config
	Pool       *pgxpool.Pool
	Redis      *cache.RedisClient
	Cache      *cache.AuthCache
	Auth       *auth.Service
	ACL        *authz.Loader
	Limiter    *cache.RateLimiter
}

type endpoint func(http.ResponseWriter, *http.Request) error

func handle(f endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := f(w, r); err != nil {
			failure(w, err)
		}
	}
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, status int, code string) {
	respond(w, status, map[string]string{"code": code, "message": http.StatusText(status)})
}

func failure(w http.ResponseWriter, err error) {
	var db *pgconn.PgError
	switch {
	case errors.Is(err, auth.ErrSessionInvalid), errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrAccountDisabled):
		problem(w, 401, "unauthorized")
	case errors.Is(err, plugins.ErrRuntimeUnavailable):
		problem(w, 503, "plugin_runtime_unavailable")
	case errors.Is(err, plugins.ErrConflict), errors.Is(err, personal.ErrVersionConflict), errors.Is(err, categories.ErrVersionConflict):
		problem(w, 409, "conflict")
	case errors.Is(err, plugins.ErrInvalid), errors.Is(err, catalog.ErrInvalidInput), errors.Is(err, catalog.ErrSystemLabelImmutable), errors.Is(err, personal.ErrInvalidInput), errors.Is(err, search.ErrInvalidQuery), errors.Is(err, search.ErrInvalidOptions), errors.Is(err, search.ErrInvalidCursor), errors.Is(err, categories.ErrInvalidInput), errors.Is(err, lrr.ErrInvalidBackup), errors.Is(err, lrr.ErrLimit):
		problem(w, 400, "invalid_request")
	case errors.Is(err, auth.ErrLastAdmin):
		problem(w, 409, "last_admin")
	case errors.Is(err, auth.ErrCSRFInvalid):
		problem(w, 403, "csrf_invalid")
	case errors.Is(err, authz.ErrNotAdmin), errors.Is(err, auth.ErrForbidden), errors.Is(err, lrr.ErrForbidden):
		problem(w, 403, "forbidden")
	case errors.Is(err, media.ErrRenderPageTooLarge):
		problem(w, 422, "page_exceeds_render_limit_use_original")
	case errors.Is(err, auth.ErrLoginBackoff):
		problem(w, 429, "rate_limited")
	case errors.Is(err, pgx.ErrNoRows):
		problem(w, 404, "not_found")
	case errors.Is(err, auth.ErrInvitationInvalid), errors.Is(err, auth.ErrInvalidInput):
		problem(w, 400, "invalid_request")
	case errors.As(err, &db) && db.Code == "23505":
		problem(w, 409, "conflict")
	case errors.As(err, &db) && (strings.HasPrefix(db.Code, "23") || strings.HasPrefix(db.Code, "22")):
		problem(w, 400, "invalid_request")
	case errors.Is(err, catalog.ErrArchiveBusy), errors.As(err, &db) && db.Code == "55006" && db.Message == "archive has active running jobs":
		problem(w, 409, "archive_busy")
	case errors.Is(err, catalog.ErrTrashStorageReadOnly):
		problem(w, 409, "trash_storage_readonly")
	case errors.Is(err, catalog.ErrTrashDeleteFailed):
		problem(w, 500, "trash_delete_failed")
	case errors.As(err, &db) && db.Code == "55006":
		problem(w, 409, "busy")
	default:
		slog.Error("httpapi request failed", "err", err)
		problem(w, 503, "unavailable")
	}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeLimit(w, r, dst, 32<<10)
}
func decodeLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	return decodeBody(w, r, dst, limit, false)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, limit int64, optional bool) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	err := d.Decode(dst)
	if optional && err == io.EOF {
		return nil
	}
	if err != nil || d.Decode(new(any)) != io.EOF {
		return auth.ErrInvalidInput
	}
	return nil
}

func pathID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, pgx.ErrNoRows
	}
	return id, nil
}

func (a *API) Router() http.Handler {
	r := chi.NewRouter()
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { problem(w, 404, "not_found") })
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) { problem(w, 405, "method_not_allowed") })
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"status": "ok"}) })
	r.Get("/readyz", handle(a.ready))
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				next.ServeHTTP(w, r)
			})
		})
		r.With(a.origin, a.authenticate(false), a.limit("api")).Post("/auth/csrf", handle(a.rotateCSRF))
		r.With(a.origin, a.limit("login-ip")).Post("/auth/login", handle(a.login))
		r.With(a.origin, a.limit("login-ip")).Post("/auth/register", handle(a.register))
		r.Group(func(r chi.Router) {
			r.Use(a.authenticate(true), a.limit("api"))
			me := func(w http.ResponseWriter, r *http.Request) { respond(w, 200, userDTO(actor(r).User)) }
			a.m2Reads(r)
			r.Get("/libraries", handle(a.libraries))
			r.With(a.limit("search")).Get("/archives", handle(a.searchArchives))
			r.Get("/archives/{id}", handle(a.archiveDetail))
			r.Get("/labels", handle(a.labels))
			r.Get("/auth/me", me)
			r.Head("/auth/me", me)
			r.With(a.limit("search")).Get("/libraries/{id}/archives", handle(a.archives))
			r.With(a.limit("search")).Head("/libraries/{id}/archives", handle(a.archives))
		})
		r.Group(func(r chi.Router) {
			r.Use(a.authenticate(false), a.csrf, a.limit("api"))
			a.m2Writes(r)
			r.Post("/libraries/{id}/scan", handle(a.scan))
			r.Post("/archives/download", handle(a.createBatchDownload))
			r.Patch("/archives/{id}", handle(a.patchArchive))
			r.Post("/archives/{id}/open", handle(a.openArchive))
			r.Put("/archives/{id}/progress", handle(a.progress))
			r.Put("/archives/{id}/read-status", handle(a.readStatus))
			r.Post("/auth/logout", handle(a.logout(false)))
			r.Post("/auth/logout-all", handle(a.logout(true)))
		})
		r.Route("/plugins", a.pluginRoutes)
		r.Route("/admin", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(a.authenticate(false), a.csrf, a.limit("api"), RequireAdmin)
				a.adminRoutes(r)
				r.Get("/backup/stats", handle(a.backupStats))
				r.Get("/backup/export", handle(a.exportBackup))
				a.pluginAdminRoutes(r)
				r.Post("/imports/lrr/preview", handle(a.previewImport))
				r.Post("/imports/lrr/{id}/apply", handle(a.applyImport))
				r.Get("/imports/lrr/runs", handle(a.importRuns))
				r.Post("/users", handle(a.createUser))
				r.Patch("/users/{id}/disable", handle(a.disable))
				r.Post("/invitations", handle(a.invite))
				r.Post("/groups", handle(a.group))
				r.Post("/groups/{id}/members", handle(a.member))
				r.Post("/libraries/{id}/grants", handle(a.grant))
				r.Post("/label-gates", handle(a.gate))
				r.Post("/label-rules", handle(a.rule))
			})
		})
	})
	r.Group(func(r chi.Router) {
		r.Use(a.authenticate(true))
		const base = "/media/v1/archives/{id}"
		r.With(a.limit("page")).Get(base+"/revisions/{rid}/pages/{pageNo}", handle(a.page(false)))
		r.With(a.limit("page")).Get(base+"/revisions/{rid}/pages/{pageNo}/tiles/{tile}", handle(a.page(false)))
		r.With(a.limit("page")).Get(base+"/cover", handle(a.page(true)))
		r.Get(base+"/download", handle(a.download))
		r.Get("/media/v1/downloads/{token}", handle(a.batchDownload))
	})
	spa := web.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		section, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
		switch section {
		case "api", "media", "healthz", "readyz":
			r.ServeHTTP(w, req)
		default:
			spa.ServeHTTP(w, req)
		}
	})
}

func (a *API) ready(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.Pool.Ping(ctx); err != nil {
		return err
	}
	redis := "ok"
	if a.Redis.Ping(ctx) != nil {
		redis = "degraded"
	}
	respond(w, 200, map[string]string{"postgres": "ok", "redis": redis})
	return nil
}
