package source_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nitold/internal/media"
	"nitold/internal/media/render"
	"nitold/internal/media/source"
)

func zipFixture(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	p, _ := images(t)
	for _, name := range names {
		w, err := z.Create(name)
		must(t, err)
		if !strings.HasSuffix(name, "/") {
			_, err = w.Write(p)
			must(t, err)
		}
	}
	must(t, z.Close())
	return b.Bytes()
}

func TestZIPFilteredManifest(t *testing.T) {
	dir, root := setup(t)
	ctx := t.Context()
	o := source.Opener{}
	names := []string{"empty/", ".hidden/1.png", "__MACOSX/2.jpg", "../3.png", ".\xff.jpg", "a.avif", "readme.txt"}
	path := filepath.Join(dir, "book.zip")
	must(t, os.WriteFile(path, zipFixture(t, names...), 0600))
	const want = "no indexable image pages (non-regular=1, invalid/hidden path=4, unsupported extension=2)"
	_, err := o.FastScan(ctx, root, "book.zip", media.FormatZIP)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatal(err)
	}
	if s, err := o.Open(root, "book.zip", media.FormatZIP); err == nil {
		s.Close()
		t.Fatal("opened filtered archive")
	} else if !strings.Contains(err.Error(), want) {
		t.Fatal(err)
	}
	must(t, os.WriteFile(path, zipFixture(t, append(names, "章节/首页.PNG")...), 0600))
	res, err := o.FastScan(ctx, root, "book.zip", media.FormatZIP)
	must(t, err)
	assertFastPages(t, res, "章节/首页.PNG")
}

func TestContainerDispatch(t *testing.T) {
	ctx := t.Context()
	o := source.Opener{}
	png, _ := images(t)
	solid := func(ext string) []byte { b, err := os.ReadFile("testdata/solid" + ext); must(t, err); return b }
	z := zipFixture(t, "page2.png")
	for _, tc := range []struct {
		name, ext string
		data      []byte
		actual    media.Format
	}{
		{"comic.rar", ".zip", z, media.FormatZIP},
		{"comic.zip", ".tar", tarFixture(t, ".tar"), media.FormatTAR},
		{"comic.zip", ".tar.gz", tarFixture(t, ".tar.gz"), media.FormatTAR},
		{"comic.tar.gz", ".tar.zst", tarFixture(t, ".tar.zst"), media.FormatTAR},
		{"comic.zip", ".7z", solid(".7z"), media.FormatSevenZip},
		{"comic.zip", ".rar", solid(".rar"), media.FormatRAR},
		{"prefixed.cbz", ".cbz", append([]byte("preamble"), z...), media.FormatZIP},
		{"prefixed.rar", ".zip", append([]byte("preamble"), z...), media.FormatZIP},
	} {
		t.Run(tc.name+tc.ext, func(t *testing.T) {
			dir, root := setup(t)
			must(t, os.WriteFile(filepath.Join(dir, tc.name), tc.data, 0400))
			items, err := o.Discover(ctx, root)
			must(t, err)
			if len(items) != 1 {
				t.Fatal(items)
			}
			idx, err := o.FastScan(ctx, root, tc.name, items[0].Format)
			must(t, err)
			wantPages := 2
			if idx.Format == media.FormatZIP {
				wantPages = 1
			}
			if idx.Format != tc.actual || len(idx.Pages) != wantPages {
				t.Fatal(idx)
			}
			s, err := source.OpenPublished(ctx, o, root, tc.name, idx.Format)
			must(t, err)
			defer s.Close()
			mtime := items[0].ModTimeUnixNS
			must(t, source.VerifyRevision(ctx, s, idx.SourceSHA256[:], true, &mtime))
			p := idx.Pages[0]
			member := source.Member{Key: p.MemberKey, MIME: p.MediaType, Size: p.SourceBytes}
			b, mt, err := member.Read(ctx, s, true)
			must(t, err)
			if p.MemberKey != "page2.png" || int64(len(b)) != p.SourceBytes || mt != "image/png" || (tc.actual != media.FormatSevenZip && tc.actual != media.FormatRAR && !bytes.Equal(b, png)) {
				t.Fatal("wrong original")
			}
			out, w, h, _, err := (render.PureGo{}).Render(ctx, b, mt, media.RenderSpec{Preset: media.PresetThumb, Format: "jpeg"})
			must(t, err)
			if len(out) == 0 || w != 11 || h != 17 {
				t.Fatal("wrong derivative")
			}
			dims, err := o.ProbeDimensions(ctx, root, tc.name, idx.Format, idx.Pages)
			must(t, err)
			if (len(dims) > 0) != (idx.Format == media.FormatZIP || tc.ext == ".tar") {
				t.Fatal(dims)
			}
			raw, err := source.OpenRawArchive(ctx, root, tc.name, idx.Format)
			must(t, err)
			defer raw.Close()
			r, n, ext, err := raw.OpenRaw(ctx)
			must(t, err)
			defer r.Close()
			data, err := io.ReadAll(r)
			must(t, err)
			if n != int64(len(tc.data)) || ext != tc.ext || !bytes.Equal(tc.data, data) {
				t.Fatal("wrong raw download", ext)
			}
			if items[0].Format != idx.Format {
				if wrong, err := source.OpenPublished(ctx, o, root, tc.name, items[0].Format); err == nil {
					wrong.Close()
					t.Fatal("silently replaced published format")
				} else if !errors.Is(err, source.ErrSourceChanged) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTARMemberNameIsNotContainerMagic(t *testing.T) {
	dir, root := setup(t)
	var b bytes.Buffer
	z := tar.NewWriter(&b)
	must(t, z.WriteHeader(&tar.Header{Name: "%PDF-cover.png", Size: 1, Mode: 0600}))
	_, err := z.Write([]byte{0})
	must(t, err)
	must(t, z.Close())
	must(t, os.WriteFile(filepath.Join(dir, "book.zip"), b.Bytes(), 0600))
	r, err := (source.Opener{}).FastScan(t.Context(), root, "book.zip", media.FormatZIP)
	must(t, err)
	if r.Format != media.FormatTAR || len(r.Pages) != 1 {
		t.Fatal(r)
	}
}

func TestContainerCorruption(t *testing.T) {
	var gz bytes.Buffer
	g := gzip.NewWriter(&gz)
	_, err := g.Write(make([]byte, 512))
	must(t, err)
	must(t, g.Close())
	for _, tc := range []struct {
		name     string
		data     []byte
		declared media.Format
		selected string
	}{
		{"broken.rar", []byte("PK\x03\x04truncated"), media.FormatRAR, ".zip"},
		{"broken.zip", []byte("Rar!\x1a\x07\x01\x00truncated"), media.FormatZIP, ".rar"},
		{"broken.zip", []byte("7z\xbc\xaf\x27\x1ctruncated"), media.FormatZIP, ".7z"},
		{"broken.zip", []byte("not a zip"), media.FormatZIP, ".zip"},
		{"broken.zip", gz.Bytes(), media.FormatZIP, ".zip"}, // gzip alone does not identify TAR.
		{"broken.rar", []byte("no signature"), media.FormatRAR, ".rar"},
	} {
		dir, r := setup(t)
		must(t, os.WriteFile(filepath.Join(dir, tc.name), tc.data, 0600))
		o := source.Opener{}
		check := func(err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), "selected "+tc.selected) || !strings.Contains(err.Error(), tc.name) {
				t.Fatal(err)
			}
		}
		_, err := o.FastScan(t.Context(), r, tc.name, tc.declared)
		check(err)
		s, err := o.Open(r, tc.name, tc.declared)
		if s != nil {
			s.Close()
		}
		check(err)
	}
}

func TestProbesStayUnderLibraryRoot(t *testing.T) {
	dir, root := setup(t)
	outside := filepath.Join(t.TempDir(), "book.zip")
	must(t, os.WriteFile(outside, zipFixture(t, "page.png"), 0400))
	const rel = "book.rar"
	must(t, os.Symlink(outside, filepath.Join(dir, rel)))
	o := source.Opener{}
	if _, err := o.FastScan(t.Context(), root, rel, media.FormatRAR); err == nil {
		t.Fatal("fast probe escaped root")
	}
	if s, err := source.OpenPublished(t.Context(), o, root, rel, media.FormatZIP); err == nil {
		s.Close()
		t.Fatal("page probe escaped root")
	}
	if s, err := source.OpenRawArchive(t.Context(), root, rel, media.FormatZIP); err == nil {
		s.Close()
		t.Fatal("download probe escaped root")
	}
}

func TestSourceRejectsInRootSymlinks(t *testing.T) {
	dir, root := setup(t)
	must(t, os.Mkdir(filepath.Join(dir, "actual"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "actual/book.cbz"), zipFixture(t, "page.png"), 0400))
	must(t, os.Symlink("actual", filepath.Join(dir, "alias")))
	must(t, os.Symlink("actual/book.cbz", filepath.Join(dir, "link.cbz")))
	for _, name := range []string{"link.cbz", "alias/book.cbz"} {
		if _, err := (source.Opener{}).FastScan(t.Context(), root, name, media.FormatZIP); err == nil {
			t.Fatalf("indexed through %q", name)
		}
		if f, err := source.OpenRawArchive(t.Context(), root, name, media.FormatZIP); err == nil {
			f.Close()
			t.Fatalf("opened through %q", name)
		}
	}
}

func TestLargeFolderPageIsStreamOnly(t *testing.T) {
	if media.MaxSourcePageBytes != 256<<20 || media.MaxPageBytes != 64<<20 {
		t.Fatal("unexpected stream or render limit")
	}
	dir, root := setup(t)
	ctx := t.Context()
	o := source.Opener{}
	p, _ := images(t)
	name := "1 (3).png"
	path := filepath.Join(dir, name)
	must(t, os.WriteFile(path, p, 0600))
	for _, size := range []int64{156_919_198, media.MaxSourcePageBytes} {
		must(t, os.Truncate(path, size))
		res, err := o.FastScan(ctx, root, ".", media.FormatFolder)
		must(t, err)
		if len(res.Pages) != 1 || res.Pages[0].SourceBytes != size {
			t.Fatal(res.Pages)
		}
	}
	s, err := o.Open(root, ".", media.FormatFolder)
	must(t, err)
	defer s.Close()
	m := source.Member{Key: name, MIME: "image/png", Size: media.MaxSourcePageBytes}
	r, _, n, err := m.Open(ctx, s, true)
	must(t, err)
	got, err := io.Copy(io.Discard, r)
	must(t, err)
	must(t, r.Close())
	if got != n || n != m.Size {
		t.Fatal(got, n)
	}
	for _, size := range []int64{n, -1} {
		m.Size = size
		if _, _, err := m.Read(ctx, s, true); !errors.Is(err, media.ErrRenderPageTooLarge) {
			t.Fatal(err)
		}
	}
}
