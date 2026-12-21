// Package scratch stores immutable, content-addressed sets of extracted pages.
// A store directory is private to one process; many sources may share a Store.
package scratch

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"nitold/internal/media"
)

type Store struct {
	dir     string
	quota   int64
	fills   singleflight.Group
	mu      sync.Mutex
	used    int64 // published and reserved staging bytes
	entries map[string]*record
}
type record struct {
	size  int64
	used  time.Time
	refs  int
	files []File
}

// File preserves the original source name and ordinal, neither used as a filesystem path.
type File struct {
	Name  string
	Index int
	Size  int64
}

// NewStore recovers completed extractions and removes abandoned staging directories.
// A zero quota selects the default of 8 GiB.
func NewStore(dir string, quota int64) (*Store, error) {
	if quota == 0 {
		quota = 8 << 30
	}
	if quota < 0 || dir == "" {
		return nil, errors.New("invalid scratch configuration")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || !privateOwner(st) {
		return nil, errors.New("unsafe scratch directory")
	}
	s := &Store{dir: dir, quota: quota, entries: map[string]*record{}}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() && strings.HasPrefix(e.Name(), ".nitold-extract-") {
			if err = os.RemoveAll(p); err != nil {
				return nil, err
			}
			continue
		}
		if len(e.Name()) != 64 {
			continue
		}
		if _, err := hex.DecodeString(e.Name()); err != nil {
			continue
		}
		if !e.IsDir() {
			return nil, errors.New("invalid scratch entry")
		}
		st, err := e.Info()
		if err != nil {
			return nil, err
		}
		children, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		var size int64
		for _, c := range children {
			if !c.Type().IsRegular() {
				return nil, errors.New("non-regular scratch member")
			}
			st, err := c.Info()
			if err != nil {
				return nil, err
			}
			size += st.Size()
		}
		s.entries[e.Name()] = &record{size: size, used: st.ModTime()}
		s.used += size
	}
	if err := s.reserve(0); err != nil {
		return nil, err
	}
	return s, nil
}

// Caller holds mu. Reserve before writing so parallel extractions share a hard budget.
func (s *Store) reserve(n int64) error {
	if n > s.quota {
		return errors.New("extraction exceeds scratch quota")
	}
	if s.used > s.quota-n {
		var keys []string
		for k, r := range s.entries {
			if r.refs == 0 {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool { return s.entries[keys[i]].used.Before(s.entries[keys[j]].used) })
		for _, k := range keys {
			if s.used <= s.quota-n {
				break
			}
			if err := os.RemoveAll(filepath.Join(s.dir, k)); err != nil {
				return err
			}
			s.used -= s.entries[k].size
			delete(s.entries, k)
		}
	}
	if s.used > s.quota-n {
		return errors.New("scratch quota exhausted")
	}
	s.used += n
	return nil
}

// Writer is valid only inside Get's fill callback. Call Add for every entry,
// including skipped members, so even non-image data counts toward expansion.
type Writer struct {
	s               *Store
	ctx             context.Context
	dir             string
	manifest        io.Writer
	entries         int
	total, reserved int64
	files           []File
	seen            map[string]bool
	err             error // first rejected member invalidates the entire extraction
}

// Add writes exactly size bytes from r. A nil r accounts for a skipped entry.
func (w *Writer) Add(name string, size int64, r io.Reader) (err error) {
	if w.err != nil {
		return w.err
	}
	defer func() { w.err = err }()
	if err := w.ctx.Err(); err != nil {
		return err
	}
	i := w.entries
	w.entries++
	if i >= media.MaxArchiveEntries || size < 0 || size > media.MaxArchiveExpandedBytes-w.total {
		return errors.New("archive exceeds entry or expansion limit")
	}
	w.total += size
	if r == nil {
		return nil
	}
	if size > media.MaxSourcePageBytes || len(w.files) >= media.MaxArchivePages {
		return errors.New("archive exceeds page limit")
	}
	if !ValidMemberName(name) || w.seen[name] {
		return fmt.Errorf("invalid or duplicate member %q", name)
	}
	w.seen[name] = true
	m := File{name, i, size}
	meta, err := json.Marshal(m)
	if err != nil {
		return err
	}
	meta = append(meta, '\n')
	need := size + int64(len(meta))
	w.s.mu.Lock()
	err = w.s.reserve(need)
	w.s.mu.Unlock()
	if err != nil {
		return err
	}
	w.reserved += need
	f, err := os.OpenFile(filepath.Join(w.dir, strconv.Itoa(i)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	reader := cancelReader{w.ctx, r}
	n, err := io.Copy(f, io.LimitReader(reader, size))
	if err == nil && n == size {
		// Read the checksum/EOF but never write an unreserved sentinel byte.
		var extra [1]byte
		_, tail := io.ReadFull(reader, extra[:])
		if tail != io.EOF {
			if tail == nil {
				tail = errors.New("member exceeds advertised size")
			}
			err = tail
		}
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if n != size {
		return errors.New("member size mismatch")
	}
	if _, err = w.manifest.Write(meta); err != nil {
		return err
	}
	w.files = append(w.files, m)
	return nil
}

// Apply the same Windows restrictions on every host, including device names
// with extensions, stream suffixes or spaces after the device name.
var windowsDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|clock\$|com[1-9¹²³]|lpt[1-9¹²³]) *([.:]|$)`)

// ValidMemberName validates virtual keys only. filepath.IsLocal would reject
// even title colons on Windows. Never use the key as an extraction path.
func ValidMemberName(name string) bool {
	if name == "." || len(name) > 4096 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	if len(name) >= 2 && name[1] == ':' && ('A' <= name[0] && name[0] <= 'Z' || 'a' <= name[0] && name[0] <= 'z') {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if windowsDevice.MatchString(part) {
			return false
		}
	}
	return true
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r cancelReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

// Entry pins one extraction against eviction until Close. Files are opened by
// numeric ordinal in a private flat directory, never by attacker-supplied name.
type Entry struct {
	s    *Store
	r    *record
	dir  string
	once sync.Once
}

func (e *Entry) Files() []File { return slices.Clone(e.r.files) }
func (e *Entry) Open(index int) (*os.File, error) {
	return os.Open(filepath.Join(e.dir, strconv.Itoa(index)))
}
func (e *Entry) Close() error {
	e.once.Do(func() {
		e.s.mu.Lock()
		defer e.s.mu.Unlock()
		e.r.refs--
		if e.r.refs == 0 {
			e.r.files = nil
		}
	})
	return nil
}

// Lookup returns fs.ErrNotExist on a cold key.
func (s *Store) Lookup(key [32]byte) (*Entry, error) {
	k := hex.EncodeToString(key[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.entries[k]
	if r == nil {
		return nil, fs.ErrNotExist
	}
	dir := filepath.Join(s.dir, k)
	if r.files == nil {
		f, err := os.Open(filepath.Join(dir, "manifest"))
		if err != nil {
			return nil, fmt.Errorf("scratch manifest: %v", err)
		}
		defer f.Close()
		var ms []File
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			var m File
			if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
				return nil, err
			}
			if len(ms) >= media.MaxArchivePages || !ValidMemberName(m.Name) || m.Index < 0 || m.Index >= media.MaxArchiveEntries || m.Size < 0 || m.Size > media.MaxSourcePageBytes {
				return nil, errors.New("invalid scratch manifest")
			}
			ms = append(ms, m)
		}
		if err := scan.Err(); err != nil {
			return nil, err
		}
		r.files = ms
	}
	r.used = time.Now()
	_ = os.Chtimes(dir, r.used, r.used)
	r.refs++
	return &Entry{s: s, r: r, dir: dir}, nil
}

// Get coalesces same-key fills. Publication is a single directory rename;
// failed fills leave no entry and release all reservations.
func (s *Store) Get(ctx context.Context, key [32]byte, fill func(*Writer) error) (*Entry, error) {
	k := hex.EncodeToString(key[:])
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e, err := s.Lookup(key); !errors.Is(err, fs.ErrNotExist) {
			return e, err
		}
		_, err, _ := s.fills.Do(k, func() (any, error) {
			s.mu.Lock()
			exists := s.entries[k] != nil
			s.mu.Unlock()
			if exists {
				return nil, nil
			}
			return nil, s.fill(ctx, k, fill)
		})
		if err != nil {
			return nil, err
		}
	}
}
func (s *Store) fill(ctx context.Context, k string, fill func(*Writer) error) (err error) {
	tmp, err := os.MkdirTemp(s.dir, ".nitold-extract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	f, err := os.Create(filepath.Join(tmp, "manifest"))
	if err != nil {
		return err
	}
	w := &Writer{s: s, ctx: ctx, dir: tmp, manifest: f, seen: map[string]bool{}}
	defer func() {
		if err != nil {
			s.mu.Lock()
			s.used -= w.reserved
			s.mu.Unlock()
		}
	}()
	err = fill(w)
	if err == nil {
		err = w.err
	}
	err = errors.Join(err, ctx.Err(), f.Close())
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = os.Rename(tmp, filepath.Join(s.dir, k)); err != nil {
		return err
	}
	s.entries[k] = &record{size: w.reserved, used: time.Now(), files: w.files}
	return nil
}
