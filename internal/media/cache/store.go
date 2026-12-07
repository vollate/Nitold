// Package cache stores disposable derivatives on a private, node-local disk.
// Callers must authorize page access before looking up a recipe.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	coord "nitold/internal/cache"
	"nitold/internal/media"
)

// LoadSourceFunc supplies the encoded page and MIME type on a cache miss.
type LoadSourceFunc func(context.Context) ([]byte, string, error)
type record struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	MIME   string `json:"mime"`
	Preset string `json:"preset,omitempty"`
}

type blob struct {
	size int64
	refs int
}

type recipe struct {
	meta     record
	filename string
	blob     string
	size     int64
	used     time.Time
}

// Store is safe for concurrent use. Do not copy it after construction.
type Store struct {
	dir, node string
	quota     int64
	redis     *coord.RedisClient
	fills     singleflight.Group
	mu        sync.Mutex
	used      int64
	blobs     map[string]*blob
	recipes   map[string]*recipe
}

// NewStore opens (or recovers) a private cache directory owned by one app
// process per node. Byte accounting includes recipe metadata and shared blobs.
func NewStore(dir string, quota int64, nodeID string, redis *coord.RedisClient) (*Store, error) {
	if dir == "" || quota <= 0 {
		return nil, errors.New("invalid cache directory or quota")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, node: nodeID, quota: quota, redis: redis, blobs: map[string]*blob{}, recipes: map[string]*recipe{}}
	for _, d := range []string{"", "blobs", "recipes", "tmp"} {
		p := filepath.Join(dir, d)
		if err = os.MkdirAll(p, 0700); err != nil {
			return nil, err
		}
		// In particular, do not recover or evict through a planted link under
		// the default temporary directory. Ancestors of dir are administrator-set.
		st, err := os.Lstat(p)
		if err == nil && (!st.IsDir() || !privateOwner(st)) {
			return nil, fmt.Errorf("unsafe cache directory %s", p)
		}
		if err != nil {
			return nil, err
		}
	}
	if err = s.recover(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) path(dir, name string) string { return filepath.Join(s.dir, dir, name) }
func (r record) name() string {
	sum, err := hex.DecodeString(r.SHA256)
	if err != nil || len(sum) != 32 || r.SHA256 != strings.ToLower(r.SHA256) || r.Bytes <= 0 || r.Bytes > media.MaxPageBytes || r.Width <= 0 || r.Height <= 0 || r.Width > media.MaxImageWidth || r.Height > media.MaxImageHeight || int64(r.Width)*int64(r.Height) > media.MaxImagePixels {
		return ""
	}
	switch r.MIME {
	case "image/jpeg":
		return r.SHA256 + ".jpg"
	case "image/png":
		return r.SHA256 + ".png"
	case "image/webp":
		return r.SHA256 + ".webp"
	}
	return ""
}

func (s *Store) artifact(r record) media.RenderedArtifact {
	return media.RenderedArtifact{SHA256: r.SHA256, Bytes: r.Bytes, Width: r.Width, Height: r.Height, MIME: r.MIME, BlobPath: s.path("blobs", r.name())}
}

func readRecord(path string) (r record, err error) {
	f, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return r, err
	}
	if len(data) > 4096 {
		return r, errors.New("oversized recipe")
	}
	err = json.Unmarshal(data, &r)
	return
}

// Recovery may delete orphaned cache entries. Never treat an unrelated
// regular file in a configured directory as one of ours.
func managedFile(dir, name string) bool {
	if dir == "tmp" {
		return strings.HasPrefix(name, "write-")
	}
	ext := filepath.Ext(name)
	if dir == "recipes" && ext != ".json" || dir == "blobs" && ext != ".png" && ext != ".jpg" && ext != ".webp" {
		return false
	}
	stem := strings.TrimSuffix(name, ext)
	sum, err := hex.DecodeString(stem)
	return err == nil && len(sum) == 32 && stem == strings.ToLower(stem)
}

func (s *Store) recover() error {
	for _, d := range []string{"tmp", "blobs", "recipes"} {
		entries, err := os.ReadDir(s.path(d, ""))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !managedFile(d, e.Name()) {
				continue
			}
			if !e.Type().IsRegular() {
				return fmt.Errorf("unexpected entry in cache: %s/%s", d, e.Name())
			}
			p := s.path(d, e.Name())
			if d == "tmp" {
				if err = os.Remove(p); err != nil {
					return err
				}
				continue
			}
			st, err := e.Info()
			if err != nil {
				return err
			}
			if d == "blobs" {
				s.blobs[e.Name()] = &blob{size: st.Size()}
			} else {
				r, err := readRecord(p)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					var pe *os.PathError
					if errors.As(err, &pe) {
						return err
					}
				}
				b := s.blobs[r.name()]
				if err != nil || b == nil || r.Bytes != b.size {
					if err = os.Remove(p); err != nil {
						return err
					}
					continue
				}
				b.refs++
				s.recipes[e.Name()] = &recipe{meta: r, filename: e.Name(), blob: r.name(), size: st.Size(), used: st.ModTime()}
			}
			s.used += st.Size()
		}
	}
	for name, b := range s.blobs {
		if b.refs == 0 {
			if err := s.dropBlob(name); err != nil {
				return err
			}
		}
	}
	return s.trim("")
}

func (s *Store) dropBlob(name string) error {
	if err := os.Remove(s.path("blobs", name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.used -= s.blobs[name].size
	delete(s.blobs, name)
	return nil
}

func (s *Store) dropRecipe(r *recipe) error {
	if err := os.Remove(s.path("recipes", r.filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.used -= r.size
	delete(s.recipes, r.filename)
	b := s.blobs[r.blob]
	b.refs--
	if b.refs == 0 {
		return s.dropBlob(r.blob)
	}
	return nil
}

func (s *Store) trim(keep string) error {
	if s.used <= s.quota/100*85+s.quota%100*85/100 {
		return nil
	}
	order := make([]*recipe, 0, len(s.recipes))
	for k, r := range s.recipes {
		if k != keep {
			order = append(order, r)
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i].used.Before(order[j].used) })
	for _, r := range order {
		if s.used <= s.quota/4*3 {
			break
		}
		if err := s.dropRecipe(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) hit(file string) (media.RenderedArtifact, bool) {
	s.mu.Lock()
	idx := s.recipes[file]
	if idx == nil {
		s.mu.Unlock()
		return media.RenderedArtifact{}, false
	}
	r := idx.meta
	idx.used = time.Now()
	s.mu.Unlock()

	a := s.artifact(r)
	st, err := os.Lstat(a.BlobPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() != r.Bytes {
		return media.RenderedArtifact{}, false
	}
	return a, true
}

type Stats struct {
	UsedBytes        int64 `json:"used_bytes"`
	QuotaBytes       int64 `json:"quota_bytes"`
	RecipeCount      int   `json:"recipe_count"`
	BlobCount        int   `json:"blob_count"`
	ThumbRecipeCount int   `json:"thumb_recipe_count"`
}

func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := Stats{UsedBytes: s.used, QuotaBytes: s.quota, RecipeCount: len(s.recipes), BlobCount: len(s.blobs)}
	for _, r := range s.recipes {
		if r.meta.Preset == media.PresetThumb {
			v.ThumbRecipeCount++
		}
	}
	return v
}

func (s *Store) Has(spec media.RenderSpec) bool {
	_, ok := s.hit(media.RecipeHash(spec) + ".json")
	return ok
}

type ClearStats struct {
	RemovedRecipes int   `json:"removed_recipes"`
	RemovedBlobs   int   `json:"removed_blobs"`
	FreedBytes     int64 `json:"freed_bytes"`
}

func (s *Store) artifactKey(file string) string {
	raw, _ := hex.DecodeString(strings.TrimSuffix(file, ".json")) // managed recipe hash
	return s.redis.ArtifactKey(s.node, [32]byte(raw))
}

func (s *Store) DeleteSpecs(ctx context.Context, specs []media.RenderSpec) (ClearStats, error) {
	return s.remove(ctx, specs, nil)
}

func (s *Store) Clear(ctx context.Context, preset string, extraSpecs []media.RenderSpec) (ClearStats, error) {
	return s.remove(ctx, extraSpecs, &preset)
}

func (s *Store) remove(ctx context.Context, specs []media.RenderSpec, preset *string) (ClearStats, error) {
	files := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if err := ctx.Err(); err != nil {
			return ClearStats{}, err
		}
		files[media.RecipeHash(spec)+".json"] = true
	}
	s.mu.Lock()
	if preset != nil {
		for file, r := range s.recipes {
			if *preset == "" || r.meta.Preset == *preset {
				files[file] = true
			}
		}
	}
	recipes, blobs, used := len(s.recipes), len(s.blobs), s.used
	err := ctx.Err()
	for file := range files {
		if err = ctx.Err(); err != nil {
			break
		}
		if r := s.recipes[file]; r != nil {
			if err = s.dropRecipe(r); err != nil {
				break
			}
		}
	}
	if err == nil && preset != nil && *preset == "" {
		// Retry orphan cleanup after an earlier filesystem failure.
		for file := range s.blobs {
			if err = s.dropBlob(file); err != nil {
				break
			}
		}
	}
	removed := ClearStats{RemovedRecipes: recipes - len(s.recipes), RemovedBlobs: blobs - len(s.blobs), FreedBytes: used - s.used}
	s.mu.Unlock()
	// Redis is best effort. Do not hold the disk mutex during network I/O.
	if s.redis != nil {
		for file := range files {
			if ctx.Err() != nil {
				break
			}
			_ = s.redis.Delete(ctx, s.artifactKey(file))
		}
	}
	return removed, err
}

func (s *Store) atomic(path string, data []byte) error {
	f, err := os.CreateTemp(s.path("tmp", ""), "write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Rename publishes complete data; recovery discards incomplete blob/recipe pairs.
	return os.Rename(f.Name(), path)
}

func (s *Store) publish(file string, r record, data []byte) (media.RenderedArtifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero media.RenderedArtifact
	name := r.name()
	if name == "" {
		return zero, errors.New("invalid rendered artifact")
	}
	meta, err := json.Marshal(r)
	if err != nil {
		return zero, err
	}
	if r.Bytes+int64(len(meta)) > s.quota {
		return zero, errors.New("artifact exceeds disk quota")
	}
	a := s.artifact(r)
	b := s.blobs[name]
	st, err := os.Lstat(a.BlobPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() != r.Bytes {
		if err = s.atomic(a.BlobPath, data); err != nil {
			return zero, err
		}
	}
	if b == nil {
		b = &blob{}
		s.blobs[name] = b
	}
	s.used += r.Bytes - b.size
	b.size = r.Bytes
	if err = s.atomic(s.path("recipes", file), meta); err != nil {
		if b.refs == 0 {
			_ = s.dropBlob(name)
		}
		return zero, err
	}
	b.refs++
	s.used += int64(len(meta))
	old := s.recipes[file]
	s.recipes[file] = &recipe{meta: r, filename: file, blob: name, size: int64(len(meta)), used: time.Now()}
	if old != nil {
		s.used -= old.size
		oldBlob := s.blobs[old.blob]
		oldBlob.refs--
		if oldBlob.refs == 0 {
			if err = s.dropBlob(old.blob); err != nil {
				return zero, err
			}
		}
	}
	return a, s.trim(file)
}

// GetOrRender never caches source bytes. Redis is optional coordination and a
// short-lived metadata hint; only verified local disk records constitute hits.
func (s *Store) GetOrRender(ctx context.Context, spec media.RenderSpec, load LoadSourceFunc, renderer media.Renderer) (media.RenderedArtifact, error) {
	var zero media.RenderedArtifact
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	key := media.RecipeHash(spec)
	file := key + ".json"
	redisKey := s.artifactKey(file)
	if a, ok := s.hit(file); ok {
		// The local index and blob are authoritative; refresh a stale shared hint.
		if redisKey != "" {
			r := record{SHA256: a.SHA256, Bytes: a.Bytes, Width: a.Width, Height: a.Height, MIME: a.MIME, Preset: spec.Preset}
			var hint record
			if s.redis.GetJSON(ctx, redisKey, &hint) != nil || hint != r {
				_ = s.redis.SetJSON(ctx, redisKey, r, coord.ArtifactTTL)
			}
		}
		return a, nil
	}
	fill := func(ctx context.Context) (any, error) {
		if a, ok := s.hit(file); ok {
			return a, nil
		}
		// A cleared recipe may still have a shared blob and a stale Redis hint
		// (e.g. after an outage). Never resurrect it from the hint alone.
		if load == nil || renderer == nil {
			return nil, errors.New("cache miss requires source and renderer")
		}
		data, mime, err := load(ctx)
		if err != nil {
			return nil, err
		}
		out, w, h, mt, err := renderer.Render(ctx, data, mime, spec)
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		digest := sha256.Sum256(out)
		r := record{SHA256: hex.EncodeToString(digest[:]), Bytes: int64(len(out)), Width: w, Height: h, MIME: mt, Preset: spec.Preset}
		a, err := s.publish(file, r, out)
		if err == nil && redisKey != "" {
			_ = s.redis.SetJSON(ctx, redisKey, r, coord.ArtifactTTL)
		}
		return a, err
	}
	ch := s.fills.DoChan(key, func() (any, error) {
		if redisKey != "" {
			return s.redis.SingleflightFill(ctx, redisKey, fill)
		}
		return fill(ctx)
	})
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case v := <-ch:
		if v.Err != nil {
			return zero, v.Err
		}
		return v.Val.(media.RenderedArtifact), nil
	}
}
