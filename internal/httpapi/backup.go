package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/backup"
)

func (a *API) backupStats(w http.ResponseWriter, r *http.Request) error {
	var stats backup.Stats
	err := a.adminTx(r, func(tx pgx.Tx) error { var err error; stats, err = backup.Counts(r.Context(), tx); return err })
	return reply(w, 200, stats, err)
}
func (a *API) exportBackup(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	format := q.Get("format")
	if !q.Has("format") {
		format = "nitold"
	}
	if format != "nitold" && format != "lrr" {
		return auth.ErrInvalidInput
	}
	lib, err := libraryFilter(r)
	if err != nil || (q.Has("library_id") && lib == nil) {
		return auth.ErrInvalidInput
	}
	personal := q.Get("include_personal") == "1" || q.Get("include_personal") == "true"
	at := time.Now().UTC()
	var doc any
	err = a.adminTx(r, func(tx pgx.Tx) error {
		var err error
		if format == "lrr" {
			doc, err = backup.LRR(r.Context(), tx, lib)
		} else {
			doc, err = backup.Nitold(r.Context(), tx, lib, personal, at)
		}
		return err
	})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+format+`-backup-`+at.Format("20060102-150405")+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := json.NewEncoder(w).Encode(doc); err != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}
