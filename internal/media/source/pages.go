package source

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"path"
	"sort"

	_ "golang.org/x/image/webp"

	"nitold/internal/media"
)

const maxExpanded = media.MaxArchiveExpandedBytes

var errNotImage = errors.New("unsupported image signature")

func memberExample(key string) string {
	return fmt.Sprintf("%.80q (ext %.16q)", path.Base(key), path.Ext(key))
}

func signatureExample(b []byte) string {
	if len(b) == 0 {
		return "empty file"
	}
	if len(b) >= 2 && string(b[:2]) == "BM" {
		return "BMP"
	}
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		return fmt.Sprintf("ISO BMFF %.4q", b[8:12])
	}
	return fmt.Sprintf("magic % x", b[:min(8, len(b))])
}

type member struct {
	key   string
	index int
	size  int64
	open  func() (io.ReadCloser, error)
}

type pages struct {
	sorted []member
	lookup map[string]int
}

func (p *pages) init(ms []member) error {
	if len(ms) > media.MaxArchivePages {
		return errors.New("too many pages")
	}
	sort.Slice(ms, func(i, j int) bool { return NaturalLess(ms[i].key, ms[j].key) })
	p.sorted = ms
	p.lookup = make(map[string]int, len(ms))
	var sum int64
	for i, m := range ms {
		if _, ok := p.lookup[m.key]; ok {
			return fmt.Errorf("duplicate page %q", m.key)
		}
		p.lookup[m.key] = i
		if m.size < 0 || m.size > media.MaxSourcePageBytes {
			return fmt.Errorf("page %q exceeds size limit (%d bytes, limit %d)", m.key, m.size, media.MaxSourcePageBytes)
		}
		sum += m.size
		if sum > maxExpanded {
			return errors.New("archive exceeds expansion limit")
		}
	}
	return nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

// Read through the final EOF (archive/zip validates its CRC there). The
// sentinel byte detects growth but is never returned to an OpenPage caller.
type exactReader struct {
	r    io.Reader
	left int64
}

func (r *exactReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if int64(n) > r.left {
		return int(r.left), errors.New("page larger than advertised")
	}
	r.left -= int64(n)
	if err == io.EOF && r.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

type stream struct {
	io.Reader
	io.Closer
}

func (p *pages) OpenPage(ctx context.Context, key string) (io.ReadCloser, string, int64, error) {
	i, ok := p.lookup[key]
	if !ok {
		return nil, "", 0, fs.ErrNotExist
	}
	m := p.sorted[i]
	if err := ctx.Err(); err != nil {
		return nil, "", 0, err
	}
	f, err := m.open()
	if err != nil {
		return nil, "", 0, err
	}
	r := bufio.NewReader(&exactReader{io.LimitReader(ctxReader{ctx, f}, m.size+1), m.size})
	b, err := r.Peek(12)
	if err != nil && err != io.EOF {
		f.Close()
		return nil, "", 0, err
	}
	mime := sniff(b)
	if mime == "" {
		f.Close()
		return nil, "", 0, fmt.Errorf("%w (%s)", errNotImage, signatureExample(b))
	}
	return stream{r, f}, mime, m.size, nil
}

func (p *pages) ListPages(ctx context.Context) ([]media.PageInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]media.PageInfo, 0, len(p.sorted))
	var example string
	for _, m := range p.sorted {
		r, mime, n, err := p.OpenPage(ctx, m.key)
		if errors.Is(err, errNotImage) {
			if example == "" {
				example = fmt.Sprintf("%s: %s", memberExample(m.key), err)
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		tee := io.TeeReader(r, h)
		cfg, fmtName, err := image.DecodeConfig(tee)
		if err == nil && (mime != "image/"+fmtName || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > media.MaxImageWidth || cfg.Height > media.MaxImageHeight || int64(cfg.Width)*int64(cfg.Height) > media.MaxImagePixels) {
			err = errors.New("invalid image header or dimensions")
		}
		if err == nil {
			_, err = io.Copy(io.Discard, tee)
		}
		r.Close()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", m.key, err)
		}
		info := media.PageInfo{PageNo: len(out) + 1, MemberKey: m.key, MemberIndex: m.index, MediaType: mime, Width: cfg.Width, Height: cfg.Height, SourceBytes: n}
		copy(info.ContentSHA256[:], h.Sum(nil))
		out = append(out, info)
	}
	if len(out) == 0 && example != "" {
		return nil, fmt.Errorf("no indexable image pages: all %d candidates have unsupported image signatures; e.g. %s", len(p.sorted), example)
	}
	return out, nil
}
