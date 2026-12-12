package integration

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nitold/internal/app"
	"nitold/internal/media"

	"github.com/google/uuid"
)

func comics(t *testing.T, root string) (pages map[string][]byte, cbz []byte) {
	t.Helper()
	dir := filepath.Join(root, "main")
	check(t, os.MkdirAll(filepath.Join(dir, "folder-b"), 0700))
	pages = map[string][]byte{}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, i := range []int{2, 10, 1} {
		name := fmt.Sprintf("page%d.png", i)
		var page bytes.Buffer
		check(t, png.Encode(&page, image.NewRGBA(image.Rect(0, 0, 640+i, 16))))
		pages[name] = page.Bytes()
		// Original reads, probes and derivatives must reopen the same legacy ZIP
		// member by the normalized key persisted in PostgreSQL.
		w, err := zw.Create(`.\` + "\x95\x5c" + `\` + name)
		check(t, err)
		_, err = w.Write(page.Bytes())
		check(t, err)
		if i != 10 {
			check(t, os.WriteFile(filepath.Join(dir, "folder-b", name), page.Bytes(), 0600))
		}
	}
	check(t, zw.Close())
	check(t, os.WriteFile(filepath.Join(dir, "comic-a.cbz"), buf.Bytes(), 0600))
	check(t, os.WriteFile(filepath.Join(dir, "folder-b/.DS_Store"), []byte("ignored"), 0600))
	return pages, buf.Bytes()
}

func startWorker(t *testing.T) (string, func()) {
	t.Helper()
	bin := os.Getenv("NITOLD_TEST_MEDIA_WORKER")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "nitold-media-worker")
		cmd := exec.CommandContext(t.Context(), "go", "build", "-race", "-o", bin, "../../cmd/nitold-media-worker")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build worker: %v: %s", err, out)
		}
	}
	sock := filepath.Join(t.TempDir(), "m.sock")
	cmd := exec.Command(bin, "supervise", "--socket", sock, "--pool-size", "1")
	cmd.Stderr = os.Stderr
	check(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case err := <-done:
			check(t, err)
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Fatal("worker did not stop")
		}
	}
	t.Cleanup(stop)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		c, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
		if err == nil {
			c.Close()
			return "unix://" + sock, stop
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("worker failed to listen")
	return "", nil
}

func (h apiTest) get(path string, s session) obj {
	h.t.Helper()
	v, _ := h.call("GET", "/api/v1/"+path, 200, nil, s, "")
	return v
}
func (h apiTest) fetch(path string, s session, status int, etag string) (http.Header, []byte) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), "GET", h.base+path, nil)
	check(h.t, err)
	if s.cookie != nil {
		req.AddCookie(s.cookie)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := h.client.Do(req)
	check(h.t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	check(h.t, err)
	if res.StatusCode != status {
		h.t.Fatalf("GET %s: got %d want %d: %.200s", path, res.StatusCode, status, data)
	}
	if status >= 400 && (res.Header.Get("Content-Type") != "application/json" || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("ETag") != "") {
		h.t.Fatalf("error headers %v", res.Header)
	}
	return res.Header, data
}

func assertDownloadName(t *testing.T, headers http.Header, want string) {
	t.Helper()
	value := headers.Get("Content-Disposition")
	kind, params, err := mime.ParseMediaType(value)
	if err != nil || kind != "attachment" || params["filename"] != want || !strings.Contains(value, `filename*=UTF-8''`) {
		t.Fatalf("download name: want %q, got %q (%v)", want, value, err)
	}
}

func assertFields(t *testing.T, v, want obj) {
	t.Helper()
	for k, x := range want {
		if y, ok := v[k]; !ok || y != x {
			t.Fatalf("field %s: got %v want %v in %v", k, y, x, v)
		}
	}
}

func assertUntagged(t *testing.T, archive obj) {
	t.Helper()
	assertFields(t, archive, obj{"is_untagged": true})
	if labels, ok := archive["labels"].([]any); !ok || len(labels) != 0 {
		t.Fatalf("expected labels: [], got %v", archive["labels"])
	}
}

func (h apiTest) untagLabelID(boss session) float64 {
	h.t.Helper()
	for _, item := range h.get("admin/labels", boss)["items"].([]any) {
		label := item.(obj)
		if label["normalized_key"] == ":untag" {
			assertFields(h.t, label, obj{"is_system": true})
			return label["id"].(float64)
		}
	}
	h.t.Fatal("admin/labels missing :untag")
	return 0
}

func firstLabel(t *testing.T, v obj, key string) obj {
	t.Helper()
	assertFields(t, v, obj{"is_untagged": false})
	labels := v["labels"].([]any)
	if len(labels) != 1 {
		t.Fatal(labels)
	}
	l := labels[0].(obj)
	assertFields(t, l, obj{"normalized_key": key, "is_system": false})
	return l
}

func TestM1E2E(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("run tests/integration/verify-docker.sh for live M1 verification")
	}
	cfg, _ := database(t, owner, redis)
	cfg.LibraryRoot = t.TempDir()
	pages, zipBytes := comics(t, cfg.LibraryRoot)
	mainDir := filepath.Join(cfg.LibraryRoot, "main")
	check(t, os.Rename(filepath.Join(mainDir, "comic-a.cbz"), filepath.Join(mainDir, "comic-a.rar")))
	endpoint, stopWorker := startWorker(t)
	cfg.MediaEndpoint = endpoint
	ts := httptest.NewUnstartedServer(nil)
	defer ts.Close()
	cfg.PublicBaseURL = "https://" + ts.Listener.Addr().String()
	a, err := app.New(t.Context(), cfg)
	check(t, err)
	defer a.Close()
	_, err = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, err)
	ts.Config.Handler = a.Handler
	ts.StartTLS()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	ready, _ := h.call("GET", "/readyz", 200, nil, session{}, "")
	if ready["redis"] != "ok" {
		t.Fatal("Redis is not live")
	}
	boss := h.login("admin")
	lib := h.post("admin/libraries", 201, obj{"name": "Comics", "root_path": "main"}, boss)["id"].(string)
	grant := "admin/libraries/" + lib + "/grants"
	users := map[string]string{}
	for _, role := range []string{"manager", "user"} {
		id := h.post("admin/users", 201, obj{"login": role, "name": role, "role": role, "password": "secret"}, boss)["id"].(string)
		users[role] = id
		h.post(grant, 204, obj{"user_id": id, "can_manage": role == "manager"}, boss)
	}
	mgr, reader := h.login("manager"), h.login("user")
	scan := "libraries/" + lib + "/scan"
	h.call("POST", "/api/v1/auth/csrf", 403, nil, mgr, "https://wrong.test")
	rot := h.post("auth/csrf", 200, nil, session{mgr.cookie, ""})["csrf_token"].(string)
	if rot == mgr.csrf || rot == "" {
		t.Fatal("not rotated")
	}
	h.post(scan, 403, nil, mgr)
	mgr.csrf = rot
	h.post(scan, 403, nil, reader)
	report := h.post(scan, 200, nil, mgr)
	assertFields(t, report, obj{"created": 2., "discovered": 2., "failed": 0.})
	if len(report["errors"].([]any)) != 0 {
		t.Fatal(report)
	}
	assertFields(t, h.post(scan, 200, nil, mgr), obj{"skipped": 2.})
	assertFields(t, h.get("libraries", reader)["items"].([]any)[0].(obj), obj{"can_manage": false, "archive_count": 2., "root_path": "main"})
	assertFields(t, h.get("libraries", mgr)["items"].([]any)[0].(obj), obj{"can_manage": true})
	results := h.get("archives?library_id="+lib+"&sort=title&order=asc&limit=2&offset=0", reader)
	assertFields(t, results, obj{"total": 2.})
	archives := results["items"].([]any)
	book, folder := archives[0].(obj), archives[1].(obj)
	assertFields(t, book, obj{"title": "comic-a", "page_count": 3., "format": "zip"})
	assertFields(t, folder, obj{"title": "folder-b", "page_count": 2., "format": "folder"})
	assertUntagged(t, book)
	assertUntagged(t, folder)
	untag := h.untagLabelID(boss)
	bookID, folderID := book["id"].(string), folder["id"].(string)
	detail := "archives/" + bookID
	rev := book["active_revision_id"].(string)
	cover := "/media/v1/" + detail + "/cover"
	page := "/media/v1/" + detail + "/revisions/" + rev + "/pages/"
	download := "/media/v1/" + detail + "/download"
	fp := "/media/v1/archives/" + folderID
	folderPage := fp + "/revisions/" + folder["active_revision_id"].(string) + "/pages/1"
	manifest := h.get(detail, reader)["pages"].([]any)
	for i, n := range []int{1, 2, 10} {
		assertFields(t, manifest[i].(obj), obj{"page_no": float64(i + 1), "width": float64(640 + n)})
	}
	headers, img := h.fetch(cover, reader, 200, "")
	tag := headers.Get("ETag")
	im, _, err := image.Decode(bytes.NewReader(img))
	check(t, err)
	if im.Bounds().Dx() != 320 || tag == "" || headers.Get("Cache-Control") != "private, max-age=3600" || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("thumbnail: %v %v", im.Bounds(), headers)
	}
	_, empty := h.fetch(cover, reader, 304, tag)
	if len(empty) != 0 {
		t.Fatal("304 body")
	}
	blobs, err := os.ReadDir(filepath.Join(cfg.CacheDir, "blobs"))
	check(t, err)
	if len(blobs) != 1 {
		t.Fatal(blobs)
	}
	spec := media.RenderSpec{RevisionID: uuid.MustParse(rev), PageNo: 1, Preset: "thumb", MaxWidth: 320, Format: "jpeg", Quality: 85}
	hash, err := hex.DecodeString(media.RecipeHash(spec))
	check(t, err)
	var artifact obj
	check(t, a.Redis.GetJSON(t.Context(), a.Redis.ArtifactKey(cfg.NodeID, [32]byte(hash)), &artifact))
	assertFields(t, artifact, obj{"sha256": strings.Trim(tag, `"`)})
	h.post("admin/label-gates", 204, obj{"label_id": untag}, boss)
	assertFields(t, h.get("archives", reader), obj{"total": 0.})
	if len(h.get("labels", reader)["items"].([]any)) != 0 {
		t.Fatal("hidden labels leaked")
	}
	for _, path := range []string{cover, page + "1", download, "/api/v1/" + detail} {
		h.fetch(path, reader, 404, tag)
	}
	h.post("admin/label-rules", 204, obj{"label_id": untag, "user_id": users["manager"], "effect": "allow"}, boss)
	patch := func(id string, status int, s session, in obj) obj {
		t.Helper()
		v, _ := h.call("PATCH", "/api/v1/archives/"+id, status, in, s, h.origin)
		return v
	}
	patch(bookID, 400, mgr, obj{"remove_labels": []string{":untag"}})
	firstLabel(t, patch(bookID, 200, mgr, obj{"add_labels": []string{"artist:demo"}}), "artist:demo")
	assertFields(t, h.get("archives?q=artist%3Ademo", reader), obj{"total": 1.})
	patch(bookID, 403, reader, obj{"title": "no"})
	adult := firstLabel(t, patch(folderID, 200, mgr, obj{"add_labels": []string{"rating:r18"}}), "rating:r18")
	h.post("admin/label-gates", 204, obj{"label_id": adult["id"]}, boss)
	assertFields(t, h.get("archives?q=folder-b", reader), obj{"total": 0.})
	for _, path := range []string{fp + "/cover", folderPage, fp + "/download", "/api/v1/archives/" + folderID} {
		h.fetch(path, reader, 404, tag)
	}
	labels := h.get("labels", reader)["items"].([]any)
	if len(labels) != 1 {
		t.Fatal(labels)
	}
	assertFields(t, labels[0].(obj), obj{"normalized_key": "artist:demo", "archive_count": 1.})
	h.fetch(folderPage, boss, 200, "")
	h.fetch(cover, reader, 304, tag)
	t.Run("overview cover selection", func(t *testing.T) {
		patch(bookID, 403, reader, obj{"cover_page_no": 2})
		patch(bookID, 400, mgr, obj{"cover_page_no": 4})
		assertFields(t, patch(bookID, 200, mgr, obj{"cover_page_no": 2}), obj{"cover_page_no": 2.})
		assertFields(t, h.get(detail, reader), obj{"cover_page_no": 2.})
		header, _ := h.fetch(cover+"?preset=thumb&v=2", reader, 200, "")
		h.fetch(page+"2?preset=thumb", reader, 304, header.Get("ETag"))
		patch(bookID, 200, mgr, obj{"cover_page_no": 1})
	})
	if os.Getenv("NITOLD_TEST_BROWSER") == "1" {
		t.Run("LiveBrowser", func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "node", "../../web/tests/live-reader.mjs", ts.URL)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("live browser: %v: %s", err, out)
			}
			assertFields(t, h.get(detail, mgr), obj{"current_page": 2., "is_new": false})
		})
	}
	// Explicit WebP must actually be WebP, not a JPEG under a different recipe.
	wh, wb := h.fetch(page+"2?preset=desktop&format=webp", reader, 200, "")
	_, fmtName, err := image.Decode(bytes.NewReader(wb))
	check(t, err)
	if wh.Get("Content-Type") != "image/webp" || fmtName != "webp" {
		t.Fatal(wh)
	}
	stopWorker()
	h.fetch(cover, reader, 200, "")
	h.fetch(page+"3?preset=thumb", reader, 503, "") // uncached derivatives cannot bypass a configured worker
	for i, n := range []int{1, 2, 10} {
		hdr, data := h.fetch(fmt.Sprintf("%s%d", page, i+1), reader, 200, "")
		if hdr.Get("Content-Type") != "image/png" || !bytes.Equal(data, pages[fmt.Sprintf("page%d.png", n)]) {
			t.Fatal("original page mismatch", n)
		}
	}
	rawHeaders, raw := h.fetch(download, reader, 200, "")
	rawTag := rawHeaders.Get("ETag")
	if rawTag == "" {
		t.Fatal("missing raw archive ETag")
	}
	h.fetch(download, session{}, 401, rawTag)
	if !bytes.Equal(raw, zipBytes) || rawHeaders.Get("Content-Type") != "application/zip" {
		t.Fatal("not the raw ZIP", rawHeaders)
	}
	assertDownloadName(t, rawHeaders, "comic-a.zip")
	patch(bookID, 200, mgr, obj{"title": "新标题 かな (1).zip"})
	rawHeaders, _ = h.fetch(download, reader, 200, "")
	assertDownloadName(t, rawHeaders, "新标题 かな (1).zip")
	h.fetch(download, reader, 429, "")
	rawHeaders, raw = h.fetch(fp+"/download", boss, 200, "")
	assertDownloadName(t, rawHeaders, "folder-b.zip")
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	check(t, err)
	if len(zr.File) != 2 {
		t.Fatal("folder ZIP", zr.File)
	}
	for i, f := range zr.File {
		r, err := f.Open()
		check(t, err)
		b, err := io.ReadAll(r)
		r.Close()
		check(t, err)
		if f.Name != fmt.Sprintf("page%d.png", i+1) || !bytes.Equal(b, pages[f.Name]) {
			t.Fatal("folder ZIP member", f.Name)
		}
	}
	for _, s := range []session{reader, boss} {
		assertFields(t, h.get(detail, s), obj{"is_new": true, "current_page": nil})
	}
	opened := h.post(detail+"/open", 200, nil, reader)
	assertFields(t, opened, obj{"archive_id": bookID, "revision_id": rev, "is_new": false})
	update := obj{"revision_id": rev, "current_page": 2, "row_version": opened["row_version"]}
	progress := "/api/v1/" + detail + "/progress"
	v, _ := h.call("PUT", progress, 200, update, reader, h.origin)
	assertFields(t, v, obj{"current_page": 2., "furthest_page": 2., "read_status": "in_progress"})
	v, _ = h.call("PUT", progress, 409, update, reader, h.origin)
	assertFields(t, v, obj{"code": "conflict"})
	h.call("PUT", "/api/v1/"+detail+"/read-status", 200, obj{"read_status": "read"}, reader, h.origin)
	assertFields(t, h.get(detail, reader), obj{"is_new": false, "current_page": 2., "read_status": "read"})
	assertFields(t, h.get(detail, boss), obj{"is_new": true, "current_page": nil, "read_status": "unread"})
	for _, path := range []string{"/", "/login", "/read/" + bookID, "/admin"} {
		hdr, body := h.fetch(path, session{}, 200, "")
		if !strings.HasPrefix(hdr.Get("Content-Type"), "text/html") || !bytes.Contains(body, []byte(`src="/assets/`)) {
			t.Fatal("not embedded Vite SPA", path)
		}
	}
	h.fetch("/api/v1/does-not-exist", session{}, 404, "")
	h.fetch("/api/v1/admin/does-not-exist", session{}, 404, "")
	h.fetch("/media/missing", session{}, 404, "")
	// Admin lists and scoped deletes are live endpoints, not frontend mocks.
	for _, path := range []string{"users", "groups", "libraries", "labels", "label-gates", "label-rules"} {
		h.fetch("/api/v1/admin/"+path, reader, 403, "")
		h.get("admin/"+path, boss)
	}
	rules := h.get("admin/label-rules", boss)["items"].([]any)
	rule := rules[0].(obj)
	assertFields(t, rule, obj{"label_key": ":untag"})
	h.call("DELETE", "/api/v1/admin/label-rules/"+rule["id"].(string), 204, nil, boss, h.origin)
	gates := h.get("admin/label-gates", boss)["items"].([]any)
	for _, g := range gates {
		h.call("DELETE", "/api/v1/admin/label-gates/"+g.(obj)["id"].(string), 204, nil, boss, h.origin)
	}
	h.fetch(folderPage, reader, 200, "")
	grants := h.get("admin/libraries", boss)["items"].([]any)[0].(obj)["grants"].([]any)
	for _, g := range grants {
		v := g.(obj)
		if v["user_id"] == users["user"] {
			h.call("DELETE", "/api/v1/"+grant+"/"+v["id"].(string), 204, nil, boss, h.origin)
		}
	}
	h.fetch(folderPage, reader, 404, "")
	h.fetch(download, reader, 404, rawTag)
	changed, _ := h.call("PATCH", "/api/v1/admin/users/"+users["user"]+"/role", 200, obj{"role": "manager"}, boss, h.origin)
	assertFields(t, changed, obj{"role": "manager", "login": "user"})
	t.Run("stream-only page with worker stopped", func(t *testing.T) {
		h := h
		h.t = t
		p := filepath.Join(mainDir, "folder-b", "page1.png")
		f, err := os.Create(p)
		check(t, err)
		check(t, png.Encode(f, image.NewGray(image.Rect(0, 0, 1, 20000))))
		check(t, f.Truncate(media.MaxPageBytes+1))
		check(t, f.Close())
		assertFields(t, h.post(scan, 200, nil, boss), obj{"updated": 1., "failed": 0.})
		v := h.get("archives/"+folderID, boss)
		first := v["pages"].([]any)[0].(obj)
		assertFields(t, first, obj{"original_only": true, "height": 20000.})
		if _, ok := first["tiles"]; ok {
			t.Fatal("unrenderable tiles advertised")
		}
		url := fp + "/revisions/" + v["active_revision_id"].(string) + "/pages/1"
		for _, suffix := range []string{"?preset=desktop", "?preset=thumb", "/tiles/0"} {
			v, _ := h.call("GET", url+suffix, 422, nil, boss, "")
			assertFields(t, v, obj{"code": "page_exceeds_render_limit_use_original"})
		}
		req, err := http.NewRequestWithContext(t.Context(), "GET", h.base+url+"?preset=original", nil)
		check(t, err)
		req.AddCookie(boss.cookie)
		res, err := h.client.Do(req)
		check(t, err)
		defer res.Body.Close()
		n, err := io.Copy(io.Discard, res.Body)
		check(t, err)
		if res.StatusCode != 200 || n != media.MaxPageBytes+1 || res.ContentLength != n {
			t.Fatal(res.Status, res.ContentLength, n)
		}
	})
}
