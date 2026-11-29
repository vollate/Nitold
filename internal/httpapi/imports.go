package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/auth"
	"quic-image/internal/importer/lrr"
)

func (a *API) previewImport(w http.ResponseWriter, r *http.Request) error {
	var id uuid.UUID
	var name string
	var src io.Reader
	r.Body = http.MaxBytesReader(w, r.Body, lrr.MaxBackupBytes+(1<<20))
	mt, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil {
		return auth.ErrInvalidInput
	}
	switch mt {
	case "multipart/form-data":
		if e = r.ParseMultipartForm(1 << 20); e != nil {
			return auth.ErrInvalidInput
		}
		defer r.MultipartForm.RemoveAll()
		id, e = uuid.Parse(r.FormValue("library_id"))
		if e != nil {
			return auth.ErrInvalidInput
		}
		name = r.FormValue("source_name")
		f, _, e := r.FormFile("file")
		if e != nil {
			return auth.ErrInvalidInput
		}
		defer f.Close()
		src = f
	case "application/json":
		var in struct {
			Library uuid.UUID       `json:"library_id"`
			Name    string          `json:"source_name"`
			Backup  json.RawMessage `json:"backup_json"`
		}
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || len(in.Backup) == 0 {
			return auth.ErrInvalidInput
		}
		src = bytes.NewReader(in.Backup)
		if in.Backup[0] == '"' {
			var text string
			if json.Unmarshal(in.Backup, &text) != nil {
				return auth.ErrInvalidInput
			}
			src = strings.NewReader(text)
		}
		id, name = in.Library, in.Name
	default:
		return auth.ErrInvalidInput
	}
	if id == uuid.Nil {
		return auth.ErrInvalidInput
	}
	if name == "" {
		name = "backup.json"
	}
	v, e := a.Imports.Preview(r.Context(), actor(r).User.ID, id, name, src)
	if e != nil {
		return e
	}
	matched, unmatched := []lrr.Match{}, []lrr.Match{}
	for _, m := range v.Matches {
		if m.ArchiveID != nil {
			matched = append(matched, m)
		} else {
			unmatched = append(unmatched, m)
		}
	}
	if v.CategoryNames == nil {
		v.CategoryNames = []string{}
	}
	respond(w, 200, map[string]any{"run_id": v.RunID, "source_id": v.SourceID, "library_id": id, "status": "preview", "summary": map[string]int{"total_archives": v.Matched + v.Unmatched + v.Ambiguous, "matched_by_sha1": v.BySHA1, "matched_by_filename": v.ByFilename, "unmatched": v.Unmatched, "ambiguous": v.Ambiguous, "total_labels": v.Labels, "total_categories": v.Categories}, "matched_samples": matched, "unmatched_samples": unmatched, "category_previews": v.CategoryNames})
	return nil
}
func (a *API) applyImport(w http.ResponseWriter, r *http.Request) error {
	id, e := pathID(r)
	if e != nil {
		return e
	}
	var in struct {
		Categories bool   `json:"import_categories"`
		Visibility string `json:"category_visibility"`
		Enable     bool   `json:"enable_categories"`
	}
	if e = decode(w, r, &in); e != nil {
		return e
	}
	v, e := a.Imports.Apply(r.Context(), actor(r).User.ID, id, lrr.ApplyOptions{SkipCategories: !in.Categories, EnableCategories: in.Enable, Visibility: in.Visibility})
	if e != nil {
		return e
	}
	a.catalogChanged(r.Context())
	respond(w, 200, map[string]any{"run_id": id, "status": "succeeded", "archives_tagged": v.Tagged, "labels_added": v.LabelsAdded, "categories_imported": v.CategoriesCreated, "categories_skipped": v.CategoriesForReview, "untag_removed": v.UntagRemoved})
	return nil
}
func (a *API) importRuns(w http.ResponseWriter, r *http.Request) error {
	lib, e := libraryFilter(r)
	if e != nil {
		return e
	}
	var out []json.RawMessage
	e = a.adminTx(r, func(tx pgx.Tx) error {
		rows, e := tx.Query(r.Context(), `SELECT to_jsonb(x) FROM (SELECT r.id AS run_id,r.source_id,s.library_id,r.status,r.created_at FROM qi.import_runs r JOIN qi.import_sources s ON s.id=r.source_id WHERE $1::uuid IS NULL OR s.library_id=$1 ORDER BY r.created_at DESC,r.id LIMIT 100) x`, lib)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		return e
	})
	return items(w, out, e)
}
