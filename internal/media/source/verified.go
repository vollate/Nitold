package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"nitold/internal/media"
)

var ErrSourceChanged = errors.New("published source changed; rescan required")

// OpenVerifiedPage checks the manifest without buffering an original page. A
// folder file may have been replaced between scan and request: pin that file
// through both passes. ZIP members use the already pinned archive descriptor.
func OpenVerifiedPage(ctx context.Context, s media.MediaSource, key string, size int64, sum []byte) (io.ReadCloser, error) {
	if size <= 0 || size > media.MaxSourcePageBytes {
		return nil, ErrSourceChanged
	}
	verify := func(r io.Reader) error {
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(ctxReader{ctx, r}, size+1))
		if err != nil {
			return err
		}
		if n != size || !bytes.Equal(sum, h.Sum(nil)) {
			return ErrSourceChanged
		}
		return nil
	}
	if d, ok := s.(*folder); ok {
		if _, ok := d.lookup[key]; !ok {
			return nil, ErrSourceChanged
		}
		f, err := openRegular(d.root, key)
		if err != nil {
			return nil, err
		}
		if err = verify(f); err != nil {
			f.Close()
			return nil, err
		}
		return stream{ctxReader{ctx, io.NewSectionReader(f, 0, size)}, f}, nil
	}
	r, _, _, err := s.OpenPage(ctx, key)
	if err != nil {
		return nil, err
	}
	err = verify(r)
	r.Close()
	if err != nil {
		return nil, err
	}
	r, _, _, err = s.OpenPage(ctx, key)
	return r, err
}

// RawZIP returns a bounded reader on the same file descriptor we verified.
// The caller must keep s open until the download completes.
func RawZIP(ctx context.Context, s media.MediaSource, digest []byte) (io.Reader, int64, error) {
	z, ok := s.(*zipSource)
	if !ok {
		return nil, 0, errors.New("not a ZIP")
	}
	sum, err := z.SourceSHA256(ctx)
	if err != nil {
		return nil, 0, err
	}
	if !bytes.Equal(sum[:], digest) {
		return nil, 0, ErrSourceChanged
	}
	return ctxReader{ctx, io.NewSectionReader(z.file, 0, z.size)}, z.size, nil
}
