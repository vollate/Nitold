package httpapi

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/jobs"
	"nitold/internal/media"
)

func (a *API) listMissing(s scope, w http.ResponseWriter, r *http.Request) error {
	lib, err := libraryFilter(r)
	if err != nil {
		return err
	}
	limit, offset, err := pagination(r)
	if err != nil {
		return err
	}
	items, total, err := a.Catalog.ListMissingArchives(s, s.policy, lib, r.URL.Query().Get("q"), limit, offset)
	return reply(w, 200, map[string]any{"items": items, "total": total}, err)
}
func (a *API) deleteMissing(s scope, w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IDs []uuid.UUID `json:"archive_ids"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	n, err := a.Catalog.DeleteMissingArchives(s, s.policy, in.IDs)
	return a.missingResult(s, w, n, err)
}
func (a *API) clearMissing(s scope, w http.ResponseWriter, r *http.Request) error {
	var in *struct {
		Lib *uuid.UUID `json:"library_id"`
	}
	if err := decode(w, r, &in); err != nil || in == nil {
		return auth.ErrInvalidInput
	}
	n, err := a.Catalog.ClearMissingArchives(s, s.policy, in.Lib)
	return a.missingResult(s, w, n, err)
}
func (a *API) missingResult(s scope, w http.ResponseWriter, n int, err error) error {
	if n > 0 && err == nil {
		a.catalogChanged(s)
		a.locations.clear()
	}
	return reply(w, 200, map[string]int{"deleted": n}, err)
}

func maintenanceAccess(p *authz.UserPolicy, lib *uuid.UUID) error {
	if lib == nil {
		if p.Status == "active" && p.Role == authz.RoleAdmin {
			return nil
		}
		return auth.ErrForbidden
	}
	if !p.HasLibraryRead(*lib) {
		return pgx.ErrNoRows
	}
	if !p.HasLibraryManage(*lib) {
		return auth.ErrForbidden
	}
	return nil
}
func (a *API) enqueueCovers(s scope, w http.ResponseWriter, r *http.Request) error {
	var in *jobs.CoversGenerateInput
	if err := decode(w, r, &in); err != nil || in == nil {
		return auth.ErrInvalidInput
	}
	if err := maintenanceAccess(s.policy, in.LibraryID); err != nil {
		return err
	}
	key, mode := "all", "missing"
	if in.LibraryID != nil {
		key = in.LibraryID.String()
	}
	if in.Force {
		mode = "force"
	}
	j, _, err := a.Jobs.Enqueue(s, jobs.EnqueueInput{Kind: jobs.KindCoversGenerate, LibraryID: in.LibraryID, RequestedBy: &s.user, Payload: map[string]any{"force": in.Force}, DedupeKey: key + ":" + mode})
	return reply(w, 202, map[string]any{"job": s.job(j)}, err)
}
func (a *API) cacheStats(s scope, w http.ResponseWriter, r *http.Request) error {
	if maintenanceAccess(s.policy, nil) != nil {
		allowed := false
		for id := range s.policy.Libraries {
			if s.policy.HasLibraryManage(id) {
				allowed = true
				break
			}
		}
		if !allowed {
			return auth.ErrForbidden
		}
	}
	respond(w, 200, a.Artifacts.Stats())
	return nil
}
func (a *API) clearCache(s scope, w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Scope     string     `json:"scope"`
		LibraryID *uuid.UUID `json:"library_id,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	switch in.Scope {
	case "all":
		if err := maintenanceAccess(s.policy, nil); err != nil {
			return err
		}
		stats, err := a.Artifacts.Clear(s, "", nil)
		return reply(w, 200, stats, err)
	case "thumbs":
	default:
		return auth.ErrInvalidInput
	}
	if err := maintenanceAccess(s.policy, in.LibraryID); err != nil {
		return err
	}
	// No location join: even unavailable archives can have cached covers.
	rows, err := a.Pool.Query(s, `SELECT active_revision_id,coalesce(cover_page_no,1) FROM qi.archives WHERE active_revision_id IS NOT NULL AND ($1::uuid IS NULL OR library_id=$1)`, in.LibraryID)
	if err != nil {
		return err
	}
	var specs []media.RenderSpec
	var rev uuid.UUID
	var page int
	_, err = pgx.ForEachRow(rows, []any{&rev, &page}, func() error { specs = append(specs, media.CoverSpecs(rev, page)...); return nil })
	if err != nil {
		return err
	}
	if in.LibraryID == nil {
		stats, err := a.Artifacts.Clear(s, media.PresetThumb, specs)
		return reply(w, 200, stats, err)
	}
	stats, err := a.Artifacts.DeleteSpecs(s, specs)
	return reply(w, 200, stats, err)
}
