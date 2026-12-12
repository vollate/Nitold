package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nitold/internal/media"
	"nitold/internal/media/scratch"
)

type pdfSource struct {
	*archive
	ppm   string
	count int
}

func tool(dir, name string) (string, error) {
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		name = filepath.Join(abs, name)
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%w: %w (install poppler-utils in the nitold runtime or set NITOLD_POPPLER_BIN_DIR)", media.ErrToolUnavailable, err)
	}
	return p, nil
}

type infoBuffer struct{ buf bytes.Buffer }

func (b *infoBuffer) Write(p []byte) (int, error) {
	if len(p) > 4<<20-b.buf.Len() {
		return 0, errors.New("oversized pdfinfo output")
	}
	return b.buf.Write(p)
}

// Supply the pinned PDF on stdin, never a mutable library pathname. Limits
// are applied before exec, not in a post-Start race. No caller data is shell code.
func (p *pdfSource) run(ctx context.Context, stdout io.Writer, stdin io.Reader, bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	argv := append([]string{"-c", `ulimit -v 1048576 && ulimit -f 131072 && exec "$@"`, "poppler", bin}, args...)
	cmd := exec.CommandContext(ctx, "/bin/sh", argv...)
	cmd.WaitDelay = time.Second
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(bin), err)
	}
	return nil
}
func openPDF(ctx context.Context, a *archive, dir string) (media.MediaSource, error) {
	ppm, err := tool(dir, "pdftoppm")
	if err != nil {
		return nil, err
	}
	p := &pdfSource{archive: a, ppm: ppm}
	ps, err := p.infoPages(ctx, dir)
	if err != nil {
		return nil, err
	}
	p.count = len(ps)
	return p, nil
}
func (p *pdfSource) infoPages(ctx context.Context, dir string) ([]media.PageInfo, error) {
	info, err := tool(dir, "pdfinfo")
	if err != nil {
		return nil, err
	}
	var out infoBuffer
	// Pass the pinned descriptor as a seekable file, so pdfinfo can seek to
	// the xref instead of copying the entire PDF from a pipe.
	if err = p.run(ctx, &out, p.file, info, "-f", "1", "-l", strconv.Itoa(media.MaxArchivePages), "/dev/fd/0"); err != nil {
		return nil, err
	}
	return pdfMetadata(out.buf.String())
}

var sizeLine = regexp.MustCompile(`^Page\s+(?:(\d+)\s+)?size:\s*(\S+)\s+x\s+(\S+)\s+pts\b`)
var rotLine = regexp.MustCompile(`^Page\s+(?:(\d+)\s+)?rot:\s*(-?\d+)`)

func pdfMetadata(info string) ([]media.PageInfo, error) {
	var count int
	sizes := map[int][2]float64{}
	rot := map[int]int{}
	for _, line := range strings.Split(info, "\n") {
		if n, ok := strings.CutPrefix(line, "Pages:"); ok {
			count, _ = strconv.Atoi(strings.TrimSpace(n))
		}
		if m := sizeLine.FindStringSubmatch(line); m != nil {
			i, _ := strconv.Atoi(m[1])
			w, _ := strconv.ParseFloat(m[2], 64)
			h, _ := strconv.ParseFloat(m[3], 64)
			sizes[i] = [2]float64{math.Ceil(w * 150 / 72), math.Ceil(h * 150 / 72)}
		}
		if m := rotLine.FindStringSubmatch(line); m != nil {
			i, _ := strconv.Atoi(m[1])
			rot[i], _ = strconv.Atoi(m[2])
		}
	}
	if count < 1 || count > media.MaxArchivePages {
		return nil, errors.New("invalid PDF page count")
	}
	ps := make([]media.PageInfo, 0, count)
	for i := 1; i <= count; i++ {
		wh, ok := sizes[i]
		angle := rot[i]
		if !ok {
			wh = sizes[0]
			angle = rot[0]
		}
		w, h := wh[0], wh[1]
		if angle%180 != 0 {
			w, h = h, w
		}
		if !(w >= 1 && h >= 1 && w <= media.MaxImageWidth && h <= media.MaxImageHeight && w*h <= media.MaxImagePixels) {
			return nil, errors.New("invalid PDF dimensions")
		}
		ps = append(ps, media.PageInfo{PageNo: i, MemberKey: pageKey(i), MemberIndex: i - 1, MediaType: "image/png", Width: int(w), Height: int(h)})
	}
	return ps, nil
}
func pageKey(n int) string { return fmt.Sprintf("page-%d.png", n) }
func (p *pdfSource) windowKey(n int) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("pdf/png/150/v1:%x:%d", p.key, n)))
}
func (p *pdfSource) renderWindow(ctx context.Context, w *scratch.Writer, start int) error {
	dir, err := os.MkdirTemp("", "nitold-poppler-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	end := min(start+2, p.count)
	prefix := filepath.Join(dir, "page")
	if err = p.run(ctx, nil, p.reader(ctx), p.ppm, "-png", "-r", "150", "-f", strconv.Itoa(start), "-l", strconv.Itoa(end), "-", prefix); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(files) != end-start+1 {
		return errors.New("incomplete PDF window")
	}
	for _, e := range files {
		name := e.Name()
		digits, ok := strings.CutPrefix(name, "page-")
		digits, ext := strings.CutSuffix(digits, ".png")
		n, err := strconv.Atoi(digits)
		if !e.Type().IsRegular() || !ok || !ext || err != nil || n < start || n > end {
			return errors.New("unexpected pdftoppm output")
		}
		if err = addPNG(w, dir, name, n); err != nil {
			return err
		}
	}
	// Do not publish a window under the old digest after an in-place edit.
	return p.checkKey(ctx)
}
func addPNG(w *scratch.Writer, dir, name string, n int) error {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() > media.MaxPageBytes {
		return errors.New("PDF page too large")
	}
	c, err := png.DecodeConfig(io.NewSectionReader(f, 0, st.Size()))
	if err != nil {
		return err
	}
	if c.Width > media.MaxImageWidth || c.Height > media.MaxImageHeight || int64(c.Width)*int64(c.Height) > media.MaxImagePixels {
		return errors.New("PDF output exceeds pixel budget")
	}
	return w.Add(pageKey(n), st.Size(), f)
}
func (p *pdfSource) OpenPage(ctx context.Context, key string) (io.ReadCloser, string, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", 0, err
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(key, "page-"), ".png"))
	if err != nil || n < 1 || n > p.count || key != pageKey(n) {
		return nil, "", 0, fs.ErrNotExist
	}
	var entry *scratch.Entry
	for i := n; i >= max(1, n-2); i-- {
		entry, err = p.store.Lookup(p.windowKey(i))
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, "", 0, err
		}
	}
	if entry == nil {
		entry, err = p.store.Get(ctx, p.windowKey(n), func(w *scratch.Writer) error { return p.renderWindow(ctx, w, n) })
		if err != nil {
			return nil, "", 0, err
		}
	}
	for _, m := range entry.Files() {
		if m.Name == key {
			f, err := entry.Open(m.Index)
			if err != nil {
				entry.Close()
				return nil, "", 0, err
			}
			return stream{ctxReader{ctx, f}, pinnedPage{f, entry}}, "image/png", m.Size, nil
		}
	}
	entry.Close()
	return nil, "", 0, errors.New("missing PDF window member")
}

// Keep the bytes charged to the scratch quota until the consumer closes the file.
type pinnedPage struct {
	file   *os.File
	window *scratch.Entry
}

func (p pinnedPage) Close() error { return errors.Join(p.file.Close(), p.window.Close()) }

// Manifest hashes and byte lengths describe the rendered PNG (not PDF points).
func (p *pdfSource) ListPages(ctx context.Context) ([]media.PageInfo, error) {
	ps := make([]media.PageInfo, 0, p.count)
	var total int64
	for i := 1; i <= p.count; i++ {
		key := pageKey(i)
		r, mime, size, err := p.OpenPage(ctx, key)
		if err != nil {
			return nil, err
		}
		total += size
		h := sha256.New()
		tee := io.TeeReader(r, h)
		c, err := png.DecodeConfig(tee)
		if err == nil {
			_, err = io.Copy(io.Discard, tee)
		}
		r.Close()
		if err != nil {
			return nil, err
		}
		if total > media.MaxArchiveExpandedBytes {
			return nil, errors.New("PDF expansion limit")
		}
		page := media.PageInfo{PageNo: i, MemberKey: key, MemberIndex: i - 1, MediaType: mime, Width: c.Width, Height: c.Height, SourceBytes: size}
		copy(page.ContentSHA256[:], h.Sum(nil))
		ps = append(ps, page)
	}
	return ps, nil
}
