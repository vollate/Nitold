package integration

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"

	"nitold/internal/app"
	"nitold/internal/cache"
	"nitold/internal/config"
	"nitold/internal/media"
)

func m2Library(t *testing.T, c *config.Config) string {
	pages, _ := comics(t, c.LibraryRoot)
	dir := filepath.Join(c.LibraryRoot, "main")
	// Span the first manifest chunk without adding another discovery item.
	for i := 3; i <= 65; i++ {
		check(t, os.WriteFile(filepath.Join(dir, "folder-b", fmt.Sprintf("page%d.png", i)), pages["page1.png"], 0600))
	}
	// Nest the first discovery item so basename and internal relative path differ.
	shelf := filepath.Join(dir, "a-private-shelf")
	check(t, os.Mkdir(shelf, 0700))
	check(t, os.Rename(filepath.Join(dir, "comic-a.cbz"), filepath.Join(shelf, "comic-a.cbz")))
	write := func(name string, b []byte) { t.Helper(); check(t, os.WriteFile(filepath.Join(dir, name), b, 0600)) }
	for _, ext := range []string{".rar", ".7z"} {
		b, e := os.ReadFile("../../internal/media/source/testdata/solid" + ext)
		check(t, e)
		write("solid-"+ext[1:]+ext, b)
	}
	for _, ext := range []string{"gz", "zst"} {
		var b bytes.Buffer
		var enc io.WriteCloser
		if ext == "gz" {
			enc = gzip.NewWriter(&b)
		} else {
			z, e := zstd.NewWriter(&b)
			check(t, e)
			enc = z
		}
		tw := tar.NewWriter(enc)
		p := pages["page1.png"]
		check(t, tw.WriteHeader(&tar.Header{Name: "page.png", Mode: 0600, Size: int64(len(p))}))
		_, e := tw.Write(p)
		check(t, e)
		check(t, tw.Close())
		check(t, enc.Close())
		write("packed-"+ext+".tar."+ext, b.Bytes())
	}
	c.PopplerBinDir = t.TempDir()
	for name, script := range map[string]string{"pdfinfo": "echo 'Pages: 1'\necho 'Page size: 20 x 10 pts'", "pdftoppm": `cp "$NITOLD_PDF_TEST_PAGE" "${9}-1.png"`} {
		check(t, os.WriteFile(filepath.Join(c.PopplerBinDir, name), []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700))
	}
	t.Setenv("NITOLD_PDF_TEST_PAGE", filepath.Join(dir, "folder-b", "page1.png"))
	write("sample.pdf", []byte("%PDF-1.4\nscripted Poppler fixture\n"))
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, e := z.CreateHeader(&zip.FileHeader{Name: "padding.txt", Method: zip.Store})
	check(t, e)
	_, e = w.Write(bytes.Repeat([]byte{'x'}, 700000))
	check(t, e)
	w, e = z.Create("strip.png")
	check(t, e)
	im := image.NewGray(image.Rect(0, 0, 1200, 20000))
	for y := 0; y < 20000; y++ {
		shade := byte(20 + y/8192*95)
		row := im.Pix[y*im.Stride : (y+1)*im.Stride]
		copy(row, bytes.Repeat([]byte{shade}, len(row)))
	}
	check(t, png.Encode(w, im))
	check(t, z.Close())
	write("strip.cbz", buf.Bytes())
	return fmt.Sprintf("%x", sha1.Sum(buf.Bytes()[:512000]))
}
func (h apiTest) mutate(method, path string, code int, in obj, s session) obj {
	h.t.Helper()
	v, _ := h.call(method, "/api/v1/"+path, code, in, s, h.origin)
	return v
}
func (h apiTest) stream(job string, s session, last string) string {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 45*time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "GET", h.base+"/api/v1/jobs/"+job+"/events", nil)
	check(h.t, e)
	r.AddCookie(s.cookie)
	r.Header.Set("Last-Event-ID", last)
	resp, e := h.client.Do(r)
	check(h.t, e)
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		h.t.Fatal("SSE status", resp.Status)
	}
	b, e := io.ReadAll(resp.Body)
	check(h.t, e)
	return string(b)
}
func TestM2E2E(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("run verify-docker.sh for M2")
	}
	cfg, _ := database(t, owner, redis)
	cfg.LibraryRoot = t.TempDir()
	cfg.ScratchDir = t.TempDir()
	cfg.CursorKey = []byte(uuid.NewString())
	cfg.JobWorkers = 1
	sha := m2Library(t, &cfg)
	cfg.MediaEndpoint, _ = startWorker(t)
	ts := httptest.NewUnstartedServer(nil)
	defer ts.Close()
	cfg.PublicBaseURL = "https://" + ts.Listener.Addr().String()
	a, e := app.New(t.Context(), cfg)
	check(t, e)
	defer a.Close()
	_, e = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, e)
	ts.Config.Handler = a.Handler
	ts.StartTLS()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	boss := h.login("admin")
	lib := h.post("admin/libraries", 201, obj{"root_path": "main", "name": "M2"}, boss)["id"].(string)
	create := func(role, name string) (session, string) {
		id := h.post("admin/users", 201, obj{"role": role, "name": name, "login": name, "password": "secret"}, boss)["id"].(string)
		return h.login(name), id
	}
	reader, uid := create("user", "reader")
	mgr, mid := create("manager", "manager")
	grant := "admin/libraries/" + lib + "/grants"
	h.post(grant, 204, obj{"user_id": mid, "can_manage": true}, boss)
	// Queue access, finite live SSE and replay. Reader has no grants yet.
	path := "libraries/" + lib + "/scan-jobs"
	h.post(path, 404, nil, reader)
	// Hold a future queued job so the dedupe/cancel assertion is independent
	// of worker scheduling. The next POST enqueues the real scan normally.
	var queued string
	check(t, a.Pool.QueryRow(t.Context(), `INSERT INTO qi.jobs(library_id,kind,dedupe_key,requested_by,run_after) VALUES($1,'library.scan','scan',$2,now()+interval '1 hour') RETURNING id`, lib, mid).Scan(&queued))
	assertFields(t, h.post(path, 202, nil, mgr)["job"].(obj), obj{"id": queued})
	h.post("jobs/"+queued+"/cancel", 404, nil, reader)
	assertFields(t, h.post("jobs/"+queued+"/cancel", 200, nil, boss), obj{"status": "cancelled", "cancel_requested": true})
	// Make even transient extraction impossible until the scan finishes. An
	// empty directory after the fact alone would miss create/unlink cycles.
	check(t, os.Remove(cfg.ScratchDir))
	check(t, os.WriteFile(cfg.ScratchDir, nil, 0600))
	jid := h.post(path, 202, nil, mgr)["job"].(obj)["id"].(string)
	events := h.stream(jid, mgr, "")
	for _, want := range []string{"id: 1\n", "scan.progress", "scan.completed", `"status":"succeeded"`} {
		if !strings.Contains(events, want) {
			t.Fatal(events)
		}
	}
	t.Run("public scan.progress", func(t *testing.T) {
		for _, private := range []string{`"rel_path"`, cfg.LibraryRoot, cfg.ScratchDir, "a-private-shelf"} {
			if strings.Contains(events, private) {
				t.Fatalf("private path or field %q leaked in SSE", private)
			}
		}
		sawStart := false
		for line := range strings.SplitSeq(events, "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			var ev struct {
				Kind    string `json:"event_type"`
				Payload obj    `json:"payload"`
			}
			check(t, json.Unmarshal([]byte(data), &ev))
			if ev.Kind != "scan.progress" {
				continue
			}
			p := ev.Payload
			done, ok := p["done"].(float64)
			if !ok || done < 0 || done > 8 {
				t.Fatalf("invalid done: %v", p)
			}
			assertFields(t, p, obj{"total": 8., "discovered": 8., "created": done, "updated": 0., "skipped": 0., "failed": 0.})
			current, ok := p["current"].(string)
			if !ok || strings.ContainsAny(current, `/\`) {
				t.Fatalf("invalid current filename: %v", p)
			}
			if done == 0 && current == "comic-a.cbz" {
				sawStart = true
			}
		}
		if !sawStart {
			t.Fatal("missing pre-decode progress with current basename comic-a.cbz")
		}
	})
	if strings.Contains(h.stream(jid, boss, "1"), "id: 1\n") {
		t.Fatal("SSE replay repeated cursor")
	}
	j := h.get("jobs/"+jid, boss)
	assertFields(t, j, obj{"kind": "library.scan", "status": "succeeded"})
	assertFields(t, j["result"].(obj), obj{"created": 8., "failed": 0.})
	check(t, os.Remove(cfg.ScratchDir))
	check(t, os.Mkdir(cfg.ScratchDir, 0700))
	var scanMS float64
	check(t, a.Pool.QueryRow(t.Context(), `SELECT extract(epoch FROM max(created_at)-min(created_at))*1000 FROM qi.job_events WHERE job_id=$1 AND event_type IN ('scan.progress','scan.completed')`, jid).Scan(&scanMS))
	t.Logf("8 archives published; scratch files during scan = 0; first progress to completion = %.1f ms", scanMS)
	h.fetch("/api/v1/jobs/"+jid, reader, 404, "")
	if len(h.get("jobs", reader)["items"].([]any)) != 0 || len(h.get("jobs?status=succeeded&library_id="+lib, boss)["items"].([]any)) != 1 {
		t.Fatal("job list scope")
	}
	all := h.get("archives", mgr)["items"].([]any)
	byName := map[string]obj{}
	for _, entry := range all {
		v := entry.(obj)
		byName[v["title"].(string)] = v
	}
	strip := byName["strip"]
	id, rev := strip["id"].(string), strip["active_revision_id"].(string)
	book := byName["comic-a"]["id"].(string)
	res := "archives/" + id
	page := "/media/v1/" + res + "/revisions/" + rev + "/pages/1"
	assertStoredDimensions := func(wantW, wantH int) {
		t.Helper()
		var w, h int
		check(t, a.Pool.QueryRow(t.Context(), `SELECT width,height FROM qi.archive_pages WHERE archive_id=$1 AND revision_id=$2 AND page_no=1`, id, rev).Scan(&w, &h))
		if w != wantW || h != wantH {
			t.Fatalf("stored dimensions %dx%d, want %dx%d", w, h, wantW, wantH)
		}
	}
	assertStoredDimensions(0, 0)
	h.fetch(page, boss, 200, "") // warm the unprobed manifest chunk
	assertStoredDimensions(0, 0)
	detail := h.get(res, boss)
	stripPage := detail["pages"].([]any)[0].(obj)
	assertFields(t, stripPage, obj{"width": 1200., "height": 20000.})
	assertStoredDimensions(1200, 20000)
	tiles := stripPage["tiles"].([]any)
	if len(tiles) != 3 {
		t.Fatal(tiles)
	}
	for i, height := range []float64{8192, 8192, 3616} {
		assertFields(t, tiles[i].(obj), obj{"index": float64(i), "x": 0., "y": float64(i * 8192), "width": 1200., "height": height})
	}
	for i, name := range []string{"solid-7z", "solid-rar"} {
		solid := byName[name]
		url := "/media/v1/archives/" + solid["id"].(string) + "/revisions/" + solid["active_revision_id"].(string) + "/pages/1"
		headers, b := h.fetch(url, mgr, 200, "")
		im, err := png.Decode(bytes.NewReader(b))
		check(t, err)
		if headers.Get("Content-Type") != "image/png" || im.Bounds().Size() != image.Pt(11, 17) {
			t.Fatal(name, headers, im.Bounds())
		}
		entries, err := os.ReadDir(cfg.ScratchDir)
		check(t, err)
		if len(entries) != i+1 {
			t.Fatalf("after opening %s: scratch entries %v", name, entries)
		}
	}
	h.fetch(page+"/tiles/0", reader, 404, "")
	h.post(grant, 204, obj{"user_id": uid}, boss)
	for _, tc := range []struct {
		idx, h, shade int
		fmt           string
	}{{0, 8192, 20, "webp"}, {2, 3616, 210, "jpeg"}} {
		url := fmt.Sprintf("%s/tiles/%d?format=%s", page, tc.idx, tc.fmt)
		hdr, b := h.fetch(url, reader, 200, "")
		im, f, e := image.Decode(bytes.NewReader(b))
		check(t, e)
		if im.Bounds().Dx() != 1200 || im.Bounds().Dy() != tc.h || f != tc.fmt || hdr.Get("ETag") == "" || hdr.Get("Cache-Control") != "private, max-age=3600" {
			t.Fatal(im.Bounds(), f, hdr)
		}
		v, _, _, _ := im.At(0, 0).RGBA()
		if d := int(v>>8) - tc.shade; d < -1 || d > 1 {
			t.Fatal("wrong tile slice", v)
		}
	}
	h.fetch(page+"/tiles/3", reader, 404, "")
	t.Run("64-page manifest chunks", func(t *testing.T) {
		h := h
		h.t = t
		folder := byName["folder-b"]
		rid := uuid.MustParse(folder["active_revision_id"].(string))
		url := "/media/v1/archives/" + folder["id"].(string) + "/revisions/" + rid.String() + "/pages/"
		var digest []byte
		check(t, a.Pool.QueryRow(t.Context(), "SELECT manifest_sha256 FROM qi.archive_revisions WHERE id=$1", rid).Scan(&digest))
		for chunk, first := range []int{1, 65} {
			h.fetch(fmt.Sprintf("%s%d?preset=original", url, first), reader, 200, "")
			var rows []struct{ Number int }
			check(t, a.Redis.GetJSON(t.Context(), a.Redis.ManifestKey(rid, [32]byte(digest), chunk), &rows))
			if len(rows) != min(64, 66-first) {
				t.Fatalf("chunk %d: %d pages", chunk, len(rows))
			}
			for i, p := range rows {
				if p.Number != first+i {
					t.Fatalf("chunk %d row %d: page %d", chunk, i, p.Number)
				}
			}
		}
	})
	// Warm one non-tile derivative and assert exact Redis keys. Reserve every PG
	// connection while fetching it again: any PG access would hit the deadline.
	hotRev := byName["comic-a"]["active_revision_id"].(string)
	hot := "/media/v1/archives/" + book + "/revisions/" + hotRev + "/pages/1?preset=thumb&format=jpeg"
	hdr, _ := h.fetch(hot, reader, 200, "")
	var digest []byte
	check(t, a.Pool.QueryRow(t.Context(), "SELECT manifest_sha256 FROM qi.archive_revisions WHERE id=$1", hotRev).Scan(&digest))
	hash, e := hex.DecodeString(media.RecipeHash(media.RenderSpec{RevisionID: uuid.MustParse(hotRev), PageNo: 1, Preset: "thumb", MaxWidth: 320, Format: "jpeg", Quality: 85}))
	check(t, e)
	for _, key := range []string{a.Redis.ManifestKey(uuid.MustParse(hotRev), [32]byte(digest), 0), a.Redis.ArtifactKey(cfg.NodeID, [32]byte(hash))} {
		var v json.RawMessage
		check(t, a.Redis.GetJSON(t.Context(), key, &v))
	}
	func() {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for range a.Pool.Config().MaxConns {
			c, e := a.Pool.Acquire(ctx)
			check(t, e)
			defer c.Release()
		}
		req, e := http.NewRequestWithContext(ctx, "GET", h.base+hot, nil)
		check(t, e)
		req.AddCookie(reader.cookie)
		resp, e := h.client.Do(req)
		check(t, e)
		defer resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("ETag") != hdr.Get("ETag") {
			t.Fatal(resp.Status, resp.Header)
		}
		_, e = io.Copy(io.Discard, resp.Body)
		check(t, e)
	}()
	t.Log("hot page returned 200 with all runtime PG connections reserved")
	// A Redis index is never sufficient without the local blob.
	check(t, os.Remove(filepath.Join(cfg.CacheDir, "blobs", strings.Trim(hdr.Get("ETag"), `"`)+".jpg")))
	h.fetch(hot, reader, 200, "")
	var version int64
	check(t, a.Pool.QueryRow(t.Context(), `SELECT metadata_version FROM qi.archives WHERE id=$1`, id).Scan(&version))
	var public obj
	check(t, a.Redis.GetJSON(t.Context(), a.Redis.ArchiveMetaKey(uuid.MustParse(id), version), &public))
	for _, k := range []string{"read_status", "current_page", "is_favorite", "can_manage"} {
		if _, ok := public[k]; ok {
			t.Fatal("personal field in public metadata", k)
		}
	}
	h.get("admin/labels", boss)
	var dict []obj
	check(t, a.Redis.GetJSON(t.Context(), a.Redis.LabelsDictKey(), &dict))
	// A header-only PDF has no PNG byte length until a virtual page is rendered.
	pdf := byName["sample"]
	pdfPage := "/media/v1/archives/" + pdf["id"].(string) + "/revisions/" + pdf["active_revision_id"].(string) + "/pages/1?preset=original"
	pdfHeaders, rawPDFPage := h.fetch(pdfPage, boss, 200, "")
	wantPDFPage, err := os.ReadFile(os.Getenv("NITOLD_PDF_TEST_PAGE"))
	check(t, err)
	if !bytes.Equal(rawPDFPage, wantPDFPage) {
		t.Fatal("wrong virtual PDF page")
	}
	// Serve originals independent of extractors: even a previously scanned PDF
	// can still be downloaded after Poppler becomes unavailable.
	check(t, os.Remove(filepath.Join(cfg.PopplerBinDir, "pdfinfo")))
	if _, body := h.fetch(pdfPage, boss, 304, pdfHeaders.Get("ETag")); len(body) != 0 {
		t.Fatal("original PDF page 304 contained a body")
	}
	// All eight sources are unchanged. Reopening the PDF would now fail.
	t.Run("unchanged rescan without PDF extractor", func(t *testing.T) {
		h := h
		h.t = t
		rescan := h.post(path, 202, nil, mgr)["job"].(obj)["id"].(string)
		h.stream(rescan, mgr, "")
		j := h.get("jobs/"+rescan, mgr)
		assertFields(t, j, obj{"status": "succeeded"})
		assertFields(t, j["result"].(obj), obj{"discovered": 8., "skipped": 8., "created": 0., "updated": 0., "failed": 0.})
	})
	t.Run("cancel a claimed scan", func(t *testing.T) {
		h := h
		h.t = t
		// Block item lookup on this disposable DB, not the job/ACL tables.
		// This leaves the real worker running until the HTTP cancel is observed.
		tx, err := a.Pool.Begin(t.Context())
		check(t, err)
		defer tx.Rollback(t.Context())
		_, err = tx.Exec(t.Context(), `LOCK TABLE qi.archive_locations IN ACCESS EXCLUSIVE MODE`)
		check(t, err)
		id := h.post(path, 202, nil, mgr)["job"].(obj)["id"].(string)
		deadline := time.Now().Add(10 * time.Second)
		var status string
		for {
			check(t, a.Pool.QueryRow(t.Context(), `SELECT status FROM qi.jobs WHERE id=$1`, id).Scan(&status))
			if status == "running" {
				break
			}
			if status != "queued" || time.Now().After(deadline) {
				t.Fatalf("waiting for claim: %s", status)
			}
			time.Sleep(20 * time.Millisecond)
		}
		assertFields(t, h.post("jobs/"+id+"/cancel", 200, nil, mgr), obj{"cancel_requested": true})
		check(t, tx.Rollback(t.Context()))
		h.stream(id, mgr, "")
		var code *string
		check(t, a.Pool.QueryRow(t.Context(), `SELECT status,error_code FROM qi.jobs WHERE id=$1`, id).Scan(&status, &code))
		if status != "cancelled" || code != nil {
			t.Fatalf("after cancel: status=%s error_code=%v", status, code)
		}
	})
	for _, d := range []struct {
		name, extension, mime string
		viewer                session
	}{{"solid-rar", ".rar", "application/vnd.rar", mgr}, {"solid-7z", ".7z", "application/x-7z-compressed", mgr}, {"sample", ".pdf", "application/pdf", boss}, {"packed-gz", ".tar.gz", "application/gzip", reader}, {"packed-zst", ".tar.zst", "application/zstd", reader}} {
		headers, raw := h.fetch("/media/v1/archives/"+byName[d.name]["id"].(string)+"/download", d.viewer, 200, "")
		want, e := os.ReadFile(filepath.Join(cfg.LibraryRoot, "main", d.name+d.extension))
		check(t, e)
		assertDownloadName(t, headers, d.name+d.extension)
		if !bytes.Equal(raw, want) || headers.Get("Content-Type") != d.mime {
			t.Fatal("raw download", headers)
		}
	}
	// Real backup.json multipart upload, labels only until explicitly applied.
	nameID := strings.Repeat("a", 40)
	var archives []obj
	for i := range 101 {
		archives = append(archives, obj{"arcid": fmt.Sprintf("%040x", i), "filename": fmt.Sprintf("absent-%d.cbz", i)})
	}
	archives = append(archives, obj{"arcid": sha, "title": "old title", "tags": "artist:a,artist:alice", "progress": 42}, obj{"arcid": nameID, "filename": "comic-a.cbz", "tags": "artist:b,rating:r18"})
	backup := obj{"archives": archives, "categories": []obj{{"catid": "s", "name": "LRR static", "archives": []string{sha, nameID}}, {"catid": "d", "name": "LRR dynamic", "search": "artist:a"}}, "progress": []int{99}}
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	part, e := form.CreateFormFile("file", "backup.json")
	check(t, e)
	check(t, json.NewEncoder(part).Encode(backup))
	check(t, form.WriteField("library_id", lib))
	check(t, form.Close())
	req, e := http.NewRequest("POST", h.base+"/api/v1/admin/imports/lrr/preview", &b)
	check(t, e)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Origin", h.origin)
	req.Header.Set("X-CSRF-Token", boss.csrf)
	req.AddCookie(boss.cookie)
	resp, e := h.client.Do(req)
	check(t, e)
	var prev obj
	check(t, json.NewDecoder(resp.Body).Decode(&prev))
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(prev)
	}
	assertFields(t, prev["summary"].(obj), obj{"unmatched": 101., "matched_by_sha1": 1., "matched_by_filename": 1., "total_labels": 4., "total_categories": 2.})
	t.Run("late LRR matches survive unmatched sample cap", func(t *testing.T) {
		matched := prev["matched_samples"].([]any)
		unmatched := prev["unmatched_samples"].([]any)
		if len(matched) != 2 || len(unmatched) != 50 {
			t.Fatalf("preview samples: matched=%d unmatched=%d", len(matched), len(unmatched))
		}
		assertFields(t, matched[0].(obj), obj{"arcid": sha, "archive_id": id, "method": "prefix_sha1"})
		assertFields(t, matched[1].(obj), obj{"arcid": nameID, "archive_id": book, "method": "filename"})
	})
	apply := "admin/imports/lrr/" + prev["run_id"].(string) + "/apply"
	h.post(apply, 403, obj{}, reader)
	v := h.post(apply, 200, obj{"import_categories": true, "category_visibility": "shared"}, boss)
	assertFields(t, v, obj{"archives_tagged": 2., "labels_added": 4., "untag_removed": 2., "categories_imported": 2.})
	if e := a.Redis.GetJSON(t.Context(), a.Redis.LabelsDictKey(), &dict); !errors.Is(e, cache.ErrCacheMiss) {
		t.Fatal("labels:dict not invalidated", e)
	}
	if !reflect.DeepEqual(v, h.post(apply, 200, obj{}, boss)) {
		t.Fatal("not idempotent")
	}
	var disabled, progress int
	check(t, a.Pool.QueryRow(t.Context(), `SELECT count(*) FROM qi.categories WHERE visibility='shared' AND NOT enabled`).Scan(&disabled))
	check(t, a.Pool.QueryRow(t.Context(), `SELECT count(*) FROM qi.user_revision_progress`).Scan(&progress))
	if disabled != 2 || progress != 0 {
		t.Fatal(disabled, progress)
	}
	assertFields(t, h.get("admin/imports/lrr/runs?library_id="+lib, boss)["items"].([]any)[0].(obj), obj{"status": "succeeded"})
	imported := h.get(res, reader)
	assertFields(t, imported, obj{"is_untagged": false})
	for _, l := range imported["labels"].([]any) {
		if l.(obj)["normalized_key"] == ":untag" {
			t.Fatal("untag remained")
		}
	}
	// Categories, DSL and ACL: gate the second member only after ordering it.
	coll := h.post("categories", 201, obj{"library_id": lib, "name": "Ordered", "visibility": "shared", "kind": "static"}, mgr)
	cat := "categories/" + coll["id"].(string)
	members := cat + "/archives"
	assertFields(t, h.post(members, 200, obj{"archive_ids": []string{id, book}}, mgr), obj{"added": 2.})
	assertFields(t, h.post(members, 200, obj{"archive_ids": []string{id}}, mgr), obj{"added": 0.})
	h.mutate("PUT", cat+"/order", 204, obj{"archive_ids": []string{book, id}}, mgr)
	assertFields(t, h.get(members+"?limit=1", reader)["items"].([]any)[0].(obj), obj{"id": book})
	dyn := h.post("categories", 201, obj{"library_id": lib, "visibility": "personal", "name": "Artists", "kind": "dynamic", "query": "artist:al*"}, reader)
	assertFields(t, h.get("categories/"+dyn["id"].(string)+"/archives", reader), obj{"total": 1.})
	h.post("categories", 400, obj{"library_id": lib, "visibility": "personal", "name": "Recursive", "kind": "dynamic", "query": "NOT category:Ordered"}, reader)
	if dyn["query_ast"] == nil {
		t.Fatal(dyn)
	}
	gate := h.get("labels?q=rating", mgr)["items"].([]any)[0].(obj)["id"]
	h.post("admin/label-gates", 204, obj{"label_id": gate}, boss)
	h.fetch(hot, reader, 404, hdr.Get("ETag"))
	assertFields(t, h.get(members, reader), obj{"total": 1.})
	if len(h.get("labels?q=rating", reader)["items"].([]any)) != 0 {
		t.Fatal("hidden autocomplete")
	}
	for _, q := range []string{"(artist:a OR artist:b) -rating:r18", "artist:al*", `category:"Ordered"`} {
		assertFields(t, h.get("archives?q="+url.QueryEscape(q), reader), obj{"total": 1.})
	}
	start := "archives?limit=1&sort=title&order=asc"
	first := h.get(start, mgr)
	next := h.get(start+"&cursor="+first["next_cursor"].(string), mgr)
	if first["items"].([]any)[0].(obj)["id"] == next["items"].([]any)[0].(obj)["id"] {
		t.Fatal("cursor did not advance")
	}
	// Two principals sharing the same visible archive cannot see each other's rows.
	h.mutate("PUT", res+"/favorite", 200, nil, reader)
	assertFields(t, h.get("archives?q=favorite:true", reader), obj{"total": 1.})
	assertFields(t, h.get("me/favorites", mgr), obj{"total": 0.})
	bm := h.post(res+"/bookmarks", 201, obj{"revision_id": rev, "page_no": 1, "note": "private"}, reader)
	if len(h.get("me/bookmarks", mgr)["items"].([]any)) != 0 {
		t.Fatal("bookmark leaked")
	}
	assertFields(t, h.get("me/bookmarks", reader)["items"].([]any)[0].(obj)["archive"].(obj), obj{"id": id})
	h.mutate("DELETE", "bookmarks/"+bm["id"].(string), 404, nil, mgr)
	note := res + "/note"
	h.mutate("PUT", note, 200, obj{"body": "private"}, reader)
	h.mutate("PUT", note, 409, obj{"body": "stale", "row_version": 0}, reader)
	assertFields(t, h.get(note, mgr), obj{"body": "", "row_version": 0.})
	h.mutate("PUT", "me/preferences", 200, obj{"reader_settings": obj{"layout": "strip"}}, reader)
	assertFields(t, h.get("me/preferences", mgr), obj{"row_version": 0.})
	h.mutate("PUT", res+"/reader-settings", 200, obj{"settings": obj{"zoom": 2}}, reader)
	assertFields(t, h.get(res+"/reader-settings", mgr), obj{"row_version": 0.})
	h.mutate("DELETE", "bookmarks/"+bm["id"].(string), 204, nil, reader)
	h.fetch(page+"/tiles/2?format=jpeg", reader, 200, "")
	h.mutate("PATCH", "admin/users/"+uid+"/disable", 204, nil, boss)
	h.fetch(hot, reader, 401, hdr.Get("ETag"))
	h.fetch(page+"/tiles/0", reader, 401, "")
	h.fetch("/media/v1/"+res+"/download", reader, 401, "*")
	t.Run("scan failure report survives storage, API and SSE replay", func(t *testing.T) {
		name := "bad-format.zip"
		check(t, os.WriteFile(filepath.Join(cfg.LibraryRoot, "main", name), []byte("incomplete"), 0600))
		defer os.Remove(filepath.Join(cfg.LibraryRoot, "main", name))
		syncReport := h.post("libraries/"+lib+"/scan", 200, nil, mgr)
		id := h.post(path, 202, nil, mgr)["job"].(obj)["id"].(string)
		stream := h.stream(id, mgr, "")
		var persisted bool
		check(t, a.Pool.QueryRow(t.Context(), `SELECT j.result=e.payload->'report' AND j.result->>'failed'='1' AND jsonb_array_length(j.result->'errors')=1 FROM qi.jobs j JOIN qi.job_events e ON e.job_id=j.id WHERE j.id=$1 AND e.event_type='scan.completed'`, id).Scan(&persisted))
		if !persisted {
			t.Fatal("job and completion event must store the same report")
		}
		msg := syncReport["errors"].([]any)[0].(string)
		if !strings.Contains(msg, name) || !strings.Contains(msg, "zip") || strings.Count(stream, msg) != 2 {
			t.Fatal(msg, stream)
		}
		for _, job := range []obj{h.get("jobs/"+id, mgr), h.get("jobs?library_id="+lib+"&status=succeeded", mgr)["items"].([]any)[0].(obj)} {
			if !reflect.DeepEqual(syncReport, job["result"]) {
				t.Fatal(syncReport, job)
			}
		}
		// The original requester still sees the job, but not its filenames.
		h.post(grant, 204, obj{"user_id": mid, "can_manage": false}, boss)
		defer h.post(grant, 204, obj{"user_id": mid, "can_manage": true}, boss)
		if r := h.get("jobs/"+id, mgr)["result"].(obj); r["errors"] != nil || r["failed"] != 1. {
			t.Fatal(r)
		}
		if s := h.stream(id, mgr, ""); strings.Contains(s, name) || strings.Contains(s, `"errors"`) {
			t.Fatal(s)
		}
	})
	t.Run("escaped scan errors fit the durable event budget", func(t *testing.T) {
		dir := filepath.Join(cfg.LibraryRoot, "main", "failures")
		check(t, os.Mkdir(dir, 0700))
		defer os.RemoveAll(dir)
		for i := range 110 {
			name := fmt.Sprintf("%03d%s.zip", i, strings.Repeat("<&>", 48))
			check(t, os.WriteFile(filepath.Join(dir, name), []byte("incomplete"), 0600))
		}
		id := h.post(path, 202, nil, mgr)["job"].(obj)["id"].(string)
		h.stream(id, mgr, "")
		var failed, shown, omitted, size int
		var same bool
		check(t, a.Pool.QueryRow(t.Context(), `SELECT (result->>'failed')::int,jsonb_array_length(result->'errors'),(result->>'errors_omitted')::int,octet_length(e.payload::text),result=e.payload->'report' FROM qi.jobs j JOIN qi.job_events e ON j.id=e.job_id WHERE j.id=$1 AND j.status='succeeded' AND e.event_type='scan.completed'`, id).Scan(&failed, &shown, &omitted, &size, &same))
		if !same || failed != 110 || shown < 1 || shown >= 100 || omitted != failed-shown || size > 16384 {
			t.Fatal(failed, shown, omitted, size, same)
		}
	})
	if bin := os.Getenv("NITOLD_TEST_APP_BIN"); bin != "" {
		b, e := json.Marshal(obj{"archives": []obj{{"arcid": sha, "tags": "cli:tested"}}})
		check(t, e)
		file := filepath.Join(t.TempDir(), "backup.json")
		check(t, os.WriteFile(file, b, 0600))
		for _, apply := range []bool{false, true} {
			args := []string{"import-labels", "--library", lib, "--backup", file, "--login", "admin"}
			if apply {
				args = append(args, "--apply")
			}
			cmd := exec.CommandContext(t.Context(), bin, args...)
			cmd.Env = append(os.Environ(), "DATABASE_URL="+cfg.DatabaseURL, "NITOLD_LIBRARY_ROOT="+cfg.LibraryRoot, "DEPLOYMENT_ID="+cfg.DeploymentID.String(), "REDIS_URL="+cfg.RedisURL)
			if out, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("CLI import: %s: %v", out, e)
			}
			v := h.get("labels?q=cli:tested", boss)
			if (len(v["items"].([]any)) == 1) != apply {
				t.Fatal("CLI preview/apply", v)
			}
		}
	}

}
