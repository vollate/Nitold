package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"

	"nitold/internal/media"
)

// Member is a published page locator, not a path supplied by the client.
type Member struct {
	Key, MIME string
	Size      int64 // -1 if the manifest has no length
	Digest    []byte
}

func (p Member) Open(ctx context.Context, s media.MediaSource, fast bool) (io.ReadCloser, string, int64, error) {
	r, mt, n, err := s.OpenPage(ctx, p.Key)
	if err != nil {
		return nil, "", 0, err
	}
	// A fast PDF describes virtual pages; PNG lengths are only known after rendering.
	virtual := fast && s.Format() == media.FormatPDF && p.Size == 0
	if n <= 0 || n > media.MaxSourcePageBytes || (p.Size >= 0 && n != p.Size && !virtual) || (!fast && mt != p.MIME) {
		r.Close()
		return nil, "", 0, ErrSourceChanged
	}
	return r, mt, n, nil
}

// Read buffers at most one bounded page for a derivative. Check its digest
// when available before publishing bytes under an immutable revision ID.
func (p Member) Read(ctx context.Context, s media.MediaSource, fast bool) ([]byte, string, error) {
	if p.Size > media.MaxPageBytes {
		return nil, "", media.ErrRenderPageTooLarge
	}
	r, mt, n, err := p.Open(ctx, s, fast)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	if n > media.MaxPageBytes {
		return nil, "", media.ErrRenderPageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(ctxReader{ctx, r}, n+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) != n {
		return nil, "", ErrSourceChanged
	}
	if p.Digest != nil {
		sum := sha256.Sum256(data)
		if !bytes.Equal(sum[:], p.Digest) {
			return nil, "", ErrSourceChanged
		}
	}
	return data, mt, nil
}
