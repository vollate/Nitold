package source_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nitold/internal/media"
	"nitold/internal/media/source"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func images(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var p, j bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 11, 17))
	must(t, png.Encode(&p, im))
	must(t, jpeg.Encode(&j, im, nil))
	return p.Bytes(), j.Bytes()
}

func setup(t *testing.T) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	r, err := os.OpenRoot(dir)
	must(t, err)
	t.Cleanup(func() { r.Close() })
	return dir, r
}

func TestZIPAndFolder(t *testing.T) {
	dir, r := setup(t)
	p, j := images(t)
	must(t, os.Mkdir(filepath.Join(dir, "comic"), 0700))
	var arc bytes.Buffer
	z := zip.NewWriter(&arc)
	files := []struct {
		name string
		data []byte
	}{{"page10.jpeg", j}, {"page2.png", p}, {".hidden.png", p}, {"readme.txt", p}, {"fake.jpg", []byte("not an image")}, {"__MACOSX/._extra.png", p}}
	for _, f := range files {
		w, err := z.Create(f.name)
		must(t, err)
		_, err = w.Write(f.data)
		must(t, err)
		name := filepath.Join(dir, "comic", f.name)
		must(t, os.MkdirAll(filepath.Dir(name), 0700))
		must(t, os.WriteFile(name, f.data, 0600))
	}
	must(t, z.Close())
	must(t, os.WriteFile(filepath.Join(dir, "book.CBZ"), arc.Bytes(), 0600))
	ctx := context.Background()
	o := source.Opener{}
	items, err := o.Discover(ctx, r)
	must(t, err)
	if len(items) != 2 || items[0].Title != "book" || items[1].Title != "comic" {
		t.Fatalf("discover: %+v", items)
	}
	for _, item := range items {
		t.Run(item.RelPath, func(t *testing.T) {
			s, err := o.Open(r, item.RelPath, item.Format)
			must(t, err)
			defer s.Close()
			ps, err := s.ListPages(ctx)
			must(t, err)
			if len(ps) != 2 || ps[0].MemberKey != "page2.png" || ps[1].MemberKey != "page10.jpeg" || s.Format() != item.Format {
				t.Fatalf("pages: %+v", ps)
			}
			for i, info := range ps {
				want, mime := p, "image/png"
				if i == 1 {
					want, mime = j, "image/jpeg"
				}
				if info.PageNo != i+1 || info.Width != 11 || info.Height != 17 || info.MediaType != mime || info.ContentSHA256 != sha256.Sum256(want) || info.SourceBytes != int64(len(want)) {
					t.Errorf("bad info: %+v", info)
				}
				if item.Format == media.FormatZIP && info.MemberIndex != 1-i {
					t.Fatalf("lost archive index: %d", info.MemberIndex)
				}
				rc, mt, n, err := s.OpenPage(ctx, info.MemberKey)
				must(t, err)
				got, err := io.ReadAll(rc)
				must(t, err)
				must(t, rc.Close())
				if mt != mime || n != info.SourceBytes || !bytes.Equal(got, want) {
					t.Fatal("page mismatch")
				}
			}
			h, err := s.SourceSHA256(ctx)
			must(t, err)
			if item.Format == media.FormatZIP {
				raw, n, ext, err := s.(media.RawFileSource).OpenRaw(ctx)
				must(t, err)
				data, err := io.ReadAll(raw)
				must(t, err)
				must(t, raw.Close())
				if n != int64(arc.Len()) || ext != ".cbz" || !bytes.Equal(data, arc.Bytes()) {
					t.Fatal("incorrect ZIP raw stream")
				}
				if h != sha256.Sum256(arc.Bytes()) {
					t.Fatal("not whole-file digest")
				}
			} else {
				again, err := s.SourceSHA256(ctx)
				must(t, err)
				if again != h {
					t.Fatal("unstable manifest")
				}
				must(t, os.Rename(filepath.Join(dir, "comic/page2.png"), filepath.Join(dir, "comic/new.png")))
				other, err := o.Open(r, item.RelPath, item.Format)
				must(t, err)
				defer other.Close()
				changed, err := other.SourceSHA256(ctx)
				must(t, err)
				if changed == h {
					t.Fatal("rename not reflected in folder digest")
				}
			}
		})
	}
}

func TestRootConfinement(t *testing.T) {
	dir, r := setup(t)
	outside := t.TempDir()
	p, _ := images(t)
	secret := filepath.Join(outside, "page.png")
	must(t, os.WriteFile(secret, p, 0600))
	page := filepath.Join(dir, "page.png")
	must(t, os.WriteFile(page, p, 0600))
	o := source.Opener{}
	s, err := o.Open(r, ".", media.FormatFolder)
	must(t, err)
	defer s.Close()
	must(t, os.Remove(page))
	rel, err := filepath.Rel(dir, secret)
	must(t, err)
	must(t, os.Symlink(rel, page))
	if f, _, _, err := s.OpenPage(context.Background(), "page.png"); err == nil {
		f.Close()
		t.Fatal("followed escaping symlink substituted after listing")
	}
	must(t, os.Symlink(outside, filepath.Join(dir, "alias")))
	for _, bad := range []string{"alias", "../", "/"} {
		if s, err := o.Open(r, bad, media.FormatFolder); err == nil {
			s.Close()
			t.Errorf("opened %q", bad)
		}
	}
}

func TestNaturalLess(t *testing.T) {
	names := []string{"Page20.jpg", "PAGE3.jpg", "page2.jpg", "Page2.jpg", "page002.jpg", "Page20000000000000000000000000.jpg"}
	slices.SortFunc(names, func(a, b string) int {
		if source.NaturalLess(a, b) {
			return -1
		}
		if source.NaturalLess(b, a) {
			return 1
		}
		return 0
	})
	if !slices.Equal(names, []string{"Page2.jpg", "page002.jpg", "page2.jpg", "PAGE3.jpg", "Page20.jpg", "Page20000000000000000000000000.jpg"}) {
		t.Fatal(names)
	}
}

func TestOversizedFolderPage(t *testing.T) {
	dir, r := setup(t)
	f, err := os.Create(filepath.Join(dir, "page.png"))
	must(t, err)
	must(t, f.Truncate(media.MaxSourcePageBytes+1))
	must(t, f.Close())
	if s, err := (source.Opener{}).Open(r, ".", media.FormatFolder); err == nil {
		s.Close()
		t.Fatal("oversized sparse page accepted")
	}
}

func TestZIPBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, ext, want string
		count           int
		size            uint64
	}{
		{"pages", ".png", "too many pages", media.MaxArchivePages + 1, 0},
		{"entries", ".txt", "too many ZIP", media.MaxArchiveEntries + 1, 0},
		{"size", ".png", "exceeds size limit", 1, media.MaxSourcePageBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, root := setup(t)
			name, declared := "test.cbz", media.FormatZIP
			if tc.name == "size" {
				name, declared = "disguised.cbr", media.FormatRAR
			}
			f, err := os.Create(filepath.Join(dir, name))
			must(t, err)
			z := zip.NewWriter(f)
			for i := range tc.count {
				_, err = z.CreateRaw(&zip.FileHeader{Name: strconv.Itoa(i) + tc.ext, Method: zip.Store, UncompressedSize64: tc.size})
				must(t, err)
			}
			must(t, z.Close())
			must(t, f.Close())
			s, err := (source.Opener{}).Open(root, name, declared)
			if err == nil {
				s.Close()
				t.Fatal("over-budget archive accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected budget rejection; got %v", err)
			}
			if _, err = (source.Opener{}).FastScan(t.Context(), root, name, declared); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("fast ZIP did not reject %s: %v", tc.name, err)
			}
		})
	}
}
