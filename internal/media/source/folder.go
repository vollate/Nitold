package source

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path"

	"nitold/internal/media"
)

type folder struct {
	pages
	fingerprint [32]byte
	root        *os.Root
}

func (f *folder) Close() error         { return f.root.Close() }
func (f *folder) Format() media.Format { return media.FormatFolder }

// Hash an unambiguous, ordered sequence: uint64 key length, UTF-8 key,
// uint64 byte length, raw 32-byte digest. Integers are big endian.
func (f *folder) SourceSHA256(ctx context.Context) (sum [32]byte, err error) {
	ps, err := f.ListPages(ctx)
	if err != nil {
		return sum, err
	}
	h := sha256.New()
	for _, p := range ps {
		binary.Write(h, binary.BigEndian, uint64(len(p.MemberKey)))
		io.WriteString(h, p.MemberKey)
		binary.Write(h, binary.BigEndian, uint64(p.SourceBytes))
		h.Write(p.ContentSHA256[:])
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func openFolder(ctx context.Context, root *os.Root, rel string) (_ *folder, err error) {
	mtimes := make(map[string]int64)
	r, err := OpenDirectory(root, rel)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	ms := []member{}
	err = readDir(ctx, r, ".", func(e os.DirEntry) error {
		name := e.Name()
		if !visible(name) || !imageName(name) || !e.Type().IsRegular() {
			return nil
		}
		st, err := r.Lstat(name)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		mtime := st.ModTime().UnixNano()
		mtimes[name] = mtime
		size := st.Size()
		ms = append(ms, member{key: name, size: size, open: func() (io.ReadCloser, error) {
			f, err := openRegular(r, name)
			if err != nil {
				return nil, err
			}
			now, err := f.Stat()
			if err != nil || now.Size() != size || now.ModTime().UnixNano() != mtime {
				f.Close()
				return nil, errors.New("folder member changed")
			}
			return f, nil
		}})
		if len(ms) > media.MaxArchivePages {
			return errors.New("too many folder pages")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	f := &folder{root: r}
	if err = f.init(ms); err != nil {
		return nil, err
	}
	h := sha256.New()
	io.WriteString(h, "qi-folder-v1:")
	for i, m := range f.sorted {
		f.sorted[i].index = i
		io.WriteString(h, m.key)
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(m.size)))
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(mtimes[m.key])))
	}
	copy(f.fingerprint[:], h.Sum(nil))
	return f, nil
}

// Readdir only returns names/types; all stat/open calls stay rooted, never
// DirEntry.Info on an unrooted path. Don't allocate an unbounded directory.
func readDir(ctx context.Context, r *os.Root, dir string, visit func(os.DirEntry) error) error {
	if dir != "." {
		pinned, err := OpenDirectory(r, dir)
		if err != nil {
			return err
		}
		defer pinned.Close()
		r = pinned
	}
	d, err := r.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		es, err := d.ReadDir(128)
		total += len(es)
		if total > media.MaxArchiveEntries {
			return errors.New("too many directory entries: " + path.Base(dir))
		}
		for _, e := range es {
			if err := visit(e); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
