package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"quic-image/internal/config"
	"quic-image/internal/media"
	"quic-image/internal/media/source"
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
func (pageProbe) Close() error { return nil }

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
	if err := a.originalPage(w, req, location{}, p); err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf(`"%x"`, digest)
	if w.Code != 200 || w.Header().Get("ETag") != tag || w.Body.String() != "ab" || opener.opens != 1 || probe.opens != 1 {
		t.Fatalf("original: status=%d headers=%v body=%q source opens=%d member opens=%d", w.Code, w.Header(), w.Body, opener.opens, probe.opens)
	}
	req.Header.Set("If-None-Match", tag)
	w = httptest.NewRecorder()
	if err := a.originalPage(w, req, location{}, p); err != nil {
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
func TestRawDownloadSinglePass(t *testing.T) {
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
