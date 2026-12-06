package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"os"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/image/draw"
	"nitold/internal/authz"
	"nitold/internal/media"
	"nitold/internal/media/source"
	"nitold/internal/storage/pg"
)

// Only rendered derivatives ever cross the sandbox boundary. Recheck the active
// revision and the current user's archive scope before opening any local file.
func (s *Service) readImage(ctx context.Context, actor uuid.UUID, v snapshot, kind string, raw Document) (any, error) {
	if s.Sources == nil || s.Renderer == nil {
		return nil, errDenied
	}
	opt := struct{ PageNo, MaxWidth, MaxBytes int }{1, 320, 256 << 10}
	if json.Unmarshal(raw, &opt) != nil || opt.MaxWidth < 1 || opt.MaxBytes < 1 {
		return nil, ErrInvalid
	}
	if kind == "coverThumb" {
		opt.PageNo = 1
		if v.cover != nil {
			opt.PageNo = *v.cover
		}
	} else {
		opt.MaxWidth = 128
	}
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	f := authz.BuildArchiveSQL(*p, nil, true, 4)
	var lib, key, member string
	var digest, pageDigest []byte
	var mtime *int64
	var size int64
	var fast bool
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select b.root_path,x.object_key,p.source_member_key,r.source_sha256,x.source_mtime_ns,p.content_sha256,p.source_bytes,coalesce(r.source_fingerprint->>'hash_mode'='prefix512k',false) or (r.format='folder' and p.content_sha256 is null) from qi.archives a join qi.libraries b on b.id=a.library_id join qi.archive_revisions r on r.id=a.active_revision_id join qi.archive_locations x on x.archive_id=a.id and x.revision_id=r.id and x.storage_root=b.root_path and x.available join qi.archive_pages p on p.revision_id=r.id and p.archive_id=a.id where a.id=$1 and r.id=$2 and p.page_no=$3 and `+f.SQL+` order by x.is_primary desc,x.id limit 1`, append([]any{v.ID, v.Revision, opt.PageNo}, f.Args...)...).Scan(&lib, &key, &member, &digest, &mtime, &pageDigest, &size, &fast)
	})
	if e != nil {
		return nil, e
	}
	base, e := os.OpenRoot(s.settings.LibraryRoot)
	if e != nil {
		return nil, e
	}
	defer base.Close()
	root, e := base.OpenRoot(lib)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	src, e := s.Sources.Open(root, key, v.Format)
	if e != nil {
		return nil, e
	}
	defer src.Close()
	var r io.ReadCloser
	if fast {
		if e = source.VerifyRevision(ctx, src, digest, true, mtime); e != nil {
			return nil, e
		}
		r, _, _, e = src.OpenPage(ctx, member)
	} else {
		r, e = source.OpenVerifiedPage(ctx, src, member, size, pageDigest)
	}
	if e != nil {
		return nil, e
	}
	defer r.Close()
	data, e := io.ReadAll(io.LimitReader(r, media.MaxPageBytes+1))
	if e != nil || len(data) > media.MaxPageBytes {
		return nil, ErrInvalid
	}
	width := min(opt.MaxWidth, 1024)
	for width > 0 {
		b, w, h, m, e := s.Renderer.Render(ctx, data, "", media.RenderSpec{RevisionID: v.Revision, PageNo: opt.PageNo, Preset: media.PresetThumb, MaxWidth: width, Format: "jpeg", Quality: 80})
		if e != nil {
			return nil, e
		}
		if kind == "imageHash" {
			img, e := jpeg.Decode(bytes.NewReader(b))
			if e != nil {
				return nil, e
			}
			return map[string]string{"algorithm": "phash64-v1", "value": phash(img)}, nil
		}
		if len(b) <= min(opt.MaxBytes, 256<<10) {
			return map[string]any{"mime": m, "width": w, "height": h, "bytes": b}, nil
		}
		width /= 2
	}
	return nil, ErrInvalid
}

// 32x32 luminance -> low-frequency 8x8 DCT, threshold at the AC median.
func phash(img image.Image) string {
	g := image.NewGray(image.Rect(0, 0, 32, 32))
	draw.ApproxBiLinear.Scale(g, g.Bounds(), img, img.Bounds(), draw.Src, nil)
	var cos [8][32]float64
	for u := range cos {
		for x := range cos[u] {
			cos[u][x] = math.Cos(float64((2*x+1)*u) * math.Pi / 64)
		}
	}
	var coeff [64]float64
	for v := range 8 {
		for u := range 8 {
			for y := range 32 {
				for x := range 32 {
					coeff[v*8+u] += float64(g.GrayAt(x, y).Y) * cos[u][x] * cos[v][y]
				}
			}
		}
	}
	sorted := slices.Clone(coeff[1:])
	slices.Sort(sorted)
	var bits uint64
	for _, c := range coeff {
		bits <<= 1
		if c > sorted[31] {
			bits++
		}
	}
	return fmt.Sprintf("%016x", bits)
}
