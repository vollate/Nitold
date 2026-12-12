package source

import (
	"context"
	"io"

	"nitold/internal/media/scratch"
)

type contextReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (r contextReaderAt) ReadAt(b []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.ReadAt(b, off)
}

func (a *archive) extract7z(ctx context.Context, w *scratch.Writer) error {
	return walkSevenZip(ctx, a.file, true, w.Add)
}
