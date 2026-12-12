// Package media defines the shared contracts for discovery, page access and rendering.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"
)

// Format values match qi.media_format.
type Format string

const (
	FormatZIP      Format = "zip"
	FormatFolder   Format = "folder"
	FormatRAR      Format = "rar"
	FormatSevenZip Format = "seven_zip"
	FormatTAR      Format = "tar"
	FormatPDF      Format = "pdf"
)

const (
	WebPMaxDimension        = 16383
	TileMaxHeight           = 8192
	TileMaxPixels           = 24_000_000
	MaxArchiveExpandedBytes = 20 << 30
	MaxSourcePageBytes      = 128 << 20 // Streamed originals, including scratch members.
	MaxPageBytes            = 64 << 20  // Buffered render inputs, outputs and worker IPC.
	MaxArchivePages         = 20000
	MaxArchiveEntries       = 100000
	MaxImageWidth           = 65536
	MaxImageHeight          = 262144
	MaxImagePixels          = 128_000_000
)

var (
	ErrRenderPageTooLarge = errors.New("page exceeds render limit; request the original")
	ErrUnsupportedFormat  = errors.New("unsupported media format")
	ErrToolUnavailable    = errors.New("media tool unavailable")
	ErrTileOutOfRange     = errors.New("tile index out of range")
)

// TileRect is a zero-based tile in source pixel coordinates.
type TileRect struct {
	Index  int `json:"index"`
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ComputeTiles returns nil for empty or ordinary pages. Oversized pages are
// partitioned in reading order, top-to-bottom and left-to-right within a row.
func ComputeTiles(width, height int) []TileRect {
	if width <= 0 || height <= 0 {
		return nil
	}
	if width <= WebPMaxDimension && height <= WebPMaxDimension && int64(width)*int64(height) <= TileMaxPixels {
		return nil
	}
	tileWidth := min(width, WebPMaxDimension)
	rowHeight := min(TileMaxHeight, TileMaxPixels/tileWidth)
	var tiles []TileRect
	for y := 0; y < height; {
		h := min(height-y, rowHeight)
		for x := 0; x < width; {
			w := min(width-x, tileWidth)
			tiles = append(tiles, TileRect{Index: len(tiles), X: x, Y: y, Width: w, Height: h})
			x += w
		}
		y += h
	}
	return tiles
}

type DiscoveredItem struct {
	RelPath       string // Relative to the root passed to Discover.
	Title         string
	Format        Format
	SizeBytes     int64
	ModTimeUnixNS int64
}

type PageInfo struct {
	PageNo        int // One-based manifest position.
	MemberKey     string
	MemberIndex   int // Zero-based source position.
	MediaType     string
	Width         int
	Height        int
	SourceBytes   int64
	ContentSHA256 [32]byte
}

// FastScanResult describes a metadata-only index. SourceSHA256 identifies the
// fingerprint scheme, not a digest of every byte of the original archive.
type FastScanResult struct {
	Format       Format // Actual container, independent of the discovery suffix.
	SourceSHA256 [32]byte
	PrefixSHA1   string // LANraragi ID for files; empty for folders.
	Pages        []PageInfo
}

type FastScanner interface {
	FastScan(context.Context, *os.Root, string, Format) (FastScanResult, error)
}

type PageDimension struct {
	PageNo        int
	MediaType     string
	Width, Height int
}

type DimensionProber interface {
	ProbeDimensions(context.Context, *os.Root, string, Format, []PageInfo) ([]PageDimension, error)
}

type MediaSource interface {
	Format() Format
	ListPages(ctx context.Context) ([]PageInfo, error)
	// OpenPage returns a caller-owned stream, its MIME type, and its byte length.
	OpenPage(ctx context.Context, memberKey string) (io.ReadCloser, string, int64, error)
	SourceSHA256(ctx context.Context) ([32]byte, error)
	Close() error
}

// RawFileSource is an optional capability of file-backed media sources.
// OpenRaw returns a caller-owned stream, byte length and filename extension
// (including the leading dot, for example ".tar.zst").
type RawFileSource interface {
	OpenRaw(ctx context.Context) (io.ReadCloser, int64, string, error)
}

// SourceOpener borrows root; the caller closes it after all sources are closed.
type SourceOpener interface {
	Discover(ctx context.Context, root *os.Root) ([]DiscoveredItem, error)
	Open(root *os.Root, relPath string, format Format) (MediaSource, error)
}

// RenderPreset names are directly assignable to RenderSpec.Preset.
type RenderPreset = string

const (
	PresetOriginal     RenderPreset = "original"
	PresetThumb        RenderPreset = "thumb"
	PresetDesktop      RenderPreset = "desktop"
	PresetThumbWidth                = 320
	PresetDesktopWidth              = 1600
)

type RenderSpec struct {
	RevisionID uuid.UUID
	PageNo     int
	Preset     string
	MaxWidth   int
	Format     string
	Quality    int
	// Crop is in source pixels. All zeros select the full page.
	CropX, CropY, CropW, CropH int `json:",omitempty"`
}

// CoverSpec is shared by HTTP image requests and cache maintenance.
func CoverSpec(revision uuid.UUID, page int, format string) RenderSpec {
	return RenderSpec{RevisionID: revision, PageNo: page, Preset: PresetThumb, MaxWidth: PresetThumbWidth, Format: format, Quality: 85}
}

// CoverSpecs lists the HTTP cover variants, default JPEG first.
func CoverSpecs(revision uuid.UUID, page int) []RenderSpec {
	return []RenderSpec{CoverSpec(revision, page, "jpeg"), CoverSpec(revision, page, "webp"), CoverSpec(revision, page, "png")}
}

// RecipeHash returns a lowercase SHA-256 cache key for an immutable page and
// its render parameters. Bump the version when rendering semantics change.
func RecipeHash(spec RenderSpec) string {
	params := fmt.Sprintf("%s:%d:%q:%d:%q:%d", spec.RevisionID, spec.PageNo, spec.Preset, spec.MaxWidth, spec.Format, spec.Quality)
	recipe := "v1:" + params
	if spec.CropX != 0 || spec.CropY != 0 || spec.CropW != 0 || spec.CropH != 0 {
		recipe = fmt.Sprintf("v2:%s:crop:%d:%d:%d:%d", params, spec.CropX, spec.CropY, spec.CropW, spec.CropH)
	}
	sum := sha256.Sum256([]byte(recipe))
	return hex.EncodeToString(sum[:])
}

type RenderedArtifact struct {
	SHA256   string
	Bytes    int64
	Width    int
	Height   int
	MIME     string
	BlobPath string
}

type Renderer interface {
	Render(ctx context.Context, srcBytes []byte, srcMIME string, spec RenderSpec) (outBytes []byte, width, height int, outMIME string, err error)
}
