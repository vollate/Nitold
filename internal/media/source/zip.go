package source

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"

	"nitold/internal/media"
)

const zipMethodZstd = 93

// Bound the streaming history independently of the uncompressed page size.
// File.Open keeps archive/zip's size and CRC checks around this decoder.
func openZIPZstd(r io.Reader) io.ReadCloser {
	const window = 32 << 20
	d, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(window), zstd.WithDecoderMaxMemory(window))
	if err != nil {
		// zip.Decompressor has no error return; surface initialization errors on Read.
		return io.NopCloser(zipDecoderError{err})
	}
	return d.IOReadCloser()
}

type zipDecoderError struct{ err error }

func (e zipDecoderError) Read([]byte) (int, error) { return 0, e.err }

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
	cdSize := binary.LittleEndian.Uint32(end16[12:16])
	// Cover the standard size sentinel and Go 1.24's 16-bit size sentinel.
	if binary.LittleEndian.Uint16(end16[10:12]) != 0xffff && cdSize != 0xffff && cdSize != 0xffffffff && binary.LittleEndian.Uint32(end16[16:20]) != 0xffffffff {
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
	if string(loc[:4]) != "PK\x06\x07" || binary.LittleEndian.Uint32(loc[4:8]) != 0 || binary.LittleEndian.Uint32(loc[16:20]) != 1 {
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

func regularZIPFile(e *zip.File) bool {
	// Mode handles Unix file types, trailing slashes and the DOS directory bit.
	// FAT/NTFS volume labels, devices and reparse points aren't ordinary pages either.
	// Some writers mix a DOS creator with Unix type bits (or vice versa).
	// Mode only interprets one set. Don't treat contradictory types as pages.
	if e.ExternalAttrs&(0x08|0x10|0x40|0x400) != 0 {
		return false
	}
	kind := (e.ExternalAttrs >> 16) & 0170000
	return (kind == 0 || kind == 0100000) && e.Mode().IsRegular()
}

// Retain at most the parent and leaf, without cleaning away suspicious segments.
func invalidZIPExample(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		if j := strings.LastIndexAny(name[:i], `/\`); j >= 0 {
			name = "…" + name[j:]
		}
	}
	return fmt.Sprintf("; invalid/hidden path example: %.96q", name)
}

func (p *pages) indexZIP(ctx context.Context, f io.ReaderAt, size int64) error {
	if err := checkZIP64Count(f, size); err != nil {
		return err
	}
	b := &metadataBudget{f, 32 << 20, true}
	zr, err := zip.NewReader(b, size)
	// ErrInsecurePath still provides a parsed directory. Never use zr.Open or
	// extract by raw name: validate every virtual key and retain e.Open below.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return err
	}
	b.active = false
	zr.RegisterDecompressor(zipMethodZstd, openZIPZstd)
	if len(zr.File) > media.MaxArchiveEntries {
		return errors.New("too many ZIP entries")
	}
	ms := []member{}
	var total uint64
	var nonRegular, invalidPath, unsupported int
	var example, attrs, invalid string
	for i, e := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.UncompressedSize64 > maxExpanded-total {
			return errors.New("ZIP exceeds expansion limit")
		}
		total += e.UncompressedSize64
		if !regularZIPFile(e) {
			nonRegular++
			if attrs == "" {
				attrs = fmt.Sprintf("; non-regular example: creator=%d attrs=%#x mode=%s", e.CreatorVersion>>8, e.ExternalAttrs, e.Mode())
			}
			continue
		}
		key := zipMemberKey(&e.FileHeader)
		switch {
		case key == "":
			invalidPath++
			if invalid == "" {
				invalid = invalidZIPExample(e.Name)
			}
		case memberMIME(key) == "":
			unsupported++
			if example == "" {
				example = fmt.Sprintf("; unsupported file %s", memberExample(key))
			}
		default:
			if len(ms) >= media.MaxArchivePages {
				return errors.New("too many pages")
			}
			if e.Flags&1 != 0 {
				return fmt.Errorf("encrypted ZIP page %s", memberExample(key))
			}
			if e.Method != zip.Store && e.Method != zip.Deflate && e.Method != zipMethodZstd {
				return fmt.Errorf("unsupported ZIP compression method %d for %s", e.Method, memberExample(key))
			}
			ms = append(ms, member{key, i, int64(e.UncompressedSize64), e.Open})
		}
	}
	if len(ms) == 0 {
		return fmt.Errorf("no indexable image pages (non-regular=%d, invalid/hidden path=%d, unsupported extension=%d)%s%s%s", nonRegular, invalidPath, unsupported, example, attrs, invalid)
	}
	return p.init(ms)
}
