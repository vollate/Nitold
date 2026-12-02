package source

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"quic-image/internal/media"
)

type zipSource struct {
	pages
	fileSource
}

// archive/zip builds its central directory before it exposes the entry count.
// Bound that initial metadata read as well, including malicious ZIP64 inputs.
type metadataBudget struct {
	r      io.ReaderAt
	left   int64
	active bool
}

func (b *metadataBudget) ReadAt(p []byte, off int64) (int, error) {
	if b.active {
		if int64(len(p)) > b.left {
			return 0, errors.New("archive metadata too large")
		}
		b.left -= int64(len(p))
	}
	return b.r.ReadAt(p, off)
}

// zip.NewReader can preallocate from the ZIP64 footer before reading the
// directory. Check that 64-bit count first; ordinary ZIP counts fit uint16.
func checkZIP64Count(f io.ReaderAt, size int64) error {
	const endLen = 22
	tail := make([]byte, min(size, 65*1024))
	if len(tail) < endLen {
		return zip.ErrFormat
	}
	base := size - int64(len(tail))
	if _, err := f.ReadAt(tail, base); err != nil {
		return err
	}
	i := bytes.LastIndex(tail[:len(tail)-endLen+4], []byte("PK\x05\x06"))
	if i < 0 {
		return zip.ErrFormat
	}
	end16 := tail[i:]
	if binary.LittleEndian.Uint16(end16[10:12]) != 0xffff && binary.LittleEndian.Uint32(end16[12:16]) != 0xffffffff && binary.LittleEndian.Uint32(end16[16:20]) != 0xffffffff {
		return nil
	}
	off := base + int64(i)
	if off < 20 {
		return nil
	}
	var loc [20]byte
	if _, err := f.ReadAt(loc[:], off-20); err != nil {
		return err
	}
	if string(loc[:4]) != "PK\x06\x07" {
		return nil
	}
	var end [56]byte
	at := binary.LittleEndian.Uint64(loc[8:16])
	if at > uint64(size-20) {
		return zip.ErrFormat
	}
	if _, err := f.ReadAt(end[:], int64(at)); err != nil {
		return err
	}
	if string(end[:4]) != "PK\x06\x06" {
		return zip.ErrFormat
	}
	if binary.LittleEndian.Uint64(end[32:40]) > media.MaxArchiveEntries {
		return errors.New("too many ZIP64 entries")
	}
	return nil
}

func openZIP(ctx context.Context, root *os.Root, path string) (_ media.MediaSource, err error) {
	f, err := openRegular(root, path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	z := &zipSource{fileSource: fileSource{file: f, size: st.Size(), ext: extension(path), format: media.FormatZIP}}
	if err = z.pages.indexZIP(ctx, f, st.Size()); err != nil {
		return nil, err
	}
	return z, nil
}

func (p *pages) indexZIP(ctx context.Context, f io.ReaderAt, size int64) error {
	if err := checkZIP64Count(f, size); err != nil {
		return err
	}
	b := &metadataBudget{f, 32 << 20, true}
	zr, err := zip.NewReader(b, size)
	if err != nil {
		return err
	}
	b.active = false
	if len(zr.File) > media.MaxArchiveEntries {
		return errors.New("too many ZIP entries")
	}
	ms := []member{}
	var total uint64
	for i, e := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.UncompressedSize64 > maxExpanded-total {
			return errors.New("ZIP exceeds expansion limit")
		}
		total += e.UncompressedSize64
		if !e.Mode().IsRegular() || !visible(e.Name) || !imageName(e.Name) {
			continue
		}
		ms = append(ms, member{e.Name, i, int64(e.UncompressedSize64), e.Open})
	}
	return p.init(ms)
}
