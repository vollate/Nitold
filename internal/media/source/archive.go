package source

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"io"
	"os"

	"quic-image/internal/media"
	"quic-image/internal/media/scratch"
)

// PrefixSHA1 is LANraragi's legacy identifier (512000 decimal bytes, not 512 KiB).
func PrefixSHA1(ctx context.Context, root *os.Root, relPath string) (sum [20]byte, err error) {
	f, err := openRegular(root, relPath)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha1.New()
	_, err = io.Copy(h, io.LimitReader(ctxReader{ctx, f}, 512000))
	copy(sum[:], h.Sum(nil))
	return sum, err
}

type fileSource struct {
	file   *os.File
	size   int64
	ext    string
	format media.Format
}

func (f *fileSource) Format() media.Format { return f.format }
func (f *fileSource) Close() error         { return f.file.Close() }
func (f *fileSource) reader(ctx context.Context) io.Reader {
	return ctxReader{ctx, io.NewSectionReader(f.file, 0, f.size)}
}
func (f *fileSource) OpenRaw(ctx context.Context) (io.ReadCloser, int64, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, "", err
	}
	return io.NopCloser(f.reader(ctx)), f.size, f.ext, nil
}
func (f *fileSource) SourceSHA256(ctx context.Context) (sum [32]byte, err error) {
	st, err := f.file.Stat()
	if err != nil {
		return sum, err
	}
	if st.Size() != f.size {
		return sum, ErrSourceChanged
	}
	h := sha256.New()
	n, err := io.Copy(h, f.reader(ctx))
	if err == nil && n != f.size {
		err = io.ErrUnexpectedEOF
	}
	copy(sum[:], h.Sum(nil))
	return sum, err
}

type archive struct {
	fileSource
	pages
	store   *scratch.Store
	temp    string
	entry   *scratch.Entry
	key     [32]byte
	keyed   bool
	mtimeNS int64
}

func (a *archive) Close() error {
	if a.entry != nil {
		a.entry.Close()
	}
	err := a.fileSource.Close()
	if a.temp != "" {
		err = errors.Join(err, os.RemoveAll(a.temp))
	}
	return err
}
func (o Opener) openArchive(ctx context.Context, root *os.Root, path string, format media.Format) (_ media.MediaSource, err error) {
	f, err := openRegular(root, path)
	if err != nil {
		return nil, err
	}
	a := &archive{fileSource: fileSource{file: f, ext: extension(path), format: format}, store: o.Scratch}
	defer func() {
		if err != nil {
			a.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	a.size = st.Size()
	a.mtimeNS = st.ModTime().UnixNano()
	if format == media.FormatTAR && a.ext == ".tar" {
		if err = a.indexTAR(ctx, f, a.size); err != nil {
			return nil, err
		}
		return a, nil
	}
	// Without an application-wide store, keep bounded private scratch for the
	// lifetime of this source. Never buffer an entire solid archive in RAM.
	if a.store == nil {
		a.temp, err = os.MkdirTemp("", "qi-source-")
		if err != nil {
			return nil, err
		}
		a.store, err = scratch.NewStore(a.temp, 0)
		if err != nil {
			return nil, err
		}
	}
	a.key, err = a.fileSource.SourceSHA256(ctx)
	if err != nil {
		return nil, err
	}
	a.keyed = true
	if err = a.checkKey(ctx); err != nil {
		return nil, err
	}
	if format == media.FormatPDF {
		return openPDF(ctx, a, o.PopplerBinDir)
	}
	a.entry, err = a.store.Get(ctx, a.key, func(w *scratch.Writer) error {
		var err error
		switch format {
		case media.FormatRAR:
			err = a.extractRAR(ctx, w)
		case media.FormatTAR:
			err = a.extractTAR(ctx, w)
		case media.FormatSevenZip:
			err = a.extract7z(ctx, w)
		}
		if err != nil {
			return err
		}
		return a.checkKey(ctx)
	})
	if err != nil {
		return nil, err
	}
	var ms []member
	for _, m := range a.entry.Files() {
		ms = append(ms, member{m.Name, m.Index, m.Size, func() (io.ReadCloser, error) { return a.entry.Open(m.Index) }})
	}
	if err = a.init(ms); err != nil {
		return nil, err
	}
	return a, nil
}
func (a *archive) checkKey(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := a.file.Stat()
	if err == nil && (st.Size() != a.size || st.ModTime().UnixNano() != a.mtimeNS) {
		return ErrSourceChanged
	}
	return err
}

// Extracted archives were hashed before opening their scratch entry. Reuse
// that immutable key only while the pinned descriptor's metadata still agrees.
func (a *archive) SourceSHA256(ctx context.Context) ([32]byte, error) {
	if !a.keyed { // Plain TAR is indexed without pre-hashing.
		return a.fileSource.SourceSHA256(ctx)
	}
	if err := a.checkKey(ctx); err != nil {
		return [32]byte{}, err
	}
	return a.key, nil
}

// RawArchive pins an original file for a download. Unlike opening a decoder,
// it does not extract solid archives or require Poppler to serve an existing PDF.
type RawArchive interface {
	media.RawFileSource
	SourceSHA256(context.Context) ([32]byte, error)
	io.Closer
}

func OpenRawArchive(root *os.Root, rel string, format media.Format) (RawArchive, error) {
	ext := extension(rel)
	if !visible(rel) || archiveFormat(ext) == "" || archiveFormat(ext) != format {
		return nil, media.ErrUnsupportedFormat
	}
	f, e := openRegular(root, rel)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, e
	}
	return &fileSource{file: f, size: st.Size(), ext: ext, format: format}, nil
}
