package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"nitold/internal/catalog"
	"nitold/internal/media/render"
	"nitold/internal/media/source"
	"nitold/internal/plugins/builtin"
)

func TestOriginalCoverHash(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	t.Run("library root", func(t *testing.T) { testOriginalCoverHash(t, "") })
	t.Run("subdirectory", func(t *testing.T) { testOriginalCoverHash(t, "test") })
}

func testOriginalCoverHash(t *testing.T, libraryPath string) {
	ctx := t.Context()
	s, admin := loginService(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	s.settings.LibraryRoot = root
	s.Sources = source.Opener{}
	must(os.MkdirAll(filepath.Join(root, libraryPath), 0700))
	var data, cover bytes.Buffer
	z := zip.NewWriter(&data)
	for _, n := range []int{1, 2} {
		cover.Reset()
		must(png.Encode(&cover, image.NewGray(image.Rect(0, 0, n, n))))
		w, err := z.Create(fmt.Sprintf("%d.png", n))
		must(err)
		_, err = w.Write(cover.Bytes())
		must(err)
	}
	must(z.Close())
	must(os.WriteFile(filepath.Join(root, libraryPath, "book.zip"), data.Bytes(), 0600))
	var lib, archive uuid.UUID
	must(s.pool.QueryRow(ctx, `insert into qi.libraries(name,root_path) values('test',$1) returning id`, libraryPath).Scan(&lib))
	_, err := catalog.NewScanner(s.pool, s.Sources, root).ScanLibrary(ctx, lib)
	must(err)
	must(s.pool.QueryRow(ctx, `update qi.archives set cover_page_no=2 where library_id=$1 returning id`, lib).Scan(&archive))
	pkg, err := builtin.Read("neo-ehentai")
	must(err)
	// No external requests. Even without a renderer the original digest is available.
	script := fmt.Sprintf(`export default async function ({config}) {
		let hash;
		try { hash = await nitold.archive.readCoverSha1() } catch {}
		if (config.thumbOnly) {
			if (hash || !(await nitold.archive.readCoverThumb()).bytes.length) throw Error();
		} else if (hash !== '%x') throw Error();
		return {};
	}`, sha1.Sum(cover.Bytes()))
	installed, err := s.Install(ctx, admin, pkg.Manifest, script)
	must(err)
	for _, thumbOnly := range []bool{false, true} {
		grant := "coverSha1"
		var scope *uuid.UUID
		if thumbOnly {
			scope = &lib
			grant = "coverThumb"
			s.Renderer = render.PureGo{}
		}
		cfg, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, installed), LibraryID: scope, Name: grant, Enabled: true,
			Config: Document(fmt.Sprintf(`{"thumbOnly":%t}`, thumbOnly)), Grants: Document(fmt.Sprintf(`{"archive.read":["%s"]}`, grant))})
		must(err)
		out, err := s.RunArchive(ctx, admin, RunInput{ConfigID: docID(t, cfg), ArchiveID: archive})
		if err != nil || !strings.Contains(string(out), "succeeded") {
			t.Fatalf("%s: %v", grant, err)
		}
	}
}
