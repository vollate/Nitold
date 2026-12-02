package source

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"

	"quic-image/internal/media"
	"quic-image/internal/media/scratch"
)

func (a *archive) extractTAR(ctx context.Context, w *scratch.Writer) error {
	return walkCompressedTAR(ctx, a.reader(ctx), a.ext, func(name string, h *tar.Header, t *tar.Reader) error {
		var src io.Reader
		if h.Typeflag == tar.TypeReg && visible(name) && imageName(name) {
			src = t
		}
		return w.Add(name, h.Size, src)
	})
}
func walkCompressedTAR(ctx context.Context, r io.Reader, ext string, visit func(string, *tar.Header, *tar.Reader) error) error {
	switch ext {
	case ".tar.gz", ".tgz":
		d, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		defer d.Close()
		r = d
	case ".tar.zst", ".tzst":
		d, err := zstd.NewReader(r, zstd.WithDecoderMaxMemory(128<<20), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return err
		}
		defer d.Close()
		r = d
	}
	t := tar.NewReader(ctxReader{ctx, r})
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if err = visit(name, h, t); err != nil {
			return err
		}
	}
}

// Plain TAR needs no decompression or scratch: each ordinary member occupies
// a contiguous range on the pinned descriptor. Sparse entries are not pages.
func (p *pages) indexTAR(ctx context.Context, f io.ReaderAt, fileSize int64) error {
	raw := io.NewSectionReader(f, 0, fileSize)
	t := tar.NewReader(raw)
	var ms []member
	var total int64
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if i >= media.MaxArchiveEntries || h.Size < 0 || h.Size > media.MaxArchiveExpandedBytes-total {
			return errors.New("TAR exceeds entry or expansion limit")
		}
		total += h.Size
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag != tar.TypeReg || !visible(name) || !imageName(name) {
			continue
		}
		for k := range h.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse.") {
				return errors.New("sparse TAR pages not supported")
			}
		}
		if h.Size > media.MaxPageBytes || len(ms) >= media.MaxArchivePages {
			return errors.New("TAR exceeds page limit")
		}
		off, err := raw.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		size := h.Size
		if off > fileSize-size {
			return io.ErrUnexpectedEOF
		}
		ms = append(ms, member{name, i, size, func() (io.ReadCloser, error) { return io.NopCloser(io.NewSectionReader(f, off, size)), nil }})
	}
	return p.init(ms)
}
