package source

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"nitold/internal/media"
	"nitold/internal/media/scratch"
)

// Opener owns no resources. Each Open pins one archive or directory until Close.
type Opener struct {
	Scratch       *scratch.Store
	PopplerBinDir string
}

// NewOpener uses shared extraction scratch and resolves Poppler in popplerDir
// (or PATH if empty). Neither setting is required for the zero-value opener.
func NewOpener(store *scratch.Store, popplerDir string) Opener {
	return Opener{Scratch: store, PopplerBinDir: popplerDir}
}

func extension(name string) string {
	name = strings.ToLower(name)
	for _, ext := range []string{".tar.gz", ".tar.zst"} {
		if strings.HasSuffix(name, ext) {
			return ext
		}
	}
	if path.Ext(name) == ".cbt" {
		return ".tar"
	} // comic-book TAR alias (same suffix length)
	return path.Ext(name)
}
func archiveFormat(ext string) media.Format {
	switch ext {
	case ".zip", ".cbz":
		return media.FormatZIP
	case ".rar", ".cbr":
		return media.FormatRAR
	case ".7z", ".cb7":
		return media.FormatSevenZip
	case ".tar", ".tar.gz", ".tgz", ".tar.zst", ".tzst":
		return media.FormatTAR
	case ".pdf":
		return media.FormatPDF
	}
	return ""
}

var _ media.SourceOpener = Opener{}

func (o Opener) Open(root *os.Root, rel string, format media.Format) (media.MediaSource, error) {
	return o.OpenContext(context.Background(), root, rel, format)
}

type openMode int

const (
	scanMode openMode = iota
	publishedMode
	probeMode // Published, random-access formats only; never materialize scratch.
)

// OpenContext allows a scan to cancel hashing, extraction and decoder startup.
func (o Opener) OpenContext(ctx context.Context, root *os.Root, rel string, format media.Format) (media.MediaSource, error) {
	return o.open(ctx, root, rel, format, scanMode)
}

// OpenPublished never substitutes a different format for an immutable revision.
func OpenPublished(ctx context.Context, opener media.SourceOpener, root *os.Root, rel string, format media.Format) (media.MediaSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch o := opener.(type) {
	case Opener:
		return o.open(ctx, root, rel, format, publishedMode)
	case *Opener:
		return o.open(ctx, root, rel, format, publishedMode)
	}
	s, err := opener.Open(root, rel, format)
	if err == nil && s.Format() != format {
		s.Close()
		return nil, ErrSourceChanged
	}
	return s, err
}

func (o Opener) open(ctx context.Context, root *os.Root, rel string, format media.Format, mode openMode) (media.MediaSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !(rel == "." && format == media.FormatFolder) && !visible(rel) {
		return nil, errors.New("invalid source path")
	}
	switch {
	case fileFormat(format):
		if !IsArchive(rel) {
			return nil, media.ErrUnsupportedFormat
		}
		f, err := openDetected(ctx, root, rel)
		if err != nil {
			return nil, err
		}
		if mode != scanMode && f.format != format {
			f.Close()
			return nil, containerError(rel, f.ext, ErrSourceChanged)
		}
		if mode == probeMode && f.format != media.FormatZIP && f.ext != ".tar" {
			f.Close()
			return nil, nil
		}
		if f.format == media.FormatZIP {
			z := &zipSource{fileSource: f}
			if err = z.indexZIP(ctx, f.file, f.size); err != nil {
				f.Close()
				return nil, containerError(rel, f.ext, err)
			}
			return z, nil
		}
		s, err := o.openArchive(ctx, f)
		if err != nil {
			return nil, containerError(rel, f.ext, err)
		}
		return s, nil
	case format == media.FormatFolder:
		f, err := openFolder(ctx, root, rel)
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	return nil, media.ErrUnsupportedFormat
}

func openRegular(root *os.Root, rel string) (*os.File, error) {
	if !filepath.IsLocal(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel {
		return nil, errors.New("invalid source path")
	}
	if dir := path.Dir(rel); dir != "." {
		parent, err := OpenDirectory(root, dir)
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		root, rel = parent, path.Base(rel)
	}
	st, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	s, err := f.Stat()
	if err != nil || !os.SameFile(st, s) {
		f.Close()
		return nil, errors.New("not a regular file")
	}
	return f, nil
}

func fileFormat(format media.Format) bool {
	switch format {
	case media.FormatZIP, media.FormatRAR, media.FormatSevenZip, media.FormatTAR, media.FormatPDF:
		return true
	}
	return false
}

func IsArchive(name string) bool { return archiveFormat(extension(name)) != "" }
func IsImage(name string) bool   { return imageName(name) }

func fileItem(rel string, st os.FileInfo) media.DiscoveredItem {
	name := path.Base(rel)
	ext := extension(name)
	return media.DiscoveredItem{RelPath: rel, Title: name[:len(name)-len(ext)], Format: archiveFormat(ext), SizeBytes: st.Size(), ModTimeUnixNS: st.ModTime().UnixNano()}
}

// DiscoverPath inspects only the given archive or the immediate images of a folder.
func DiscoverPath(ctx context.Context, root *os.Root, rel string) (media.DiscoveredItem, bool, error) {
	if rel != "." && !visible(rel) {
		return media.DiscoveredItem{}, false, nil
	}
	st, err := root.Lstat(rel)
	if err != nil {
		return media.DiscoveredItem{}, false, err
	}
	if st.IsDir() {
		var item media.DiscoveredItem
		err := discoverDir(ctx, root, rel, nil, func(v media.DiscoveredItem) { item = v })
		return item, item.Format != "", err
	}
	if st.Mode().IsRegular() && IsArchive(rel) {
		return fileItem(rel, st), true, nil
	}
	return media.DiscoveredItem{}, false, nil
}

func (Opener) Discover(ctx context.Context, root *os.Root) ([]media.DiscoveredItem, error) {
	var out []media.DiscoveredItem
	dirs := []string{"."}
	for len(dirs) > 0 {
		dir := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		if err := discoverDir(ctx, root, dir, func(rel string) { dirs = append(dirs, rel) }, func(i media.DiscoveredItem) { out = append(out, i) }); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return NaturalLess(out[i].RelPath, out[j].RelPath) })
	return out, nil
}

func discoverDir(ctx context.Context, root *os.Root, dir string, subdir func(string), add func(media.DiscoveredItem)) error {
	title := path.Base(dir)
	if dir == "." {
		title = filepath.Base(root.Name())
	}
	item := media.DiscoveredItem{RelPath: dir, Title: title, Format: media.FormatFolder}
	images := 0
	err := readDir(ctx, root, dir, func(e os.DirEntry) error {
		name := e.Name()
		if !visible(name) {
			return nil
		}
		rel := path.Join(dir, name)
		if len(rel) > 4096 {
			return nil
		}
		if e.IsDir() {
			if subdir != nil {
				subdir(rel)
			}
			return nil
		}
		archive := IsArchive(name)
		if !e.Type().IsRegular() || archive && subdir == nil || !archive && !imageName(name) {
			return nil
		}
		st, err := root.Lstat(rel)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		if archive {
			add(fileItem(rel, st))
		} else {
			images++
			item.SizeBytes += st.Size()
			if mtime := st.ModTime().UnixNano(); images == 1 || item.ModTimeUnixNS < mtime {
				item.ModTimeUnixNS = mtime
			}
		}
		return nil
	})
	if err == nil && images > 0 {
		add(item)
	}
	return err
}
