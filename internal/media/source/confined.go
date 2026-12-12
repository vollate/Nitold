package source

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// OpenDirectory pins each component. os.Root prevents escaping its root, but
// intentionally follows in-root links (which can point into a sibling library).
func OpenDirectory(base *os.Root, rel string) (*os.Root, error) {
	rel = filepath.ToSlash(rel)
	if !fs.ValidPath(rel) || !filepath.IsLocal(rel) {
		return nil, fs.ErrInvalid
	}
	if rel == "." {
		return base.OpenRoot(".")
	}
	parent := base
	for part := range strings.SplitSeq(rel, "/") {
		st, err := parent.Lstat(part)
		if err == nil && !st.IsDir() {
			err = fs.ErrInvalid
		}
		var next *os.Root
		if err == nil {
			next, err = parent.OpenRoot(part)
		}
		if parent != base {
			parent.Close()
		}
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(st, opened) {
			next.Close()
			return nil, ErrSourceChanged
		}
		parent = next
	}
	return parent, nil
}
