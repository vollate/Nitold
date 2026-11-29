package source_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"quic-image/internal/media"
	"quic-image/internal/media/scratch"
	"quic-image/internal/media/source"
)

func tarFixture(t *testing.T, ext string) []byte {
	var b bytes.Buffer
	var out io.Writer = &b
	switch ext {
	case ".tar.gz":
		g := gzip.NewWriter(out)
		out = g
	case ".tar.zst":
		z, err := zstd.NewWriter(out)
		must(t, err)
		out = z
	}
	p, _ := images(t)
	w := tar.NewWriter(out)
	for _, name := range []string{"page10.png", "not-image.txt", "../escape.png", ".hidden/page.png", "page2.png"} {
		must(t, w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(p))}))
		_, err := w.Write(p)
		must(t, err)
	}
	must(t, w.WriteHeader(&tar.Header{Name: "link.png", Typeflag: tar.TypeSymlink, Linkname: "../x"}))
	must(t, w.Close())
	if c, ok := out.(io.Closer); ok {
		must(t, c.Close())
	}
	return b.Bytes()
}
func TestFileFormats(t *testing.T) {
	for _, tc := range []struct {
		ext string
		f   media.Format
	}{{".tar", media.FormatTAR}, {".tar.gz", media.FormatTAR}, {".tar.zst", media.FormatTAR}, {".rar", media.FormatRAR}, {".7z", media.FormatSevenZip}} {
		t.Run(tc.ext, func(t *testing.T) {
			dir, root := setup(t)
			ctx := context.Background()
			var data []byte
			if tc.f == media.FormatTAR {
				data = tarFixture(t, tc.ext)
			} else {
				var err error
				data, err = os.ReadFile("testdata/solid" + tc.ext)
				must(t, err)
			}
			path := "book" + tc.ext
			must(t, os.WriteFile(filepath.Join(dir, path), data, 0600))
			disk := t.TempDir()
			var first os.FileInfo
			for i := range 2 {
				store, err := scratch.NewStore(disk, 1<<20)
				must(t, err)
				o := source.NewOpener(store, "")
				s, err := o.Open(root, path, tc.f)
				must(t, err)
				ps, err := s.ListPages(ctx)
				must(t, err)
				if len(ps) != 2 || ps[0].MemberKey != "page2.png" || ps[1].MemberKey != "page10.png" {
					t.Fatal(ps)
				}
				for _, p := range ps {
					r, mt, n, err := s.OpenPage(ctx, p.MemberKey)
					must(t, err)
					b, err := io.ReadAll(r)
					must(t, err)
					must(t, r.Close())
					if n != int64(len(b)) || mt != "image/png" || p.ContentSHA256 != sha256.Sum256(b) || p.Width != 11 || p.Height != 17 {
						t.Fatal(p)
					}
				}
				raw, n, ext, err := s.(media.RawFileSource).OpenRaw(ctx)
				must(t, err)
				b, err := io.ReadAll(raw)
				must(t, err)
				must(t, raw.Close())
				if n != int64(len(data)) || ext != tc.ext || !bytes.Equal(b, data) {
					t.Fatal("wrong raw file")
				}
				must(t, s.Close())
				if tc.ext == ".tar" {
					es, err := os.ReadDir(disk)
					must(t, err)
					if len(es) != 0 {
						t.Fatal("plain TAR should be read in place")
					}
					continue
				}
				st, err := os.Stat(filepath.Join(disk, fmt.Sprintf("%x", sha256.Sum256(data)), "manifest"))
				must(t, err)
				if i == 1 && !os.SameFile(first, st) {
					t.Fatal("cache was rebuilt")
				}
				first = st
			}
		})
	}
}
func TestTarBudget(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	must(t, tw.WriteHeader(&tar.Header{Name: "huge.png", Size: media.MaxPageBytes + 1}))
	for _, ext := range []string{".tar", ".tar.gz", ".tar.zst"} {
		t.Run(ext, func(t *testing.T) {
			dir, root := setup(t)
			data := b.Bytes()
			var out bytes.Buffer
			if ext == ".tar.gz" {
				w := gzip.NewWriter(&out)
				_, err := w.Write(data)
				must(t, err)
				must(t, w.Close())
				data = out.Bytes()
			} else if ext == ".tar.zst" {
				w, err := zstd.NewWriter(&out)
				must(t, err)
				_, err = w.Write(data)
				must(t, err)
				must(t, w.Close())
				data = out.Bytes()
			}
			name := "huge" + ext
			must(t, os.WriteFile(filepath.Join(dir, name), data, 0600))
			s, err := (source.Opener{}).Open(root, name, media.FormatTAR)
			if err == nil {
				s.Close()
				t.Fatal("oversized tar accepted")
			}
			if !strings.Contains(err.Error(), "limit") {
				t.Fatal(err)
			}
		})
	}
}
func TestDiscoverAliases(t *testing.T) {
	dir, root := setup(t)
	expected := map[string]media.Format{}
	for format, exts := range map[media.Format][]string{media.FormatZIP: {"zip", "cbz"}, media.FormatRAR: {"rar", "cbr"}, media.FormatSevenZip: {"7z", "cb7"}, media.FormatTAR: {"tar", "tar.gz", "tgz", "tar.zst", "tzst"}, media.FormatPDF: {"pdf"}} {
		for _, ext := range exts {
			name := "Example." + strings.ToUpper(ext)
			expected[name] = format
			must(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
		}
	}
	items, err := (source.Opener{}).Discover(context.Background(), root)
	must(t, err)
	if len(items) != len(expected) {
		t.Fatal(items)
	}
	for _, it := range items {
		if it.Format != expected[it.RelPath] || it.Title != "Example" {
			t.Fatal(it)
		}
	}
}
func TestPrefixSHA1(t *testing.T) {
	dir, r := setup(t)
	b := bytes.Repeat([]byte("1234567890"), 60000)
	must(t, os.WriteFile(filepath.Join(dir, "book"), b, 0600))
	sum, err := source.PrefixSHA1(context.Background(), r, "book")
	must(t, err)
	if sum != sha1.Sum(b[:512000]) {
		t.Fatal("incorrect legacy cutoff")
	}
}
func TestPDFWindows(t *testing.T) {
	dir, root := setup(t)
	bin := t.TempDir()
	ctx := context.Background()
	p, _ := images(t)
	must(t, os.WriteFile(filepath.Join(bin, "fixture.png"), p, 0600))
	log := filepath.Join(bin, "calls")
	t.Setenv("CALL_LOG", log)
	t.Setenv("PNG_FILE", filepath.Join(bin, "fixture.png"))
	must(t, os.WriteFile(filepath.Join(dir, "book.pdf"), []byte("pinned PDF"), 0600))
	store, err := scratch.NewStore(t.TempDir(), 0)
	must(t, err)
	o := source.NewOpener(store, bin)
	open := func() (media.MediaSource, error) { return o.Open(root, "book.pdf", media.FormatPDF) }
	for _, tool := range []string{"pdfinfo", "pdftoppm"} {
		_, err := open()
		if !errors.Is(err, media.ErrToolUnavailable) {
			t.Fatalf("missing %s: %v", tool, err)
		}
		script := `#!/bin/sh
set -eu
[ "$(cat)" = 'pinned PDF' ]
`
		if tool == "pdfinfo" {
			script += `printf 'Pages: 5\nPage size: 5.28 x 8.16 pts\n'
`
		} else {
			script += `[ "$1 $2 $3 $4 $6 $8" = '-png -r 150 -f -l -' ]
echo "$5-$7" >> "$CALL_LOG"
i=$5
while [ "$i" -le "$7" ]; do cp "$PNG_FILE" "${9}-0${i}.png"; i=$((i+1)); done
`
		}
		must(t, os.WriteFile(filepath.Join(bin, tool), []byte(script), 0700))
	}
	s, err := open()
	must(t, err)
	defer s.Close()
	read := func(n int) {
		r, mt, size, err := s.OpenPage(ctx, fmt.Sprintf("page-%d.png", n))
		must(t, err)
		defer r.Close()
		b, err := io.ReadAll(r)
		must(t, err)
		if mt != "image/png" || size != int64(len(p)) || !bytes.Equal(p, b) {
			t.Fatal(n)
		}
	}
	read(2)
	read(3)
	read(4)
	read(5)
	calls, err := os.ReadFile(log)
	must(t, err)
	if string(calls) != "2-4\n5-5\n" {
		t.Fatal(string(calls))
	}
	ps, err := s.ListPages(ctx)
	must(t, err)
	if len(ps) != 5 {
		t.Fatal(ps)
	}
	for i, page := range ps {
		if page.PageNo != i+1 || page.Width != 11 || page.Height != 17 || page.ContentSHA256 != sha256.Sum256(p) {
			t.Fatal(page)
		}
	}
}

func TestPDFBudgets(t *testing.T) {
	dir, root := setup(t)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "book.pdf"), nil, 0600))
	must(t, os.WriteFile(filepath.Join(bin, "pdftoppm"), []byte("#!/bin/sh\nexit 1\n"), 0700))
	for _, metadata := range []string{"Pages: 20001\nPage size: 1 x 1 pts", "Pages: 1\nPage size: 20000 x 20000 pts", "Pages: 2\nPage 1 size: 1 x 1 pts"} {
		must(t, os.WriteFile(filepath.Join(bin, "pdfinfo"), []byte("#!/bin/sh\ncat <<'EOF'\n"+metadata+"\nEOF\n"), 0700))
		s, err := source.NewOpener(nil, bin).Open(root, "book.pdf", media.FormatPDF)
		if err == nil {
			s.Close()
			t.Fatalf("accepted invalid PDF metadata: %s", metadata)
		}
	}
}

// Optional system-tool smoke test. The scripted window tests above always run.
func TestInstalledPoppler(t *testing.T) {
	for _, tool := range []string{"pdfinfo", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("Poppler not on PATH")
		}
	}
	dir, root := setup(t)
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, obj := range []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Count 1 /Kids [3 0 R] >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 72 144] /Resources <<>> >>"} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	b.WriteString("xref\n0 4\n0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Root 1 0 R /Size 4 >>\nstartxref\n%d\n%%%%EOF\n", xref)
	must(t, os.WriteFile(filepath.Join(dir, "book.pdf"), b.Bytes(), 0600))
	s, err := (source.Opener{}).Open(root, "book.pdf", media.FormatPDF)
	must(t, err)
	defer s.Close()
	ps, err := s.ListPages(context.Background())
	must(t, err)
	if len(ps) != 1 || ps[0].Width != 150 || ps[0].Height != 300 {
		t.Fatal(ps)
	}
}
