package httpapi

import (
	"archive/zip"
	"context"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/auth"
	"quic-image/internal/authz"
	"quic-image/internal/cache"
	"quic-image/internal/media"
	"quic-image/internal/media/source"
)

// Scope authorized locations to the precise immutable policy snapshot. A
// revocation, metadata mutation or policy TTL expiry changes its identity.
type locationKey struct {
	policy            *authz.UserPolicy
	archive, revision uuid.UUID
}
type locationCache struct {
	sync.Mutex
	entries map[locationKey]location
}

func (c *locationCache) clear() {
	c.Lock()
	c.entries = nil
	c.Unlock()
}

type location struct {
	manifest          [32]byte
	sourceDigest      []byte
	sourceBytes       int64
	fast              bool
	mtime             *int64
	cover             int
	library, key      string
	format            media.Format
	archive, revision uuid.UUID
}

func (a *API) location(r *http.Request, rid uuid.UUID) (loc location, err error) {
	id, p, err := a.scopedID(r)
	if err != nil {
		return loc, err
	}
	key := locationKey{p, id, rid}
	if rid != uuid.Nil {
		a.locations.Lock()
		v, ok := a.locations.entries[key]
		a.locations.Unlock()
		if ok {
			return v, nil
		}
	}
	loc.archive = id
	loc.library, loc.key, loc.format, loc.revision, err = a.Catalog.ResolveArchiveSource(r.Context(), p, id, rid)
	if rid != uuid.Nil {
		loc.revision = rid
	}
	if err != nil {
		return
	}
	var sha []byte
	err = a.Pool.QueryRow(r.Context(), `SELECT r.manifest_sha256,coalesce(a.cover_page_no,1),r.source_sha256,r.source_bytes,x.source_mtime_ns,
 coalesce(r.source_fingerprint->>'hash_mode'='prefix512k',false) OR
 (r.format='folder' AND EXISTS (SELECT FROM qi.archive_pages p WHERE p.revision_id=r.id AND p.archive_id=a.id AND p.page_no=1 AND p.content_sha256 IS NULL))
 FROM qi.archive_revisions r JOIN qi.archives a ON a.id=r.archive_id JOIN qi.archive_locations x ON x.revision_id=r.id AND x.archive_id=a.id
 WHERE r.id=$1 AND a.id=$2 AND x.storage_root=$3 AND x.object_key=$4 AND x.available`, loc.revision, id, loc.library, loc.key).Scan(&sha, &loc.cover, &loc.sourceDigest, &loc.sourceBytes, &loc.mtime, &loc.fast)
	if err != nil {
		return
	}
	if len(sha) != 32 {
		return loc, pgx.ErrNoRows
	}
	copy(loc.manifest[:], sha)
	// Cache the resolved revision, never the mutable active-revision alias.
	key.revision = loc.revision
	a.locations.Lock()
	if a.locations.entries == nil || len(a.locations.entries) >= 2048 {
		a.locations.entries = make(map[locationKey]location)
	}
	a.locations.entries[key] = loc
	a.locations.Unlock()
	return
}
func (a *API) libraryRoot(l location) (*os.Root, error) {
	base, err := os.OpenRoot(a.Config.LibraryRoot)
	if err != nil {
		return nil, err
	}
	root, err := base.OpenRoot(filepath.Clean(l.library))
	base.Close()
	return root, err
}
func (a *API) openSource(ctx context.Context, l location) (media.MediaSource, func(), error) {
	root, err := a.libraryRoot(l)
	if err != nil {
		return nil, nil, err
	}
	s, err := a.Sources.Open(root, l.key, l.format)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	if l.fast {
		if err := source.VerifyRevision(ctx, s, l.sourceDigest, true, l.mtime); err != nil {
			s.Close()
			root.Close()
			return nil, nil, err
		}
	}
	return s, func() { s.Close(); root.Close() }, nil
}

type manifestPage struct {
	Width, Height int
	Number        int
	Key, MIME     string
	Size          int64
	SHA           []byte
}

const pageCols = `p.page_no,p.source_member_key,p.media_type,p.source_bytes,p.content_sha256,p.width,p.height`

func (p *manifestPage) dest() []any {
	return []any{&p.Number, &p.Key, &p.MIME, &p.Size, &p.SHA, &p.Width, &p.Height}
}

func (p manifestPage) openMember(ctx context.Context, s media.MediaSource, fast bool) (io.ReadCloser, string, int64, error) {
	r, mt, n, err := s.OpenPage(ctx, p.Key)
	if err != nil {
		return nil, "", 0, err
	}
	// A fast PDF manifest describes virtual pages; PNG lengths are only known after rendering.
	virtual := fast && s.Format() == media.FormatPDF && p.Size == 0
	if n <= 0 || n > media.MaxPageBytes || (n != p.Size && !virtual) || (!fast && mt != p.MIME) {
		r.Close()
		return nil, "", 0, source.ErrSourceChanged
	}
	return r, mt, n, nil
}

// SetJSON skips unusually large chunks that exceed the Redis value limit.
const manifestChunkPages = 64

func (a *API) manifestPage(ctx context.Context, l location, n int, needDimensions bool) (manifestPage, error) {
	chunk := (n - 1) / manifestChunkPages
	first := chunk*manifestChunkPages + 1
	key := a.Redis.ManifestKey(l.revision, l.manifest, chunk)
	var pages []manifestPage
	if a.Redis.GetJSON(ctx, key, &pages) == nil {
		for _, p := range pages {
			if p.Number == n && (!needDimensions || p.Width > 0) {
				return p, nil
			}
		}
		// Older two-page chunks may omit this page. A tile can also race
		// dimension enrichment and still see a header-only manifest.
	}
	rows, err := a.Pool.Query(ctx, `SELECT `+pageCols+` FROM qi.archive_pages p WHERE p.archive_id=$1 AND p.revision_id=$2 AND p.page_no >= $3 AND p.page_no < $4 ORDER BY p.page_no`, l.archive, l.revision, first, first+manifestChunkPages)
	if err != nil {
		return manifestPage{}, err
	}
	pages, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (p manifestPage, err error) { err = r.Scan(p.dest()...); return })
	if err != nil {
		return manifestPage{}, err
	}
	_ = a.Redis.SetJSON(ctx, key, pages, cache.ManifestTTL)
	for _, p := range pages {
		if p.Number == n {
			return p, nil
		}
	}
	return manifestPage{}, pgx.ErrNoRows
}
func setMediaHeaders(w http.ResponseWriter, mime, tag string) {
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("ETag", tag)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Vary", "Cookie")
}

func notModified(w http.ResponseWriter, r *http.Request, mime, tag string) bool {
	for _, v := range r.Header.Values("If-None-Match") {
		for _, x := range strings.Split(v, ",") {
			x = strings.TrimSpace(x)
			if x == "*" || strings.TrimPrefix(x, "W/") == strings.TrimPrefix(tag, "W/") {
				setMediaHeaders(w, mime, tag)
				w.WriteHeader(http.StatusNotModified)
				return true
			}
		}
	}
	return false
}
func streamResponse(w http.ResponseWriter, src io.Reader, size int64) {
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(200)
	if n, err := io.Copy(w, src); err != nil || n != size {
		panic(http.ErrAbortHandler)
	}
}
func (a *API) originalPage(w http.ResponseWriter, r *http.Request, l location, p manifestPage) error {
	ctx := r.Context()
	tag := "W/" + strconv.Quote(l.revision.String()+":"+strconv.Itoa(p.Number))
	if len(p.SHA) == 32 {
		tag = strconv.Quote(hex.EncodeToString(p.SHA))
	}
	if notModified(w, r, p.MIME, tag) {
		return nil
	}
	s, close, err := a.openSource(ctx, l)
	if err != nil {
		return err
	}
	defer close()
	raw, mime, size, err := p.openMember(ctx, s, l.fast)
	if err != nil {
		return err
	}
	defer raw.Close()
	setMediaHeaders(w, mime, tag)
	streamResponse(w, raw, size)
	return nil
}

func (a *API) page(cover bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		var rid uuid.UUID
		var number int
		var err error
		if !cover {
			rid, err = uuid.Parse(chi.URLParam(r, "rid"))
			if err != nil || rid == uuid.Nil {
				return pgx.ErrNoRows
			}
			number, err = strconv.Atoi(chi.URLParam(r, "pageNo"))
			if err != nil || number < 1 || number > media.MaxArchivePages {
				return pgx.ErrNoRows
			}
		}
		l, err := a.location(r, rid)
		if err != nil {
			return err
		}
		if cover {
			number = l.cover
		}
		tile := chi.URLParam(r, "tile")
		p, err := a.manifestPage(ctx, l, number, tile != "")
		if err != nil {
			return err
		}
		q := r.URL.Query()
		preset, format := q.Get("preset"), q.Get("format")
		if preset == "" {
			preset = media.PresetOriginal
			if cover {
				preset = media.PresetThumb
			}
		}
		switch format {
		case "", "auto":
			format = "jpeg"
		case "webp", "jpeg", "png":
		default:
			return auth.ErrInvalidInput
		}
		if tile != "" {
			preset = "tile"
		}
		if preset == media.PresetOriginal {
			return a.originalPage(w, r, l, p)
		}
		width := media.PresetThumbWidth
		switch preset {
		case media.PresetDesktop:
			width = media.PresetDesktopWidth
		case "tile":
			if tile == "" {
				return auth.ErrInvalidInput
			}
			width = 0
		case media.PresetThumb:
		default:
			return auth.ErrInvalidInput
		}
		spec := media.RenderSpec{RevisionID: l.revision, PageNo: p.Number, Preset: preset, MaxWidth: width, Format: format, Quality: 85}
		if tile != "" {
			idx, e := strconv.Atoi(tile)
			rects := media.ComputeTiles(p.Width, p.Height)
			if e != nil || idx < 0 || idx >= len(rects) {
				return pgx.ErrNoRows
			}
			t := rects[idx]
			spec.CropX, spec.CropY, spec.CropW, spec.CropH = t.X, t.Y, t.Width, t.Height
			if q.Has("max_width") {
				w, e := strconv.Atoi(q.Get("max_width"))
				if e != nil || w < 1 || w > media.WebPMaxDimension {
					return auth.ErrInvalidInput
				}
				spec.MaxWidth = min(w, t.Width)
			}
		}
		art, err := a.Artifacts.GetOrRender(ctx, spec, func(ctx context.Context) ([]byte, string, error) {
			s, close, err := a.openSource(ctx, l)
			if err != nil {
				return nil, "", err
			}
			defer close()
			raw, mt, n, err := p.openMember(ctx, s, l.fast)
			if err != nil {
				return nil, "", err
			}
			defer raw.Close()
			data, err := io.ReadAll(io.LimitReader(raw, n+1))
			if err != nil {
				return nil, "", err
			}
			if int64(len(data)) != n {
				return nil, "", source.ErrSourceChanged
			}

			return data, mt, nil
		}, a.Renderer)
		if err != nil {
			return err
		}
		f, err := os.Open(art.BlobPath)
		if err != nil {
			return err
		}
		defer f.Close()
		tag := strconv.Quote(art.SHA256)
		if !notModified(w, r, art.MIME, tag) {
			setMediaHeaders(w, art.MIME, tag)
			streamResponse(w, f, art.Bytes)
		}
		return nil
	}
}

// Bound revocation latency independently of archive size and transfer rate.
type downloadWriter struct {
	io.Writer
	check func() error
	last  time.Time
}

func (d *downloadWriter) Write(b []byte) (int, error) {
	if time.Since(d.last) >= 5*time.Second {
		if err := d.check(); err != nil {
			return 0, err
		}
		d.last = time.Now()
	}
	return d.Writer.Write(b)
}
func (a *API) download(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	l, err := a.location(r, uuid.Nil)
	if err != nil {
		return err
	}
	if !a.Limiter.Allow(ctx, actor(r).User.ID.String(), "download") {
		problem(w, 429, "rate_limited")
		return nil
	}
	cookie, err := r.Cookie(a.cookieName())
	if err != nil {
		return auth.ErrSessionInvalid
	}
	principal := actor(r)
	writer := &downloadWriter{Writer: w, last: time.Now(), check: func() error {
		h := principal.Session.TokenHash
		gen := a.Cache.Generation()
		s, hit := a.Cache.GetSession(h)
		if !hit {
			p, err := a.Auth.AuthenticateSession(ctx, cookie.Value)
			if err != nil {
				return err
			}
			s = cache.SessionEntry{SessionID: p.Session.ID, UserID: p.User.ID, LoginKey: p.User.LoginKey, DisplayName: p.User.DisplayName, Role: p.User.Role, Status: p.User.Status, SessionEpoch: p.User.SessionEpoch, ExpiresAt: p.Session.ExpiresAt, IdleExpiresAt: p.Session.IdleExpiresAt}
			a.Cache.PutSession(h, s, gen)
		}
		if s.UserID != principal.User.ID || s.SessionID != principal.Session.ID {
			return auth.ErrSessionInvalid
		}
		// Reuse archive visibility only under the current policy snapshot.
		_, err := a.location(r, l.revision)
		return err
	}}
	if l.format != media.FormatFolder {
		root, err := a.libraryRoot(l)
		if err != nil {
			return err
		}
		file, err := source.OpenRawArchive(root, l.key, l.format)
		root.Close()
		if err != nil {
			return err
		}
		defer file.Close()
		return streamRawDownload(w, r, l, file, writer)
	}
	s, close, err := a.openSource(ctx, l)
	if err != nil {
		return err
	}
	defer close()
	rows, err := a.Pool.Query(ctx, `SELECT `+pageCols+` FROM qi.archive_pages p WHERE p.archive_id=$1 AND p.revision_id=$2 ORDER BY p.page_no`, l.archive, l.revision)
	if err != nil {
		return err
	}
	pages, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p manifestPage, err error) { err = r.Scan(p.dest()...); return })
	if err != nil {
		return err
	}
	for _, p := range pages {
		if !fs.ValidPath(p.Key) || strings.ContainsAny(p.Key, `/\`) {
			return source.ErrSourceChanged
		}
	}
	if downloadHeaders(w, r, l, ".zip", "application/zip") {
		return nil
	}
	w.WriteHeader(200)
	zw := zip.NewWriter(writer)
	for _, p := range pages {
		raw, _, _, err := p.openMember(ctx, s, l.fast)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: p.Key, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(dst, raw)
		}
		raw.Close()
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if zw.Close() != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

func downloadHeaders(w http.ResponseWriter, r *http.Request, l location, ext, mime string) bool {
	tag := strconv.Quote(hex.EncodeToString(l.sourceDigest))
	if l.fast || l.format == media.FormatFolder {
		tag = "W/" + tag
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+l.archive.String()+ext+`"`)
	if notModified(w, r, mime, tag) {
		return true
	}
	setMediaHeaders(w, mime, tag)
	return false
}

func streamRawDownload(w http.ResponseWriter, r *http.Request, l location, file media.RawFileSource, dst io.Writer) error {
	raw, n, ext, err := file.OpenRaw(r.Context())
	if err != nil {
		return err
	}
	defer raw.Close()
	if n != l.sourceBytes {
		return source.ErrSourceChanged
	}
	if downloadHeaders(w, r, l, ext, archiveContentTypes[ext]) {
		return nil
	}
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	w.WriteHeader(200)
	if count, err := io.Copy(dst, raw); err != nil || count != n {
		panic(http.ErrAbortHandler)
	}
	return nil
}

var archiveContentTypes = map[string]string{
	".cbz": "application/zip", ".zip": "application/zip",
	".rar": "application/vnd.rar", ".cbr": "application/vnd.rar",
	".7z": "application/x-7z-compressed", ".cb7": "application/x-7z-compressed",
	".tar": "application/x-tar", ".tgz": "application/gzip", ".tar.gz": "application/gzip",
	".tzst": "application/zstd", ".tar.zst": "application/zstd", ".pdf": "application/pdf",
}
