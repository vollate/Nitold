package source

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"

	"github.com/bodgit/sevenzip"

	"quic-image/internal/media"
	"quic-image/internal/media/scratch"
)

func (a *archive) extract7z(ctx context.Context, w *scratch.Writer) (err error) {
	// Keep malformed decoder metadata from panicking the scanner process.
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("invalid 7z archive: %v", v)
		}
	}()
	r, err := sevenzip.NewReader(a.file, a.size)
	if err != nil {
		return err
	}
	if len(r.File) > media.MaxArchiveEntries {
		return errors.New("too many 7z entries")
	}
	for _, f := range r.File {
		if f.UncompressedSize > media.MaxArchiveExpandedBytes {
			return errors.New("7z expansion limit")
		}
		size := int64(f.UncompressedSize)
		if !f.Mode().IsRegular() || !visible(f.Name) || !imageName(f.Name) {
			if err = w.Add(f.Name, size, nil); err != nil {
				return err
			}
			continue
		}
		if size > media.MaxPageBytes {
			return errors.New("7z page too large")
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		crc := crc32.NewIEEE()
		err = errors.Join(w.Add(f.Name, size, io.TeeReader(rc, crc)), rc.Close())
		if err == nil && f.CRC32 != 0 && crc.Sum32() != f.CRC32 {
			return errors.New("7z page checksum mismatch")
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}
