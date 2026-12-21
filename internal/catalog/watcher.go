package catalog

import (
	"container/list"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/media/source"
)

type watchRoot struct {
	ID   uuid.UUID
	Path string
}
type watchKey struct {
	root watchRoot
	key  string
}
type watchEvent struct {
	watchKey
	rootInfo os.FileInfo
	at       time.Time
}

type Watcher struct {
	base               string
	debounce, interval time.Duration
	reload             chan struct{}
	libraries          func(context.Context) ([]watchRoot, error)
	ingest, missing    func(context.Context, uuid.UUID, string) error
}

func NewWatcher(s *Scanner, debounce, interval time.Duration) *Watcher {
	if debounce <= 0 {
		debounce = 2 * time.Second
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &Watcher{base: s.libraryRoot, debounce: debounce, interval: interval, reload: make(chan struct{}, 1), ingest: s.IngestPath, missing: s.MarkPathMissing, libraries: func(ctx context.Context) ([]watchRoot, error) {
		rows, err := s.pool.Query(ctx, `SELECT id,root_path FROM qi.libraries ORDER BY id`)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[watchRoot])
	}}
}

// Reload requests a refresh after a committed library change. Requests coalesce.
func (w *Watcher) Reload() {
	if w != nil {
		select {
		case w.reload <- struct{}{}:
		default:
		}
	}
}

func ignoredPath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		n := strings.ToLower(part)
		if strings.HasPrefix(n, ".") || n == "__macosx" || strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".tmp") || strings.HasSuffix(n, ".crdownload") {
			return true
		}
	}
	return false
}

// Only the event loop mutates this state. All deadlines have the same delay:
// rescheduling a key simply moves it to the tail, even during a large copy.
type watchState struct {
	*Watcher
	notify    *fsnotify.Watcher
	roots     map[watchRoot]os.FileInfo
	retry     map[watchRoot]bool
	deadlines list.List
	pending   map[watchKey]*list.Element
}

func (s *watchState) schedule(r watchRoot, rel string) {
	k := watchKey{r, filepath.ToSlash(rel)}
	e := watchEvent{k, s.roots[r], time.Now().Add(s.debounce)}
	if el := s.pending[k]; el != nil {
		el.Value = e
		s.deadlines.MoveToBack(el)
	} else {
		s.pending[k] = s.deadlines.PushBack(e)
	}
}
func (s *watchState) forget(k watchKey) { s.deadlines.Remove(s.pending[k]); delete(s.pending, k) }

func (s *watchState) addTree(ctx context.Context, r watchRoot, dir string) {
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(r.Path, p)
		if err != nil {
			return err
		}
		if rel != "." && ignoredPath(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if err := s.notify.Add(p); err != nil {
				return err
			}
		}
		// Walk contents after registering the directory: files copied before
		// Add (including a whole moved tree) need not generate any events.
		if d.Type().IsRegular() {
			switch {
			case source.IsArchive(rel):
				s.schedule(r, rel)
			case source.IsImage(rel):
				s.schedule(r, filepath.Dir(rel))
			}
		}
		return nil
	})
	if err != nil {
		s.retry[r] = true
		if !errors.Is(err, os.ErrNotExist) && ctx.Err() == nil {
			slog.Warn("watch directory", "dir", dir, "err", err)
		}
	}
}
func containsPath(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
func (s *watchState) refresh(ctx context.Context) {
	libs, err := s.libraries(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("load watched libraries", "err", err)
		}
		return
	}
	base, err := filepath.Abs(s.base)
	if err != nil {
		return
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return
	}
	prev := s.roots
	s.roots = map[watchRoot]os.FileInfo{}
	for _, r := range libs {
		if !filepath.IsLocal(filepath.Clean(r.Path)) {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(base, r.Path))
		if err != nil || !containsPath(base, real) {
			continue
		}
		r.Path = real
		st, err := os.Stat(real)
		if err != nil || !st.IsDir() {
			continue
		}
		s.roots[r] = st
		// Do not walk every stable library on each configuration refresh.
		if old := prev[r]; old == nil || !os.SameFile(old, st) || s.retry[r] {
			delete(s.retry, r)
			s.addTree(ctx, r, real)
		}
	}
	for r := range prev {
		if s.roots[r] != nil {
			continue
		}
		delete(s.retry, r)
	}
	for _, p := range s.notify.WatchList() {
		if !s.owns(p) {
			_ = s.notify.Remove(p)
		}
	}
	for k, el := range s.pending {
		if current := s.roots[k.root]; current == nil || !os.SameFile(current, el.Value.(watchEvent).rootInfo) {
			s.forget(k)
		}
	}
}
func (s *watchState) owns(p string) bool {
	for r := range s.roots {
		if containsPath(r.Path, p) {
			return true
		}
	}
	return false
}
func (s *watchState) onEvent(ctx context.Context, e fsnotify.Event) {
	if !e.Has(fsnotify.Create) && !e.Has(fsnotify.Rename) && !e.Has(fsnotify.Remove) && !e.Has(fsnotify.Write) {
		return
	}
	for r := range s.roots {
		rel, err := filepath.Rel(r.Path, e.Name)
		if err != nil || !filepath.IsLocal(rel) || rel == "." || ignoredPath(rel) {
			continue
		}
		if e.Has(fsnotify.Create) || e.Has(fsnotify.Rename) {
			if st, err := os.Lstat(e.Name); err == nil && st.IsDir() {
				s.addTree(ctx, r, e.Name)
			}
		}
		s.schedule(r, rel)
		if source.IsImage(rel) {
			s.schedule(r, filepath.Dir(rel))
		}
	}
}

// Run blocks until cancellation. Slow indexing runs on a separate serial worker;
// the event reader keeps debouncing subsequent writes while that worker is busy.
func (w *Watcher) Run(ctx context.Context) error {
	f, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer f.Close()
	s := watchState{Watcher: w, notify: f, retry: map[watchRoot]bool{}, pending: map[watchKey]*list.Element{}}
	work := make(chan watchEvent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range work {
			if ctx.Err() != nil {
				return
			}
			if err := w.settled(ctx, e); err != nil && !errors.Is(err, os.ErrNotExist) && ctx.Err() == nil {
				slog.Warn("watch path", "library_id", e.root.ID, "key", e.key, "err", err)
			}
		}
	}()
	defer func() { close(work); <-done }()
	s.refresh(ctx)
	tick := time.NewTicker(w.interval)
	defer tick.Stop()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		var target watchEvent
		var out chan watchEvent
		var alarm <-chan time.Time
		if front := s.deadlines.Front(); front != nil {
			target = front.Value.(watchEvent)
			if delay := time.Until(target.at); delay <= 0 {
				out = work
			} else {
				timer.Reset(delay)
				alarm = timer.C
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			s.refresh(ctx)
		case <-w.reload:
			s.refresh(ctx)
		case <-alarm:
		case out <- target:
			s.forget(target.watchKey)
		case err, ok := <-f.Errors:
			if !ok {
				return nil
			}
			slog.Warn("filesystem watcher", "err", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				for r := range s.roots {
					s.retry[r] = true
				}
			}
		case e, ok := <-f.Events:
			if !ok {
				return nil
			}
			s.onEvent(ctx, e)
		}
	}
}
func (w *Watcher) settled(ctx context.Context, e watchEvent) error {
	// A delayed remove from an old mount must not apply to its replacement.
	root, err := os.OpenRoot(e.root.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(current, e.rootInfo) {
		return nil
	}
	st, err := root.Lstat(e.key)
	if errors.Is(err, os.ErrNotExist) {
		if e.key == "." {
			return nil
		}
		return w.missing(ctx, e.root.ID, e.key)
	}
	if err != nil {
		return err
	}
	if st.IsDir() || st.Mode().IsRegular() && source.IsArchive(e.key) {
		return w.ingest(ctx, e.root.ID, e.key)
	}
	return nil
}
