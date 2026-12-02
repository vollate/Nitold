package source

import (
	"context"
	"errors"
	"io"

	"github.com/nwaples/rardecode/v2"

	"quic-image/internal/media/scratch"
)

func (a *archive) extractRAR(ctx context.Context, w *scratch.Writer) error {
	r, err := rardecode.NewReader(a.reader(ctx), rardecode.MaxDictionarySize(128<<20))
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.UnKnownSize {
			return errors.New("unknown RAR entry size")
		}
		var src io.Reader
		if !h.IsDir && h.LinkType == 0 && h.Mode().IsRegular() && visible(h.Name) && imageName(h.Name) {
			src = ctxReader{ctx, r}
		}
		if err = w.Add(h.Name, h.UnPackedSize, src); err != nil {
			return err
		}
	}
}
