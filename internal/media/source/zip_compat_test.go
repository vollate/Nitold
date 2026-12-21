package source_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nitold/internal/media"
	"nitold/internal/media/source"
)

func unicodeExtra(raw, name string) []byte {
	b := binary.LittleEndian.AppendUint16(nil, 0x7075)
	b = binary.LittleEndian.AppendUint16(b, uint16(5+len(name)))
	b = append(b, 1)
	b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE([]byte(raw)))
	return append(b, name...)
}

func TestZIPPageIdentity(t *testing.T) {
	t.Setenv("GODEBUG", "zipinsecurepath=0")
	sjis := "\x95\x5c" + `\1.JPE`
	gbk := "\xd6\xd0" + `\2.jfif`
	badCRC := unicodeExtra(sjis, "wrong.jpg")
	badCRC[5] ^= 1
	_, jpeg := images(t)
	for _, tc := range []struct {
		raw, key string
		extra    []byte
	}{
		{`././....\./chapter//.01.JPE`, "..../chapter/.01.JPE", nil},
		{`./Re:Welcome Sashachan\001.jpg`, "Re:Welcome Sashachan/001.jpg", nil},
		{"Vol:1/12:30.jpg", "Vol:1/12:30.jpg", nil},
		{"Re:Zero.jpg", "Re:Zero.jpg", nil},
		{"Vol:1/01.JPG. ", "Vol:1/01.JPG. ", nil},
		{"題名： 〜！？ ./第１話.../ 01 .jpg", "題名： 〜！？ ./第１話.../ 01 .jpg", nil},
		{"Re:" + sjis, "Re:%95%5C/1.JPE", nil},
		{gbk, "Re:中/2.jfif", unicodeExtra(gbk, "Re:中/2.jfif")},
		{".../.01.jpg", ".../.01.jpg", nil},
		{sjis, "%95%5C/1.JPE", nil}, {gbk, "%D6%D0/2.jfif", nil},
		{sjis, "表/1.JPE", unicodeExtra(sjis, "表/1.JPE")}, {gbk, "中/2.jfif", unicodeExtra(gbk, "中/2.jfif")},
		{"\xff.jpg", "%FF.jpg", nil}, {`dir\` + "\xff\\" + `p.jpg`, "dir/%FF%5Cp.jpg", nil},
		{sjis, "%95%5C/1.JPE", badCRC}, {"\xb1/1.jfif", "ｱ/1.jfif", nil},
	} {
		t.Run(tc.key, func(t *testing.T) {
			dir, r := setup(t)
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			// DOS directory attribute and Unix links/special files never become pages.
			for _, attrs := range []uint32{0x10, 0x40, 0x400, 0x08, 0120777 << 16} {
				_, err := z.CreateHeader(&zip.FileHeader{Name: "skip.jpg", CreatorVersion: 11 << 8, ExternalAttrs: attrs})
				must(t, err)
			}
			for _, mode := range []fs.FileMode{fs.ModeSymlink, fs.ModeNamedPipe, fs.ModeDevice} {
				h := zip.FileHeader{Name: "skip.jpg"}
				h.SetMode(mode | 0600)
				_, err := z.CreateHeader(&h)
				must(t, err)
			}
			// A read-only NTFS archive member is still an ordinary file.
			w, err := z.CreateHeader(&zip.FileHeader{Name: tc.raw, Extra: tc.extra, CreatorVersion: 11 << 8, ExternalAttrs: 0x21})
			must(t, err)
			_, err = w.Write(jpeg)
			must(t, err)
			must(t, z.Close())
			must(t, os.WriteFile(filepath.Join(dir, "book.cbz"), b.Bytes(), 0400))
			ctx := t.Context()
			o := source.Opener{}
			idx, err := o.FastScan(ctx, r, "book.cbz", media.FormatZIP)
			must(t, err)
			if len(idx.Pages) != 1 || idx.Pages[0].MemberKey != tc.key || idx.Pages[0].MediaType != "image/jpeg" || idx.Pages[0].MemberIndex != 8 {
				t.Fatal(idx.Pages)
			}
			s, err := source.OpenPublished(ctx, o, r, "book.cbz", idx.Format)
			must(t, err)
			defer s.Close()
			pages, err := s.ListPages(ctx)
			must(t, err)
			if len(pages) != 1 || pages[0].MemberKey != tc.key || pages[0].Width != 11 {
				t.Fatal(pages)
			}
			f, mime, _, err := s.OpenPage(ctx, tc.key)
			must(t, err)
			defer f.Close()
			data, err := io.ReadAll(f)
			must(t, err)
			if mime != "image/jpeg" || !bytes.Equal(data, jpeg) {
				t.Fatal("wrong original page")
			}
		})
	}
}

func TestZIPRejectedKeys(t *testing.T) {
	t.Setenv("GODEBUG", "zipinsecurepath=0")
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{"/page.jpg", `\\host\page.jpg`, `C:\page.jpg`, `./C:page.jpg`, `dir\..\page.jpg`, "../page.jpg", "x\x00.jpg", "._x.jpg", ".DS_Store/1.jpg", "__MACOSX/x.jpg", ".git/1.jpg", ".//win.jpg"}, "invalid/hidden path=12"},
		{[]string{`C:/page.jpg`, `C:page.jpg`, `././z:page.jpg`, `.\b:\page.jpg`, `\host\page.jpg`, `//host/page.jpg`, `x:/foo/01.jpg`}, "invalid/hidden path=7"},
		{[]string{"CON.jpg", "PRN/01.jpg", "sub/aux .jpg", "nul:stream.jpg", "com1.jpg", "LPT².jpg", "conin$.jpg", "sub/CONOUT$.jpg"}, "invalid/hidden path=8"},
		{[]string{"./a\\1.jpg", "a//1.jpg"}, "duplicate page"},
		{[]string{"\xff.jpg", "%FF.jpg"}, "duplicate page"},
		{[]string{"dir\xff\\..\\x.jpg"}, "invalid/hidden path=1"},
		{[]string{"nested.avif"}, `unsupported file "nested.avif" (ext ".avif")`},
	} {
		dir, r := setup(t)
		must(t, os.WriteFile(filepath.Join(dir, "book.zip"), zipFixture(t, tc.names...), 0400))
		_, err := (source.Opener{}).FastScan(t.Context(), r, "book.zip", media.FormatZIP)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ raw, alias string }{{"../bad.jpg", "valid.jpg"}, {"valid.jpg", "../bad.jpg"}, {"./C:bad.jpg", "Re:Zero.jpg"}, {"Re:Zero.jpg", "C:bad.jpg"}} {
		dir, r := setup(t)
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		_, err := z.CreateHeader(&zip.FileHeader{Name: tc.raw, Extra: unicodeExtra(tc.raw, tc.alias)})
		must(t, err)
		must(t, z.Close())
		must(t, os.WriteFile(filepath.Join(dir, "book.zip"), b.Bytes(), 0400))
		_, err = (source.Opener{}).FastScan(t.Context(), r, "book.zip", media.FormatZIP)
		if err == nil || !strings.Contains(err.Error(), "invalid/hidden path=1") {
			t.Fatal(err)
		}
	}
}

func TestZIPInvalidPathDiagnostic(t *testing.T) {
	dir, root := setup(t)
	name := "private/prefix/.hidden/01\n\x00\xff" + strings.Repeat("長", 200) + "secret.jpg"
	must(t, os.WriteFile(filepath.Join(dir, "book.zip"), zipFixture(t, "empty/", name, "../other.jpg", "note.txt"), 0400))
	_, err := (source.Opener{}).FastScan(t.Context(), root, "book.zip", media.FormatZIP)
	if err == nil {
		t.Fatal("accepted invalid paths")
	}
	msg := err.Error()
	for _, want := range []string{"invalid/hidden path=2", "non-regular example:", `unsupported file "note.txt"`, `invalid/hidden path example: "…/.hidden/01\n\x00\xff`} {
		if !strings.Contains(msg, want) {
			t.Fatal(msg)
		}
	}
	for _, hidden := range []string{"private", "secret", "other.jpg", "\n", "\x00", strings.Repeat("長", 97)} {
		if strings.Contains(msg, hidden) {
			t.Fatal(msg)
		}
	}
}

func TestZIPUnreadablePages(t *testing.T) {
	for _, tc := range []struct {
		flags, method uint16
		want          string
	}{{1, 0, "encrypted ZIP page"}, {0, 9, "unsupported ZIP compression method 9"}, {0, 0, "unsupported image signature (BMP)"}} {
		dir, r := setup(t)
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		data := []byte("BMexample")
		name := "page.jpe"
		w, err := z.CreateRaw(&zip.FileHeader{Name: name, Flags: tc.flags, Method: tc.method, CRC32: crc32.ChecksumIEEE(data), CompressedSize64: uint64(len(data)), UncompressedSize64: uint64(len(data))})
		must(t, err)
		_, err = w.Write(data)
		must(t, err)
		must(t, z.Close())
		must(t, os.WriteFile(filepath.Join(dir, "book.zip"), b.Bytes(), 0400))
		o := source.Opener{}
		_, err = o.FastScan(t.Context(), r, "book.zip", media.FormatZIP)
		if tc.flags == 0 && tc.method == 0 {
			must(t, err)
			s, errOpen := o.Open(r, "book.zip", media.FormatZIP)
			must(t, errOpen)
			_, err = s.ListPages(t.Context())
			s.Close()
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), name) {
			t.Fatal(err)
		}
	}
}
