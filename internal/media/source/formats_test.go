package source_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"nitold/internal/media"
	"nitold/internal/media/scratch"
	"nitold/internal/media/source"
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
	for _, name := range []string{"Vol:1/12:30.png", "not-image.txt", "../escape.png", ".hidden/page.png", "page2.png", "C:bad.png", "dir/NUL.png"} {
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
				second := "page10.png"
				if tc.f == media.FormatTAR {
					second = "Vol:1/12:30.png"
				}
				if len(ps) != 2 || ps[0].MemberKey != "page2.png" || ps[1].MemberKey != second {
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
				matches, err := filepath.Glob(filepath.Join(disk, "*", "manifest"))
				must(t, err)
				if len(matches) != 1 || matches[0] == filepath.Join(disk, fmt.Sprintf("%x", sha256.Sum256(data)), "manifest") {
					t.Fatal("missing or legacy extraction key", matches)
				}
				st, err := os.Stat(matches[0])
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
	must(t, tw.WriteHeader(&tar.Header{Name: "huge.png", Size: media.MaxSourcePageBytes + 1}))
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
			if _, err = (source.Opener{}).FastScan(t.Context(), root, name, media.FormatTAR); err == nil || !strings.Contains(err.Error(), "limit") {
				t.Fatalf("fast TAR accepted oversized header: %v", err)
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

// Trigger cancellation on the first in-flight member, independent of disk speed
// and without a multi-GB fixture. A background context substituted during Open
// would allow the fill to publish instead.
type cancelDuringFill struct {
	context.Context
	cancel  context.CancelFunc
	scratch string
}

func (c cancelDuringFill) Err() error {
	if members, _ := filepath.Glob(filepath.Join(c.scratch, ".nitold-extract-*", "[0-9]*")); len(members) > 0 {
		c.cancel()
	}
	return c.Context.Err()
}
func TestSevenZipCancellationAndDigest(t *testing.T) {
	dir, root := setup(t)
	data, err := os.ReadFile("testdata/solid.7z")
	must(t, err)
	path := filepath.Join(dir, "book.7z")
	must(t, os.WriteFile(path, data, 0600))
	disk := t.TempDir()
	store, err := scratch.NewStore(disk, 1<<20)
	must(t, err)
	o := source.NewOpener(store, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := o.OpenContext(cancelDuringFill{ctx, cancel, disk}, root, "book.7z", media.FormatSevenZip)
	if s != nil {
		s.Close()
		t.Fatal("cancelled extraction published")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(disk)
	must(t, err)
	if len(entries) != 0 {
		t.Fatalf("incomplete scratch entry retained: %v", entries)
	}
	ctx = context.Background()
	s, err = o.OpenContext(ctx, root, "book.7z", media.FormatSevenZip)
	must(t, err)
	defer s.Close()
	hash, err := s.SourceSHA256(ctx)
	must(t, err)
	if hash != sha256.Sum256(data) {
		t.Fatal("wrong archive digest")
	}
	st, err := os.Stat(path)
	must(t, err)
	later := st.ModTime().Add(time.Minute)
	must(t, os.Chtimes(path, later, later))
	if _, err := s.SourceSHA256(ctx); !errors.Is(err, source.ErrSourceChanged) {
		t.Fatalf("cached key survived mtime change: %v", err)
	}
}

func assertFastPages(t *testing.T, res media.FastScanResult, names ...string) {
	t.Helper()
	if len(names) != len(res.Pages) {
		t.Fatalf("pages: %+v", res.Pages)
	}
	for i, p := range res.Pages {
		if p.PageNo != i+1 || p.MemberKey != names[i] || p.Width != 0 || p.Height != 0 || p.ContentSHA256 != ([32]byte{}) || p.SourceBytes <= 0 || p.MediaType != "image/png" {
			t.Fatal(p)
		}
	}
}
func assertPrefix(t *testing.T, res media.FastScanResult, data []byte) {
	t.Helper()
	prefix := data[:min(512000, len(data))]
	want := sha256.Sum256(append(binary.BigEndian.AppendUint64([]byte("qi-fast-v1:"), uint64(len(data))), prefix...))
	if res.PrefixSHA1 != fmt.Sprintf("%x", sha1.Sum(prefix)) || res.SourceSHA256 != want {
		t.Fatalf("wrong fingerprint %s %x", res.PrefixSHA1, res.SourceSHA256)
	}
}
func TestFastScanSolidAndTAR(t *testing.T) {
	for _, tc := range []struct {
		ext string
		f   media.Format
	}{{".tar", media.FormatTAR}, {".tar.gz", media.FormatTAR}, {".tar.zst", media.FormatTAR}, {".7z", media.FormatSevenZip}, {".rar", media.FormatRAR}} {
		t.Run(tc.ext, func(t *testing.T) {
			dir, root := setup(t)
			scratchPath := t.TempDir()
			store, err := scratch.NewStore(scratchPath, 1<<20)
			must(t, err)
			o := source.NewOpener(store, "")
			var b []byte
			if tc.f == media.FormatTAR {
				b = tarFixture(t, tc.ext)
			} else {
				b, err = os.ReadFile("testdata/solid" + tc.ext)
				must(t, err)
			}
			must(t, os.WriteFile(filepath.Join(dir, "book"+tc.ext), b, 0600))
			res, err := o.FastScan(t.Context(), root, "book"+tc.ext, tc.f)
			must(t, err)
			if tc.f == media.FormatTAR {
				assertFastPages(t, res, "page2.png", "Vol:1/12:30.png")
			} else {
				assertFastPages(t, res, "page2.png", "page10.png")
			}
			assertPrefix(t, res, b)
			dims, err := o.ProbeDimensions(t.Context(), root, "book"+tc.ext, tc.f, res.Pages)
			must(t, err)
			if tc.ext == ".tar" {
				if len(dims) != 2 || dims[0].Width != 11 || dims[0].Height != 17 {
					t.Fatal(dims)
				}
			} else if dims != nil {
				t.Fatal(dims)
			}
			entries, err := os.ReadDir(scratchPath)
			must(t, err)
			if len(entries) != 0 {
				t.Fatalf("unexpected scratch: %v", entries)
			}
		})
	}
}
func TestFastScanAndProbeZIPFolder(t *testing.T) {
	dir, root := setup(t)
	small, _ := images(t)
	large := make([]byte, 600000)
	copy(large, small[:33])
	binary.BigEndian.PutUint32(large[16:20], 1200)
	binary.BigEndian.PutUint32(large[20:24], 20000)
	binary.BigEndian.PutUint32(large[29:33], crc32.ChecksumIEEE(large[12:29])) // Intentionally no IDAT: dimension probing only needs IHDR.
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, entry := range []struct {
		name string
		data []byte
	}{{"p10.png", small}, {"p2.png", large}, {".skip.png", large[:1]}, {"notes.txt", nil}} {
		must(t, os.WriteFile(filepath.Join(dir, entry.name), entry.data, 0600))
		w, err := z.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		must(t, err)
		_, err = w.Write(entry.data)
		must(t, err)
	}
	must(t, z.Close()) // Damage a stored member's tail: draining it would fail ZIP CRC verification.
	b.Bytes()[len(large)-20] ^= 1
	must(t, os.WriteFile(filepath.Join(dir, "book.cbz"), b.Bytes(), 0600))
	o := source.Opener{}
	for _, tc := range []struct {
		key string
		f   media.Format
	}{{"book.cbz", media.FormatZIP}, {".", media.FormatFolder}} {
		t.Run(string(tc.f), func(t *testing.T) {
			res, err := o.FastScan(t.Context(), root, tc.key, tc.f)
			must(t, err)
			assertFastPages(t, res, "p2.png", "p10.png")
			if tc.f == media.FormatZIP {
				assertPrefix(t, res, b.Bytes())
			} else {
				h := sha256.New()
				io.WriteString(h, "qi-folder-v1:")
				for _, page := range res.Pages {
					st, err := root.Lstat(page.MemberKey)
					must(t, err)
					io.WriteString(h, page.MemberKey)
					h.Write(binary.BigEndian.AppendUint64(nil, uint64(st.Size())))
					h.Write(binary.BigEndian.AppendUint64(nil, uint64(st.ModTime().UnixNano())))
				}
				if res.PrefixSHA1 != "" || !bytes.Equal(res.SourceSHA256[:], h.Sum(nil)) {
					t.Fatal("incorrect folder fingerprint")
				}
			}
			dims, err := o.ProbeDimensions(t.Context(), root, tc.key, tc.f, res.Pages)
			must(t, err)
			want := []media.PageDimension{{PageNo: 1, MediaType: "image/png", Width: 1200, Height: 20000}, {PageNo: 2, MediaType: "image/png", Width: 11, Height: 17}}
			if !slices.Equal(dims, want) {
				t.Fatalf("dimensions: %v", dims)
			}
			res.Pages[0].Width = 1200
			dims, err = o.ProbeDimensions(t.Context(), root, tc.key, tc.f, res.Pages)
			must(t, err)
			if !slices.Equal(dims, want[1:]) {
				t.Fatal(dims)
			}
		})
	}
}
func TestPDFToolLookupDiagnostic(t *testing.T) {
	dir, root := setup(t)
	must(t, os.WriteFile(filepath.Join(dir, "book.pdf"), []byte("%PDF-1.4"), 0600))
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	check := func(toolDir, want string) {
		t.Helper()
		_, err := source.NewOpener(nil, toolDir).FastScan(t.Context(), root, "book.pdf", media.FormatPDF)
		if !errors.Is(err, media.ErrToolUnavailable) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "poppler-utils") {
			t.Fatalf("lookup: %v", err)
		}
	}
	check("", "pdfinfo")
	// An explicit directory is authoritative even if PATH contains the tool.
	must(t, os.WriteFile(filepath.Join(bin, "pdfinfo"), []byte("#!/bin/sh\nexit 42\n"), 0700))
	missing := t.TempDir()
	check(missing, filepath.Join(missing, "pdfinfo"))
}

func TestFastScanPDFInfoOnly(t *testing.T) {
	dir, root := setup(t)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "pdfinfo"), []byte("#!/bin/sh\n[ -f \"$5\" ] || exit 1\nprintf 'Pages: 2\\nPage 1 size: 72 x 144 pts\\nPage 2 size: 48 x 72 pts\\nPage 2 rot: 90\\n'\n"), 0700))
	data := []byte("PDF fixture")
	must(t, os.WriteFile(filepath.Join(dir, "book.pdf"), data, 0600))
	res, err := source.NewOpener(nil, bin).FastScan(t.Context(), root, "book.pdf", media.FormatPDF)
	must(t, err)
	assertPrefix(t, res, data)
	if len(res.Pages) != 2 || res.Pages[0].Width != 150 || res.Pages[0].Height != 300 || res.Pages[1].Width != 150 || res.Pages[1].Height != 100 {
		t.Fatal(res.Pages)
	}
}

// Discovery is part of the scan budget too. A visible regular image entry
// needs only directory metadata, even if reading its contents is not allowed.
func TestFastScanFolderDoesNotOpenImages(t *testing.T) {
	dir, root := setup(t)
	must(t, os.WriteFile(filepath.Join(dir, "unreadable.png"), []byte("not a decodable image"), 0000))
	o := source.Opener{}
	items, err := o.Discover(t.Context(), root)
	must(t, err)
	if len(items) != 1 || items[0].Format != media.FormatFolder {
		t.Fatal(items)
	}
	res, err := o.FastScan(t.Context(), root, items[0].RelPath, items[0].Format)
	must(t, err)
	assertFastPages(t, res, "unreadable.png")
}

func TestRawDownloadVerifiesPublishedHashMode(t *testing.T) {
	dir, root := setup(t)
	data := tarFixture(t, ".tar.gz")
	const name = "book.tar.gz"
	must(t, os.WriteFile(filepath.Join(dir, name), data, 0600))
	idx, err := (source.Opener{}).FastScan(t.Context(), root, name, media.FormatTAR)
	must(t, err)
	file, err := source.OpenRawArchive(t.Context(), root, name, media.FormatTAR)
	must(t, err)
	defer file.Close()
	st, err := root.Stat(name)
	must(t, err)
	mtime := st.ModTime().UnixNano()
	legacy := sha256.Sum256(data)
	must(t, source.VerifyRevision(t.Context(), file, legacy[:], false, nil))
	must(t, source.VerifyRevision(t.Context(), file, idx.SourceSHA256[:], true, &mtime))
	for _, tc := range []struct {
		digest []byte
		fast   bool
		mtime  int64
	}{
		{idx.SourceSHA256[:], false, mtime}, {legacy[:], true, mtime}, {idx.SourceSHA256[:], true, mtime + 1},
	} {
		if err := source.VerifyRevision(t.Context(), file, tc.digest, tc.fast, &tc.mtime); !errors.Is(err, source.ErrSourceChanged) {
			t.Fatalf("wrong mode, digest or mtime accepted: %v", err)
		}
	}
}
