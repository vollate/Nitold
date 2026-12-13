package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/media"
)

const maxDownloadTickets = 1024

type downloadTicket struct {
	user    uuid.UUID
	ids     []uuid.UUID
	expires time.Time
}

type downloadTickets struct {
	mu      sync.Mutex
	entries map[[32]byte]downloadTicket
}

// Sweep on insertion so abandoned tickets cannot consume capacity indefinitely.
// Only token hashes and IDs are retained, never grants or source paths.
func (t *downloadTickets) issue(user uuid.UUID, ids []uuid.UUID) (string, error) {
	token, hash, err := auth.GenerateToken()
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for key, ticket := range t.entries {
		if !now.Before(ticket.expires) {
			delete(t.entries, key)
		}
	}
	if len(t.entries) >= maxDownloadTickets {
		return "", nil
	}
	if t.entries == nil {
		t.entries = make(map[[32]byte]downloadTicket)
	}
	t.entries[hash] = downloadTicket{user, slices.Clone(ids), now.Add(time.Minute)}
	return token, nil
}

func (t *downloadTickets) consume(token string, user uuid.UUID) []uuid.UUID {
	hash := auth.TokenHash(token)
	t.mu.Lock()
	defer t.mu.Unlock()
	ticket, ok := t.entries[hash]
	if !ok || ticket.user != user {
		return nil
	}
	delete(t.entries, hash)
	if !time.Now().Before(ticket.expires) {
		return nil
	}
	return ticket.ids
}

func (a *API) createBatchDownload(w http.ResponseWriter, r *http.Request) error {
	var in selection
	if err := decode(w, r, &in); err != nil || !readmodel.ValidBatchIDs(in.IDs) {
		return auth.ErrInvalidInput
	}
	ctx, user := r.Context(), actor(r).User.ID
	if !a.Limiter.Allow(ctx, user.String(), "download") {
		problem(w, 429, "rate_limited")
		return nil
	}
	policy, err := a.primaryPolicy(r)
	if err != nil {
		return err
	}
	for _, id := range in.IDs {
		if _, _, _, _, err := a.Catalog.ResolveArchiveSource(ctx, policy, id, uuid.Nil); err != nil {
			return err
		}
	}
	token, err := a.downloads.issue(user, in.IDs)
	if err != nil {
		return err
	}
	if token == "" {
		problem(w, 429, "rate_limited")
		return nil
	}
	respond(w, 200, map[string]string{"url": "/media/v1/downloads/" + token})
	return nil
}

func (a *API) batchDownload(w http.ResponseWriter, r *http.Request) error {
	ids := a.downloads.consume(chi.URLParam(r, "token"), actor(r).User.ID)
	if len(ids) == 0 {
		return pgx.ErrNoRows
	}
	var current location
	writer, err := a.newDownloadWriter(w, r, &current)
	if err != nil {
		return err
	}
	// Resolve all active revisions before committing a successful response.
	// A later policy change invalidates the cached location for each revision.
	revisions := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		l, err := a.locationFor(r, id, uuid.Nil)
		if err != nil {
			return err
		}
		revisions[i] = l.revision
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `attachment; filename="nitold-selection-`+strconv.Itoa(len(ids))+`.zip"`)
	w.WriteHeader(200)
	z := newDownloadZip(writer)
	names := make(downloadNames, len(ids))
	for i, id := range ids {
		current, err = a.locationFor(r, id, revisions[i])
		if err != nil || a.writeSelectionItem(r.Context(), z, names, current) != nil || z.Flush() != nil {
			// Never finish a partial ZIP or append a JSON error to its bytes.
			panic(http.ErrAbortHandler)
		}
	}
	if z.Close() != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

// Reserve a single namespace for both files and folder prefixes, including
// titles already ending in a numeric suffix and case-insensitive collisions.
type downloadNames map[string]bool

func (used downloadNames) next(l location, ext string) string {
	name := downloadFilename(l.title, ext, l.archive)
	stem := strings.TrimSuffix(name, ext)
	for n := 2; used[strings.ToLower(name)]; n++ {
		suffix := " (" + strconv.Itoa(n) + ")" + ext
		name = truncateStem(stem, 255-len(suffix)) + suffix
	}
	used[strings.ToLower(name)] = true
	return name
}

// Keep at most one source and its bounded page manifest open at a time.
func (a *API) writeSelectionItem(ctx context.Context, z downloadZip, names downloadNames, l location) error {
	if l.format == media.FormatFolder {
		s, close, err := a.openSource(ctx, l)
		if err != nil {
			return err
		}
		defer close()
		pages, err := a.folderPages(ctx, l)
		if err != nil {
			return err
		}
		return z.folder(ctx, names.next(l, "")+"/", s, l.fast, pages)
	}
	file, err := a.openDownloadArchive(ctx, l)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, ext, err := l.openRaw(ctx, file)
	if err != nil {
		return err
	}
	return z.store(names.next(l, ext), raw, l.sourceBytes)
}
