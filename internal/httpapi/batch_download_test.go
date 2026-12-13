package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog"
	"nitold/internal/config"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media/source"
)

func TestBatchDownloadInvalidSelection(t *testing.T) {
	a := new(API)
	id := uuid.NewString()
	ids := make([]uuid.UUID, 201)
	for i := range ids {
		ids[i] = uuid.New()
	}
	large, err := json.Marshal(selection{IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{}`, `{"archive_ids":[]}`, `{"archive_ids":[null]}`, `{"archive_ids":["bad"]}`,
		`{"archive_ids":["` + uuid.Nil.String() + `"]}`,
		`{"archive_ids":["` + id + `","` + strings.ToUpper(id) + `"]}`, string(large),
	} {
		w := httptest.NewRecorder()
		handle(a.createBatchDownload)(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"invalid_request"`) {
			t.Fatalf("invalid selection: %d %s", w.Code, w.Body)
		}
	}
	// The largest valid request reaches the download limiter (no key: fail closed).
	a.Limiter = cache.NewRateLimiter(nil, nil)
	valid, err := json.Marshal(selection{IDs: ids[:200]})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handle(a.createBatchDownload)(w, httptest.NewRequest("POST", "/", bytes.NewReader(valid)))
	if w.Code != 429 {
		t.Fatalf("valid selection: %d %s", w.Code, w.Body)
	}
}

func TestDownloadTickets(t *testing.T) {
	var tickets downloadTickets
	user, id := uuid.New(), uuid.New()
	issue := func() string {
		t.Helper()
		token, err := tickets.issue(user, []uuid.UUID{id})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := issue()
	if got := tickets.consume(token, uuid.New()); got != nil {
		t.Fatal("wrong owner accepted")
	}
	results := make(chan []uuid.UUID, 16)
	for range cap(results) {
		go func() { results <- tickets.consume(token, user) }()
	}
	var wins int
	for range cap(results) {
		if ids := <-results; len(ids) == 1 && ids[0] == id {
			wins++
		}
	}
	if wins != 1 || tickets.consume(token, user) != nil {
		t.Fatalf("ticket redeemed %d times", wins)
	}
	expired := downloadTicket{user, []uuid.UUID{id}, time.Now().Add(-time.Second)}
	tickets.entries[auth.TokenHash(token)] = expired
	if tickets.consume(token, user) != nil {
		t.Fatal("expired ticket accepted")
	}
	for range maxDownloadTickets {
		tickets.entries[auth.TokenHash(uuid.NewString())] = downloadTicket{user, []uuid.UUID{id}, time.Now().Add(time.Minute)}
	}
	if issue() != "" {
		t.Fatal("capacity exceeded")
	}
	for key := range tickets.entries {
		tickets.entries[key] = expired
		break
	}
	if issue() == "" || len(tickets.entries) != maxDownloadTickets {
		t.Fatal("expired ticket not reclaimed")
	}
}

func TestDownloadNames(t *testing.T) {
	names := make(downloadNames)
	for _, tc := range []struct{ title, ext, want string }{
		{"../星空.CBZ", ".cbz", "星空.cbz"},
		{"星空 (2)", ".cbz", "星空 (2).cbz"},
		{"星空", ".cbz", "星空 (3).cbz"},
		{"星空.CBZ", "", "星空.CBZ (2)"},
		{"CON", "", "_CON"},
		{"..", "", uuid.Nil.String()},
	} {
		if got := names.next(location{title: tc.title}, tc.ext); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	l := location{title: strings.Repeat("汉", 100)}
	names.next(l, ".tar.gz")
	if got := names.next(l, ".tar.gz"); !utf8.ValidString(got) || len(got) > 255 || !strings.HasSuffix(got, " (2).tar.gz") {
		t.Fatalf("invalid long name: %q", got)
	}
}

// ZIP may buffer a small header, but must emit data before requesting EOF.
type zipProbe struct {
	dst  *bytes.Buffer
	sent int
}

func (p *zipProbe) Read(b []byte) (int, error) {
	if p.sent == 64<<10 {
		if p.dst.Len() == 0 {
			return 0, io.ErrNoProgress
		}
		return 0, io.EOF
	}
	n := min(len(b), 64<<10-p.sent)
	clear(b[:n])
	p.sent += n
	return n, nil
}

func TestSelectionZipStreams(t *testing.T) {
	var dst bytes.Buffer
	z := newDownloadZip(&dst)
	if err := z.store("book.cbz", io.NopCloser(&zipProbe{dst: &dst}), 64<<10); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSelectionZipRechecksSession(t *testing.T) {
	a := API{Cache: cache.NewAuthCache(time.Minute, nil)}
	token, hash, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	var principal auth.Principal
	principal.User.ID = uuid.New()
	principal.Session.ID, principal.Session.TokenHash = uuid.New(), hash
	ctx := context.WithValue(t.Context(), principalKey{}, principal)
	r := httptest.NewRequestWithContext(ctx, "GET", "/media/v1/downloads/token", nil)
	r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: token})
	w := httptest.NewRecorder()
	writer, err := a.newDownloadWriter(w, r, &location{})
	if err != nil {
		t.Fatal(err)
	}
	// A different session, even for the same owner, must stop the stream.
	expires := time.Now().Add(time.Hour)
	a.Cache.PutSession(hash, cache.SessionEntry{SessionID: uuid.New(), UserID: principal.User.ID, ExpiresAt: expires, IdleExpiresAt: expires}, a.Cache.Generation())
	writer.last = time.Now().Add(-5 * time.Second)
	z := newDownloadZip(writer)
	err = z.store("book.cbz", io.NopCloser(&zipProbe{dst: w.Body}), 64<<10)
	if !errors.Is(err, auth.ErrSessionInvalid) || w.Body.Len() != 0 {
		t.Fatalf("session check: error=%v, wrote %d bytes", err, w.Body.Len())
	}
}

func TestBatchDownloadRoutes(t *testing.T) {
	ctx, pool := t.Context(), jobstest.Pool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, sql, args...); check(err) }
	cfg := config.Config{LibraryRoot: t.TempDir(), PublicBaseURL: "https://test.invalid", RateLimitKey: []byte("test"), SessionIdleTTL: time.Hour, SessionAbsoluteTTL: time.Hour, Argon2: config.Argon2Params{MemoryKiB: 32, Iterations: 1}}
	svc, err := auth.NewService(pool, cfg, nil)
	check(err)
	a := API{Config: cfg, Pool: pool, Auth: svc, ACL: authz.NewLoader(pool), Cache: cache.NewAuthCache(time.Minute, nil), Limiter: cache.NewRateLimiter(nil, cfg.RateLimitKey), Sources: source.Opener{}}
	a.Catalog = catalog.NewService(pool, a.ACL, auth.ErrForbidden)
	router := a.Router()
	type login struct {
		id          uuid.UUID
		token, csrf string
	}
	user := func(name string) login {
		t.Helper()
		id, sid := uuid.New(), uuid.New()
		token, hash, err := auth.GenerateToken()
		check(err)
		csrf, ch, err := auth.GenerateCSRF(sid)
		check(err)
		exec(`INSERT INTO qi.users(id,login_key,display_name) VALUES($1,$2,$2)`, id, name)
		exec(`INSERT INTO qi.sessions(id,user_id,token_hash,csrf_hash,session_epoch,expires_at,idle_expires_at) VALUES($1,$2,$3,$4,1,now()+interval '1 hour',now()+interval '1 hour')`, sid, id, hash[:], ch[:])
		return login{id, token, csrf}
	}
	owner, other := user("owner"), user("other")
	lib := uuid.New()
	exec(`INSERT INTO qi.libraries(id,name,root_path) VALUES($1,'Books','main')`, lib)
	exec(`INSERT INTO qi.library_grants(library_id,user_id,can_manage) VALUES($1,$2,false)`, lib, owner.id)
	write := func(name string, data []byte) {
		t.Helper()
		path := filepath.Join(cfg.LibraryRoot, "main", name)
		check(os.MkdirAll(filepath.Dir(path), 0700))
		check(os.WriteFile(path, data, 0400))
	}
	var page bytes.Buffer
	check(png.Encode(&page, image.NewGray(image.Rect(0, 0, 2, 2))))
	book := func(name string) []byte {
		t.Helper()
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, err := z.Create(name)
		check(err)
		_, err = f.Write(page.Bytes())
		check(err)
		check(z.Close())
		return b.Bytes()
	}
	first, second := book("a.png"), book("b.png")
	write("a/星空.cbz", first)
	write("b/星空.cbz", second)
	write("星空/01.png", page.Bytes())
	write("星空/02.png", page.Bytes())
	write("星空/private.txt", []byte("not a page"))
	write("星空/.hidden.png", page.Bytes())
	report, err := catalog.NewScanner(pool, a.Sources, cfg.LibraryRoot).ScanLibrary(ctx, lib)
	check(err)
	if report.Created != 3 {
		t.Fatalf("scan: %+v", report)
	}
	var ids []uuid.UUID
	check(pool.QueryRow(ctx, `SELECT array_agg(archive_id ORDER BY object_key COLLATE "C") FROM qi.archive_locations WHERE library_id=$1`, lib).Scan(&ids))
	body, err := json.Marshal(selection{IDs: ids})
	check(err)
	call := func(u login, method, path string, body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if u.token != "" {
			r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: u.token})
		}
		if method == "POST" {
			r.Header.Set("Origin", cfg.PublicBaseURL)
			r.Header.Set("X-CSRF-Token", u.csrf)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		return w
	}
	const path = "/api/v1/archives/download"
	bad := owner
	bad.csrf = ""
	call(login{}, "POST", path, body, 401)
	call(bad, "POST", path, body, 403)
	call(other, "POST", path, body, 404)
	issue := func() string {
		t.Helper()
		w := call(owner, "POST", path, body, 200)
		var out struct{ URL string }
		check(json.Unmarshal(w.Body.Bytes(), &out))
		raw, ok := strings.CutPrefix(out.URL, "/media/v1/downloads/")
		token, err := base64.RawURLEncoding.DecodeString(raw)
		if !ok || err != nil || len(token) != 32 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("ticket response: %s %v", w.Body, w.Header())
		}
		return out.URL
	}
	url := issue()
	call(login{}, "GET", url, nil, 401)
	call(other, "GET", url, nil, 404)
	w := call(owner, "GET", url, nil, 200)
	call(owner, "GET", url, nil, 404)
	for key, want := range map[string]string{
		"Content-Type": "application/zip", "Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff",
		"Content-Disposition": `attachment; filename="nitold-selection-3.zip"`,
	} {
		if got := w.Result().Header.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	check(err)
	want := map[string][]byte{"星空.cbz": first, "星空 (2).cbz": second, "星空/01.png": page.Bytes(), "星空/02.png": page.Bytes()}
	for _, f := range zr.File {
		raw, err := f.Open()
		check(err)
		data, err := io.ReadAll(raw)
		check(err)
		check(raw.Close())
		if expected, ok := want[f.Name]; !ok || f.Method != zip.Store || !bytes.Equal(data, expected) {
			t.Fatalf("unexpected ZIP member %q, method %d, size %d", f.Name, f.Method, len(data))
		}
		delete(want, f.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing %d ZIP entries", len(want))
	}
	// An issued ticket is not a grant. A change to the last item must be
	// detected before any bytes from the first are sent.
	url = issue()
	exec(`UPDATE qi.archive_locations SET available=false WHERE archive_id=$1`, ids[2])
	call(owner, "GET", url, nil, 404)
	call(owner, "GET", url, nil, 404)
}
