package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"nitold/internal/config"
	"nitold/internal/media"
	"nitold/internal/media/source"
)

// Yield two chunks, refusing to supply the second until the first is in the
// response body. A read-all or hash pass before streaming cannot finish.
type streamingProbe struct {
	w            *httptest.ResponseRecorder
	reads, opens int
}

func (p *streamingProbe) Read(b []byte) (int, error) {
	if p.reads == 2 {
		return 0, io.EOF
	}
	if p.w.Body.Len() != p.reads {
		return 0, errors.New("source read ahead of response")
	}
	b[0] = "ab"[p.reads]
	p.reads++
	return 1, nil
}

type pageProbe struct {
	media.MediaSource
	*streamingProbe
}

func (p pageProbe) OpenPage(context.Context, string) (io.ReadCloser, string, int64, error) {
	p.opens++
	return io.NopCloser(p.streamingProbe), "image/png", 2, nil
}
func (pageProbe) Format() media.Format { return media.FormatZIP }
func (pageProbe) Close() error         { return nil }

type probeOpener struct {
	media.SourceOpener
	page  pageProbe
	opens int
}

func (o *probeOpener) Open(*os.Root, string, media.Format) (media.MediaSource, error) {
	o.opens++
	return o.page, nil
}

func TestOriginalPageSinglePass(t *testing.T) {
	w := httptest.NewRecorder()
	probe := &streamingProbe{w: w}
	opener := &probeOpener{page: pageProbe{streamingProbe: probe}}
	a := API{Config: config.Config{LibraryRoot: t.TempDir()}, Sources: opener}
	req := httptest.NewRequest("GET", "/?preset=original", nil)
	digest := sha256.Sum256([]byte("ab"))
	p := manifestPage{Number: 1, Size: 2, MIME: "image/png", SHA: digest[:]}
	l := location{format: media.FormatZIP}
	if err := a.originalPage(w, req, l, p); err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf(`"%x"`, digest)
	if w.Code != 200 || w.Header().Get("ETag") != tag || w.Body.String() != "ab" || opener.opens != 1 || probe.opens != 1 {
		t.Fatalf("original: status=%d headers=%v body=%q source opens=%d member opens=%d", w.Code, w.Header(), w.Body, opener.opens, probe.opens)
	}
	req.Header.Set("If-None-Match", tag)
	w = httptest.NewRecorder()
	if err := a.originalPage(w, req, l, p); err != nil {
		t.Fatal(err)
	}
	if w.Code != 304 || w.Body.Len() != 0 || opener.opens != 1 {
		t.Fatalf("conditional original: status=%d body=%q source opens=%d", w.Code, w.Body, opener.opens)
	}
}

func (p *streamingProbe) OpenRaw(context.Context) (io.ReadCloser, int64, string, error) {
	p.opens++
	return io.NopCloser(p), 2, ".cbz", nil
}

func TestDownloadDisposition(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct{ name, title, ext, want string }{
		{"Chinese", "星空 第 1 卷 (上)", ".zip", "星空 第 1 卷 (上).zip"},
		{"Japanese", "猫の冒険 （かな）", ".cbz", "猫の冒険 （かな）.cbz"},
		{"suffix", " Book.RAR . ", ".rar", "Book.rar"},
		{"compound suffix", "作品.Tar.GZ", ".tar.gz", "作品.tar.gz"},
		{"different suffix", "Vol.2", ".7z", "Vol.2.7z"},
		{"punctuation", "A+B 100% #1; 'x' &=@", ".pdf", "A+B 100% #1; 'x' &=@.pdf"},
		{"paths and quotes", `../a/b\c:d*e?f"g<h>i|j...`, ".cbz", "a b c d e f g h i j.cbz"},
		{"controls", "\u3000..\x00a\tb\x7f\u0085\r\nX-Test:bad\u202e\u2028. \u3000", ".zip", "abX-Test bad.zip"},
		{"device", "Nul.txt", ".zip", "_Nul.txt.zip"},
		{"device after truncation", "CON" + strings.Repeat(" ", 260) + "a", ".zip", "_CON.zip"},
		{"device at byte limit", "COM1." + strings.Repeat("a", 246), ".zip", "_COM1." + strings.Repeat("a", 245) + ".zip"},
		{"empty", "", ".pdf", id.String() + ".pdf"},
		{"empty after cleaning", " ..\\/\r\n\x00:*?\"<>| . ", ".zip", id.String() + ".zip"},
		{"extension only", ".cbz", ".cbz", id.String() + ".cbz"},
		{"rune boundary", strings.Repeat("汉かな", 100) + ".tar.gz", ".tar.gz", strings.Repeat("汉かな", 27) + "汉.tar.gz"},
		{"trim after truncation", strings.Repeat("a", 249) + ". 猫", ".zip", strings.Repeat("a", 249) + ".zip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := location{archive: id, title: tc.title}
			header := l.downloadDisposition(tc.ext)
			fallback, encoded, ok := strings.Cut(header, `"; filename*=UTF-8''`)
			ascii, quoted := strings.CutPrefix(fallback, `attachment; filename="`)
			if !ok || !quoted || !strings.HasSuffix(ascii, tc.ext) || len(ascii) <= len(tc.ext) || strings.ContainsAny(ascii, `/\:*?"<>|%`) {
				t.Fatalf("invalid filename fallback: %q", header)
			}
			if strings.IndexFunc(header, func(r rune) bool { return r < ' ' || r > '~' }) >= 0 || strings.ContainsAny(encoded, ` +"'();=@`) {
				t.Fatalf("unsafe or incorrectly encoded header: %q", header)
			}
			kind, params, err := mime.ParseMediaType(header)
			got := params["filename"]
			if err != nil || kind != "attachment" || !utf8.ValidString(got) || len(got) > 255 || got != tc.want {
				t.Fatalf("got %q, want %q (header %q, err %v)", got, tc.want, header, err)
			}
		})
	}
}

func TestRawDownloadHTTPHeaders(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// The stored filename is unrelated to the title. Keep the detected CBZ alias.
	const key = "opaque.cbz"
	data := "PK\x05\x06" + strings.Repeat("\x00", 18)
	if err := os.WriteFile(filepath.Join(dir, key), []byte(data), 0400); err != nil {
		t.Fatal(err)
	}
	file, err := source.OpenRawArchive(t.Context(), root, key, media.FormatZIP)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.Sum256([]byte(data))
	l := location{archive: uuid.New(), title: "海 と空 (1)+100%\r\nX-Injected:yes", sourceBytes: int64(len(data)), sourceDigest: digest[:]}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := streamRawDownload(w, r, l, file, w); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL + "/download")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || string(body) != data || res.Header.Get("ETag") != fmt.Sprintf(`"%x"`, digest) {
		t.Fatalf("status=%d headers=%v body=%q err=%v", res.StatusCode, res.Header, body, err)
	}
	const want = `attachment; filename="_ __ (1)+100_X-Injected yes.cbz"; filename*=UTF-8''%E6%B5%B7%20%E3%81%A8%E7%A9%BA%20%281%29%2B100%25X-Injected%20yes.cbz`
	if res.Header.Get("Content-Disposition") != want || res.Header.Get("X-Injected") != "" {
		t.Fatalf("unexpected response headers: %v", res.Header)
	}
}

func TestFastDownloadETagTracksRevision(t *testing.T) {
	req := httptest.NewRequest("GET", "/download", nil)
	l := location{fast: true, revision: uuid.New()}
	old := httptest.NewRecorder()
	downloadHeaders(old, req, l, ".zip", "application/zip")
	req.Header.Set("If-None-Match", old.Header().Get("ETag"))
	l.revision = uuid.New()
	if downloadHeaders(httptest.NewRecorder(), req, l, ".zip", "application/zip") {
		t.Fatal("reused a validator from an older prefix-matching revision")
	}
}

func TestVerifiedRawResponseStreamsSinglePass(t *testing.T) {
	w := httptest.NewRecorder()
	p := &streamingProbe{w: w}
	req := httptest.NewRequest("GET", "/download", nil)
	digest := sha256.Sum256([]byte("ab"))
	l := location{sourceBytes: 2, sourceDigest: digest[:]}
	if err := streamRawDownload(w, req, l, p, w); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || w.Header().Get("ETag") != fmt.Sprintf(`"%x"`, digest) || w.Body.String() != "ab" || p.opens != 1 {
		t.Fatalf("raw: status=%d headers=%v body=%q opens=%d", w.Code, w.Header(), w.Body, p.opens)
	}
	w = httptest.NewRecorder()
	p = &streamingProbe{w: w}
	l.sourceBytes++
	if err := streamRawDownload(w, req, l, p, w); !errors.Is(err, source.ErrSourceChanged) || p.reads != 0 {
		t.Fatalf("size mismatch: err=%v reads=%d", err, p.reads)
	}
}
