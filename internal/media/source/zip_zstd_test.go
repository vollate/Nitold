package source_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash/crc32"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"nitold/internal/media"
	"nitold/internal/media/source"
)

func zstdFrame(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	must(t, err)
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}

// CreateRaw lets the central directory describe a damaged or dishonest frame.
func zstdZIP(t *testing.T, frame []byte, size uint64, crc uint32) *os.Root {
	t.Helper()
	dir, root := setup(t)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.CreateRaw(&zip.FileHeader{
		Name: "Re:Zero/01.png", Method: 93, CRC32: crc,
		CompressedSize64: uint64(len(frame)), UncompressedSize64: size,
	})
	must(t, err)
	_, err = w.Write(frame)
	must(t, err)
	must(t, z.Close())
	must(t, os.WriteFile(filepath.Join(dir, "book.zip"), b.Bytes(), 0400))
	return root
}

func TestZIPZstdPage(t *testing.T) {
	data, _ := images(t)
	root := zstdZIP(t, zstdFrame(t, data), uint64(len(data)), crc32.ChecksumIEEE(data))
	ctx := t.Context()
	o := source.Opener{}
	idx, err := o.FastScan(ctx, root, "book.zip", media.FormatZIP)
	must(t, err)
	const key = "Re:Zero/01.png"
	assertFastPages(t, idx, key)
	s, err := source.OpenPublished(ctx, o, root, "book.zip", idx.Format)
	must(t, err)
	defer s.Close()
	ps, err := s.ListPages(ctx)
	must(t, err)
	if len(ps) != 1 || ps[0].MemberKey != key || ps[0].ContentSHA256 != sha256.Sum256(data) {
		t.Fatal(ps)
	}
	r, mime, n, err := s.OpenPage(ctx, key)
	must(t, err)
	defer r.Close()
	im, err := png.Decode(r)
	must(t, err)
	if mime != "image/png" || n != int64(len(data)) || im.Bounds().Dx() != 11 || im.Bounds().Dy() != 17 {
		t.Fatal(mime, n, im.Bounds())
	}
	pageCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pending, _, _, err := s.OpenPage(pageCtx, key)
	must(t, err)
	cancel()
	_, err = io.Copy(io.Discard, pending)
	must(t, pending.Close())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancellation: %v", err)
	}
}

func TestZIPZstdInvalidStreams(t *testing.T) {
	data, _ := images(t)
	frame := zstdFrame(t, data)
	size, crc := uint64(len(data)), crc32.ChecksumIEEE(data)
	badCRC := bytes.Clone(frame)
	badCRC[len(badCRC)-1] ^= 1
	// Non-single-segment Zstandard frame, window descriptor 16 => 2^(10+16).
	largeWindow := []byte{0x28, 0xb5, 0x2f, 0xfd, 0, 16 << 3, 1, 0, 0}
	for _, tc := range []struct {
		name  string
		frame []byte
		size  uint64
		crc   uint32
		want  error
	}{
		{"corrupt", []byte("broken"), size, crc, zstd.ErrMagicMismatch},
		{"truncated", frame[:len(frame)/2], size, crc, io.ErrUnexpectedEOF},
		{"frame checksum", badCRC, size, crc, zstd.ErrCRCMismatch},
		{"ZIP checksum", frame, size, crc ^ 1, zip.ErrChecksum},
		{"window", largeWindow, size, crc, zstd.ErrWindowSizeExceeded},
		{"more than declared", frame, size - 1, crc, zip.ErrFormat},
		{"less than declared", frame, size + 1, crc, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := zstdZIP(t, tc.frame, tc.size, tc.crc)
			o := source.Opener{}
			_, err := o.FastScan(t.Context(), root, "book.zip", media.FormatZIP)
			must(t, err) // Metadata only; do not inflate during discovery.
			s, err := o.Open(root, "book.zip", media.FormatZIP)
			must(t, err)
			defer s.Close()
			if _, err = s.ListPages(t.Context()); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
	for size, want := range map[uint64]string{
		media.MaxSourcePageBytes + 1:      "exceeds size limit",
		media.MaxArchiveExpandedBytes + 1: "ZIP exceeds expansion limit",
	} {
		root := zstdZIP(t, frame, size, crc)
		_, err := (source.Opener{}).FastScan(t.Context(), root, "book.zip", media.FormatZIP)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("declared size %d: %v", size, err)
		}
	}
}
