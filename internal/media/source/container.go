package source

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strconv"

	"nitold/internal/media"
)

// The suffix is the fallback (e.g. a self-extracting ZIP). Only positive
// evidence overrides it; a decoder error never starts a second decoder.
func containerExt(r io.ReaderAt, size int64, suffix string) (string, error) {
	var block [512]byte
	b := block[:min(size, 512)]
	if _, err := r.ReadAt(b, 0); err != nil {
		return "", err
	}
	has := func(sig string) bool { return bytes.HasPrefix(b, []byte(sig)) }
	var ext string
	switch {
	// A TAR begins with an arbitrary member name, possibly even "%PDF-".
	case tarHeader(b):
		ext = ".tar"
	case has("PK\x03\x04"), has("PK\x05\x06"):
		ext = ".zip"
	case has("Rar!\x1a\x07\x00"), has("Rar!\x1a\x07\x01\x00"):
		ext = ".rar"
	case has("7z\xbc\xaf\x27\x1c"):
		ext = ".7z"
	case has("%PDF-"):
		ext = ".pdf"
	case has("\x1f\x8b\x08"), has("\x28\xb5\x2f\xfd"):
		// Bound both compressed input (including optional gzip fields) and output.
		in := io.NewSectionReader(r, 0, min(size, 1<<20))
		ext = ".tar.zst"
		if has("\x1f\x8b\x08") {
			ext = ".tar.gz"
		}
		d, err := compressedTARStream(in, ext)
		if err != nil {
			return suffix, nil
		}
		defer d.Close()
		if _, err := io.ReadFull(d, block[:]); err != nil || !tarHeader(block[:]) {
			return suffix, nil
		}
	default:
		if archiveFormat(suffix) != media.FormatZIP && hasZIPDirectory(r, size) {
			return ".zip", nil
		}
		return suffix, nil
	}
	// Preserve correct comic-book and compression aliases for original downloads.
	if ext == ".tar.gz" && suffix == ".tgz" || ext == ".tar.zst" && suffix == ".tzst" {
		return suffix, nil
	}
	if format := archiveFormat(ext); format != media.FormatTAR && format == archiveFormat(suffix) {
		return suffix, nil
	}
	return ext, nil
}

// A prepended stub hides the local header. Require a single-volume footer,
// a consistent comment length and a central-directory signature, not a PK
// string somewhere in the stub. ZIP64 still goes through the normal ZIP path
// for ZIP suffixes. This probe neither indexes entries nor inflates data.
func hasZIPDirectory(r io.ReaderAt, size int64) bool {
	const end = 22
	tail := make([]byte, min(size, end+65535))
	if len(tail) < end {
		return false
	}
	base := size - int64(len(tail))
	if _, err := r.ReadAt(tail, base); err != nil {
		return false
	}
	i := bytes.LastIndex(tail[:len(tail)-end+4], []byte("PK\x05\x06"))
	if i < 0 {
		return false
	}
	b := tail[i:]
	le := binary.LittleEndian
	if int(le.Uint16(b[20:])) != len(b)-end || le.Uint32(b[4:]) != 0 || le.Uint16(b[8:]) != le.Uint16(b[10:]) || le.Uint16(b[10:]) == 0 {
		return false
	}
	n := int64(le.Uint32(b[12:]))
	start := base + int64(i) - n
	if n < 46 || start < int64(le.Uint32(b[16:])) {
		return false
	}
	var sig [4]byte
	_, err := r.ReadAt(sig[:], start)
	return err == nil && string(sig[:]) == "PK\x01\x02"
}

func tarHeader(b []byte) bool {
	if len(b) != 512 {
		return false
	}
	want, err := strconv.ParseUint(string(bytes.Trim(b[148:156], " \x00")), 8, 32)
	if err != nil {
		return false
	}
	// Historical TAR writers used signed bytes; archive/tar accepts both.
	sum, signed := uint64(8*' '), int64(8*' ')
	for i, v := range b {
		if i < 148 || i >= 156 {
			sum += uint64(v)
			signed += int64(int8(v))
		}
	}
	return sum == want || signed == int64(want)
}

// Pin before probing. Every downstream reader borrows this same descriptor.
func openDetected(ctx context.Context, root *os.Root, rel string) (fileSource, error) {
	f, err := openRegular(root, rel)
	if err != nil {
		return fileSource{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return fileSource{}, err
	}
	ext, err := containerExt(contextReaderAt{ctx, f}, st.Size(), extension(rel))
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		f.Close()
		return fileSource{}, err
	}
	return fileSource{file: f, size: st.Size(), ext: ext, format: archiveFormat(ext)}, nil
}

func containerError(rel string, ext string, err error) error {
	return fmt.Errorf("%q (declared %s, selected %s): %w", rel, extension(rel), ext, err)
}
