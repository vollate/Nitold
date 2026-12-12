package source

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/bodgit/sevenzip"

	"nitold/internal/media"
)

// NewReader allocates from untrusted 7z header counts before exposing its
// index. A ReaderAt byte limit or recover in the server cannot bound that heap.
// Re-exec the same binary with only the pinned read-only input on stdin. No
// library pathname, application credentials or writable scratch FD is passed.
const sevenZipHelper = "--nitold-internal-7z"

func init() {
	if len(os.Args) != 3 || os.Args[1] != sevenZipHelper {
		return
	}
	mode := os.Args[2]
	if mode != "index" && mode != "extract" {
		os.Exit(2)
	}
	if err := limitSevenZipMemory(); err != nil {
		fmt.Fprint(os.Stderr, "cannot enforce 7z memory limit: ", err)
		os.Exit(2) // Never run this decoder unbounded.
	}
	if err := emitSevenZip(os.Stdin, os.Stdout, mode == "extract"); err != nil {
		fmt.Fprint(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Stream records: big-endian size, name length, name, then (extract mode
// only) exactly size bytes. Empty name accounts for a skipped member.
func emitSevenZip(f *os.File, out io.Writer, extract bool) error {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("invalid 7z descriptor")
	}
	z, err := sevenzip.NewReader(f, st.Size())
	if err != nil {
		return err
	}
	if len(z.File) > media.MaxArchiveEntries {
		return errors.New("too many 7z entries")
	}
	w := bufio.NewWriter(out)
	var total uint64
	pages := 0
	for _, m := range z.File {
		n := m.UncompressedSize
		if n > media.MaxArchiveExpandedBytes-total {
			return errors.New("7z expansion limit")
		}
		total += n
		var name string
		if m.Mode().IsRegular() && scratchPage(m.Name) {
			name = m.Name
			pages++
			if n > media.MaxSourcePageBytes || pages > media.MaxArchivePages {
				return errors.New("7z exceeds page limit")
			}
		}
		var header [10]byte
		binary.BigEndian.PutUint64(header[:8], n)
		binary.BigEndian.PutUint16(header[8:], uint16(len(name)))
		if _, err := w.Write(header[:]); err != nil {
			return err
		}
		if _, err := w.WriteString(name); err != nil {
			return err
		}
		if !extract || name == "" {
			continue
		}
		r, err := m.Open()
		if err != nil {
			return err
		}
		crc := crc32.NewIEEE()
		copied, err := io.Copy(io.MultiWriter(w, crc), io.LimitReader(r, int64(n)+1))
		if err = errors.Join(err, r.Close()); err != nil {
			return err
		}
		if copied != int64(n) || (m.CRC32 != 0 && crc.Sum32() != m.CRC32) {
			return errors.New("7z member size or checksum mismatch")
		}
	}
	return w.Flush()
}

// Retain a short diagnostic even if a fatal runtime error prints a stack.
// Don't back-pressure stderr while draining member bytes from stdout.
type decoderDiagnostic struct{ buf bytes.Buffer }

func (d *decoderDiagnostic) Write(p []byte) (int, error) {
	_, _ = d.buf.Write(p[:min(len(p), 512-d.buf.Len())])
	return len(p), nil
}

var sevenZipSlot = make(chan struct{}, 1)

func walkSevenZip(ctx context.Context, file *os.File, extract bool, visit func(string, int64, io.Reader) error) error {
	select {
	case sevenZipSlot <- struct{}{}:
		defer func() { <-sevenZipSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	mode := "index"
	if extract {
		mode = "extract"
	}
	cmd := exec.CommandContext(ctx, exe, sevenZipHelper, mode)
	cmd.Dir = "/"
	cmd.Stdin = file
	cmd.Env = []string{"GOMAXPROCS=1", "GOMEMLIMIT=192MiB", "GORACE=atexit_sleep_ms=0"}
	var diag decoderDiagnostic
	cmd.Stderr = &diag
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReader(pipe)
	for {
		var h [10]byte
		_, err = io.ReadFull(r, h[:])
		if err == io.EOF {
			err = nil
			break
		}
		if err != nil {
			break
		}
		size := binary.BigEndian.Uint64(h[:8])
		length := binary.BigEndian.Uint16(h[8:])
		if size > media.MaxArchiveExpandedBytes || length > 4096 {
			err = errors.New("invalid 7z record")
			break
		}
		name := make([]byte, length)
		if _, err = io.ReadFull(r, name); err != nil {
			break
		}
		var page io.Reader
		if length != 0 {
			if !scratchPage(string(name)) || size > media.MaxSourcePageBytes {
				err = errors.New("invalid 7z page")
				break
			}
			if extract {
				page = io.LimitReader(r, int64(size))
			}
		}
		if err = visit(string(name), int64(size), page); err != nil {
			break
		}
	}
	if err != nil {
		_ = cmd.Process.Kill()
	}
	wait := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if wait != nil {
		return fmt.Errorf("7z decoder: %w: %s", wait, diag.buf.Bytes())
	}
	return nil
}
