package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"nitold/internal/auth"
	"nitold/internal/plugins"
)

// Plugin package uploads have a separate body budget; do not relax ordinary API limits.
func pluginResult(w http.ResponseWriter, status int, wrapper string, v any, e error) error {
	if e != nil {
		var run *plugins.RunError
		if errors.As(e, &run) {
			w.Header().Set("X-Nitold-Job-ID", run.JobID.String())
		}
		if plugins.SchemaMismatch(e) {
			problem(w, http.StatusServiceUnavailable, "plugin_schema_mismatch")
			return nil
		}
		if code, ok := plugins.ExecutionFailureCode(e); ok && !errors.Is(e, plugins.ErrRuntimeUnavailable) {
			problem(w, http.StatusBadGateway, code)
			return nil
		}
		var db *pgconn.PgError
		if errors.As(e, &db) {
			// PostgreSQL error text can include failed patch or config data.
			return &pgconn.PgError{Code: db.Code}
		}
		return e
	}
	if status == 204 {
		w.WriteHeader(status)
		return nil
	}
	if wrapper != "" {
		v = map[string]any{wrapper: v}
	}
	respond(w, status, v)
	return nil
}
func pluginIDParam(r *http.Request, key string) (*uuid.UUID, error) {
	q := r.URL.Query().Get(key)
	if q == "" {
		return nil, nil
	}
	id, e := uuid.Parse(q)
	if e != nil {
		return nil, auth.ErrInvalidInput
	}
	return &id, nil
}
func pluginRunFilter(r *http.Request) (q plugins.RunFilter, err error) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return q, auth.ErrInvalidInput
	}
	if q.ArchiveID, err = pluginIDParam(r, "archive_id"); err != nil {
		return
	}
	if q.ConfigID, err = pluginIDParam(r, "config_id"); err != nil {
		return
	}
	if vals, ok := params["job_id"]; ok {
		if q.JobID, err = pluginIDParam(r, "job_id"); err != nil || len(vals) != 1 || q.JobID == nil || *q.JobID == uuid.Nil {
			return q, auth.ErrInvalidInput
		}
	}
	if raw := params.Get("limit"); raw != "" {
		q.Limit, err = strconv.Atoi(raw)
		if err != nil || q.Limit <= 0 || q.Limit > 200 {
			return q, auth.ErrInvalidInput
		}
	}
	return
}

func (a *API) pluginAdminRoutes(r chi.Router) {
	r.Get("/plugins", handle(func(w http.ResponseWriter, r *http.Request) error {
		v, e := a.Plugins.ListPlugins(r.Context(), actor(r).User.ID)
		return pluginResult(w, 200, "", v, e)
	}))
	r.Post("/plugins", handle(func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Manifest json.RawMessage `json:"manifest"`
			Entry    *string         `json:"entry_source"`
			Dir      *string         `json:"dev_dir_name"`
			Builtin  *string         `json:"builtin_name"`
			Sync     bool            `json:"sync_builtins"`
		}
		if e := decodeLimit(w, r, &in, 3<<20); e != nil {
			return e
		}
		var v plugins.Document
		var e error
		// Install sources are mutually exclusive; never silently ignore a partial upload.
		sources := 0
		for _, present := range []bool{in.Sync, in.Builtin != nil, in.Dir != nil, in.Manifest != nil || in.Entry != nil} {
			if present {
				sources++
			}
		}
		if sources != 1 {
			return auth.ErrInvalidInput
		}
		switch {
		case in.Sync:
			items, e := a.Plugins.SyncBuiltins(r.Context(), actor(r).User.ID)
			return pluginResult(w, 200, "items", items, e)
		case in.Builtin != nil:
			v, e = a.Plugins.InstallBuiltin(r.Context(), actor(r).User.ID, *in.Builtin)
		case in.Dir != nil:
			v, e = a.Plugins.InstallFromDev(r.Context(), actor(r).User.ID, *in.Dir)
		case in.Manifest != nil && in.Entry != nil:
			v, e = a.Plugins.Install(r.Context(), actor(r).User.ID, in.Manifest, *in.Entry)
		default:
			return auth.ErrInvalidInput
		}
		return pluginResult(w, 201, "", v, e)
	}))
	r.Get("/plugin-configs", handle(func(w http.ResponseWriter, r *http.Request) error {
		v, e := a.Plugins.ListConfigs(r.Context(), actor(r).User.ID)
		return pluginResult(w, 200, "items", v, e)
	}))
	r.Post("/plugin-configs", handle(func(w http.ResponseWriter, r *http.Request) error {
		var in plugins.ConfigInput
		if e := decodeLimit(w, r, &in, 160<<10); e != nil {
			return e
		}
		v, e := a.Plugins.CreateConfig(r.Context(), actor(r).User.ID, in)
		return pluginResult(w, 201, "", v, e)
	}))
	r.Patch("/plugin-configs/{id}", handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		var in plugins.ConfigUpdate
		if e := decodeLimit(w, r, &in, 160<<10); e != nil {
			return e
		}
		v, e := a.Plugins.UpdateConfig(r.Context(), actor(r).User.ID, id, in)
		return pluginResult(w, 200, "", v, e)
	}))
	r.Delete("/plugin-configs/{id}", handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		return pluginResult(w, 204, "", nil, a.Plugins.DeleteConfig(r.Context(), actor(r).User.ID, id))
	}))
	r.Post("/plugin-configs/{id}/test-login", handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		var in struct {
			Input map[string]any `json:"input"`
		}
		if e := decodeBody(w, r, &in, 32<<10, true); e != nil {
			return e
		}
		v, e := a.Plugins.RunLogin(r.Context(), actor(r).User.ID, id, in.Input)
		return pluginResult(w, 200, "", v, e)
	}))
	r.Get("/plugin-configs/{id}/secrets", handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		v, e := a.Plugins.ListSecrets(r.Context(), actor(r).User.ID, id)
		return pluginResult(w, 200, "items", v, e)
	}))
	secret := "/plugin-configs/{id}/secrets/{name}"
	r.Put(secret, handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		var in struct {
			Value *string `json:"value"`
		}
		if e = decodeLimit(w, r, &in, 128<<10); e != nil || in.Value == nil {
			return auth.ErrInvalidInput
		}
		return pluginResult(w, 204, "", nil, a.Plugins.PutSecret(r.Context(), actor(r).User.ID, id, chi.URLParam(r, "name"), *in.Value))
	}))
	r.Delete(secret, handle(func(w http.ResponseWriter, r *http.Request) error {
		id, e := pathID(r)
		if e != nil {
			return e
		}
		return pluginResult(w, 204, "", nil, a.Plugins.RevokeSecret(r.Context(), actor(r).User.ID, id, chi.URLParam(r, "name")))
	}))
}
func (a *API) pluginRoutes(r chi.Router) {
	r.Use(a.authenticate(false), a.csrf, a.limit("api"), RequireManagerOrAdmin)
	r.Get("/configs", handle(func(w http.ResponseWriter, r *http.Request) error {
		lib, e := pluginIDParam(r, "library_id")
		if e != nil {
			return e
		}
		v, e := a.Plugins.ListRunnableConfigs(r.Context(), actor(r).User.ID, lib)
		return pluginResult(w, 200, "", v, e)
	}))
	r.Get("/runs", handle(func(w http.ResponseWriter, r *http.Request) error {
		q, e := pluginRunFilter(r)
		if e != nil {
			return e
		}
		v, e := a.Plugins.ListRuns(r.Context(), actor(r).User.ID, q)
		return pluginResult(w, 200, "items", v, e)
	}))
	r.Post("/runs", handle(func(w http.ResponseWriter, r *http.Request) error {
		var in plugins.RunInput
		if e := decode(w, r, &in); e != nil {
			return e
		}
		v, e := a.Plugins.RunArchive(r.Context(), actor(r).User.ID, in)
		return pluginResult(w, 201, "", v, e)
	}))
	r.Post("/batch", handle(func(w http.ResponseWriter, r *http.Request) error {
		in := plugins.BatchInput{DelayMS: 8000}
		if e := decode(w, r, &in); e != nil {
			return e
		}
		v, e := a.Plugins.EnqueueBatch(r.Context(), actor(r).User.ID, in)
		return pluginResult(w, 202, "job", v, e)
	}))
	for _, decision := range []string{"apply", "reject"} {
		r.Post("/runs/{id}/"+decision, handle(func(w http.ResponseWriter, r *http.Request) error {
			id, e := pathID(r)
			if e != nil {
				return e
			}
			var v plugins.Document
			if decision == "apply" {
				v, e = a.Plugins.ApplyRun(r.Context(), actor(r).User.ID, id)
			} else {
				v, e = a.Plugins.RejectRun(r.Context(), actor(r).User.ID, id)
			}
			return pluginResult(w, 200, "", v, e)
		}))
	}
}
