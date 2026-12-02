package source

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"os"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"

	"quic-image/internal/media"
)

var _ media.FastScanner = Opener{}
var _ media.DimensionProber = Opener{}

// Reuse the fingerprint buffer for metadata reads (including the entire
// directory of small archives). Larger archives also need non-prefix headers.
type prefixReader struct {
	prefix []byte
	rest   io.ReaderAt
}

func (r prefixReader) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	if off >= 0 && off < int64(len(r.prefix)) {
		n = copy(b, r.prefix[off:])
		if n == len(b) {
			return n, nil
		}
	}
	m, err := r.rest.ReadAt(b[n:], off+int64(n))
	return n + m, err
}

const prefixBytes = 512000

func prefixFingerprint(size int64, prefix []byte) (sum [32]byte) {
	h := sha256.New()
	h.Write(binary.BigEndian.AppendUint64([]byte("qi-fast-v1:"), uint64(size)))
	h.Write(prefix)
	copy(sum[:], h.Sum(nil))
	return sum
}

// VerifyRevision checks the pinned descriptor (not a second path lookup) using
// the publication's hash scheme. A fast fingerprint is not a full content digest.
func VerifyRevision(ctx context.Context, src interface {
	SourceSHA256(context.Context) ([32]byte, error)
}, digest []byte, fast bool, mtime *int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var sum [32]byte
	var err error
	if fast {
		s, ok := src.(interface {
			fastFingerprint(*int64) ([32]byte, error)
		})
		if !ok {
			return ErrSourceChanged
		}
		sum, err = s.fastFingerprint(mtime)
	} else {
		sum, err = src.SourceSHA256(ctx)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(sum[:], digest) {
		return ErrSourceChanged
	}
	return nil
}
func (s *folder) fastFingerprint(_ *int64) ([32]byte, error) { return s.fingerprint, nil }
func (f *fileSource) fastFingerprint(mtime *int64) (sum [32]byte, err error) {
	st, err := f.file.Stat()
	if err != nil {
		return sum, err
	}
	if st.Size() != f.size || mtime == nil || st.ModTime().UnixNano() != *mtime {
		return sum, ErrSourceChanged
	}
	b := make([]byte, min(f.size, prefixBytes))
	if _, err = f.file.ReadAt(b, 0); err != nil {
		return sum, err
	}
	return prefixFingerprint(f.size, b), nil
}

func (o Opener) FastScan(ctx context.Context, root *os.Root, rel string, format media.Format) (res media.FastScanResult, err error) {
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !visible(rel) && !(format == media.FormatFolder && rel == ".") {
		return res, errors.New("invalid source path")
	}
	if format == media.FormatFolder {
		f, err := openFolder(ctx, root, rel)
		if err != nil {
			return res, err
		}
		defer f.Close()
		res.SourceSHA256 = f.fingerprint
		res.Pages = f.headerPages()
		return res, ctx.Err()
	}
	f, err := openRegular(root, rel)
	if err != nil {
		return res, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return res, err
	}
	size := st.Size()
	prefix := make([]byte, min(size, prefixBytes))
	if _, err = f.ReadAt(prefix, 0); err != nil {
		return res, err
	}
	id := sha1.Sum(prefix)
	res.PrefixSHA1 = hex.EncodeToString(id[:])
	res.SourceSHA256 = prefixFingerprint(size, prefix)
	r := contextReaderAt{ctx, prefixReader{prefix, f}}
	section := io.NewSectionReader(r, 0, size)
	var p pages
	var entries headerIndex
	switch format {
	case media.FormatZIP:
		err = p.indexZIP(ctx, r, size)
	case media.FormatSevenZip:
		err = entries.read7z(ctx, r, size)
	case media.FormatRAR:
		err = entries.readRAR(r, size, st)
	case media.FormatTAR:
		if extension(rel) == ".tar" {
			err = p.indexTAR(ctx, r, size)
		} else {
			err = walkCompressedTAR(ctx, section, extension(rel), func(name string, h *tar.Header, _ *tar.Reader) error {
				return entries.add(name, h.Size, h.Typeflag == tar.TypeReg)
			})
		}
	case media.FormatPDF:
		a := &archive{fileSource: fileSource{file: f, size: size, format: format}}
		res.Pages, err = (&pdfSource{archive: a}).infoPages(ctx, o.PopplerBinDir)
		return res, err
	default:
		return res, media.ErrUnsupportedFormat
	}
	if err != nil {
		return res, err
	}
	if entries.count != 0 {
		if err = p.init(entries.members); err != nil {
			return res, err
		}
	}
	res.Pages = p.headerPages()
	return res, ctx.Err()
}

func (p *pages) headerPages() []media.PageInfo {
	ps := make([]media.PageInfo, 0, len(p.sorted))
	for i, m := range p.sorted {
		ps = append(ps, media.PageInfo{PageNo: i + 1, MemberIndex: m.index, MemberKey: m.key, SourceBytes: m.size, MediaType: imageMIME(m.key)})
	}
	return ps
}

type headerIndex struct {
	members []member
	count   int
	total   int64
}

func (h *headerIndex) add(name string, size int64, regular bool) error {
	if h.count >= media.MaxArchiveEntries || size < 0 || size > media.MaxArchiveExpandedBytes-h.total {
		return errors.New("archive exceeds entry or expansion limit")
	}
	h.total += size
	if regular && visible(name) && imageName(name) {
		if size > media.MaxPageBytes || len(h.members) >= media.MaxArchivePages {
			return errors.New("archive exceeds page limit")
		}
		h.members = append(h.members, member{key: name, index: h.count, size: size})
	}
	h.count++
	return nil
}
func (h *headerIndex) read7z(ctx context.Context, r io.ReaderAt, size int64) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("invalid 7z archive: %v", v)
		}
	}()
	zr, err := sevenzip.NewReader(r, size)
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = h.add(f.Name, int64(f.UncompressedSize), f.Mode().IsRegular()); err != nil {
			return err
		}
	}
	return nil
}

// rardecode.Reader.Next decompresses the previous member of a solid stream.
// List uses the packed-block iterator instead. Expose only our pinned, seekable
// descriptor; never let the library open another volume by pathname.
type rarVolume struct {
	*io.SectionReader
	info fs.FileInfo
}

func (v rarVolume) Stat() (fs.FileInfo, error) { return v.info, nil }
func (rarVolume) Close() error                 { return nil }
func (v rarVolume) Open(name string) (fs.File, error) {
	if name != "book.rar" {
		return nil, fs.ErrNotExist
	}
	return v, nil
}
func (h *headerIndex) readRAR(r io.ReaderAt, size int64, st fs.FileInfo) error {
	// Like zip.NewReader, List builds an index before returning its count.
	budget := &metadataBudget{r: r, left: 64 << 20, active: true}
	v := rarVolume{io.NewSectionReader(budget, 0, size), st}
	files, err := rardecode.List("book.rar", rardecode.FileSystem(v), rardecode.BufferSize(512), rardecode.MaxDictionarySize(128<<20))
	if err != nil {
		return err
	}
	for _, f := range files {
		if f.UnKnownSize {
			return errors.New("unknown RAR entry size")
		}
		if err = h.add(f.Name, f.UnPackedSize, !f.IsDir && f.LinkType == 0 && f.Mode().IsRegular()); err != nil {
			return err
		}
	}
	return nil
}

func (o Opener) ProbeDimensions(ctx context.Context, root *os.Root, rel string, format media.Format, ps []media.PageInfo) ([]media.PageDimension, error) {
	if format != media.FormatFolder && format != media.FormatZIP && !(format == media.FormatTAR && extension(rel) == ".tar") {
		return nil, nil
	}
	s, err := o.OpenContext(ctx, root, rel, format)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var out []media.PageDimension
	for _, p := range ps {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if p.Width != 0 {
			continue
		}
		r, mime, _, err := s.OpenPage(ctx, p.MemberKey)
		if err != nil {
			continue
		}
		// JPEGs may place long APP segments before SOF. Bound that case too.
		cfg, kind, err := image.DecodeConfig(io.LimitReader(r, 512000))
		r.Close()
		if err != nil || mime != "image/"+kind || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > media.MaxImageWidth || cfg.Height > media.MaxImageHeight || int64(cfg.Width)*int64(cfg.Height) > media.MaxImagePixels {
			continue
		}
		out = append(out, media.PageDimension{PageNo: p.PageNo, Width: cfg.Width, Height: cfg.Height, MediaType: mime})
	}
	return out, ctx.Err()
}
