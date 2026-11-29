package media

import (
	"slices"
	"testing"

	// Pin the archive codecs in the tidy module graph until the M2 source
	// adapters import them. Do not link them into consumers of the contracts.
	_ "github.com/bodgit/sevenzip"
	_ "github.com/klauspost/compress/gzip"
	_ "github.com/klauspost/compress/zstd"
	_ "github.com/nwaples/rardecode/v2"
)

func TestComputeTilesOrdinary(t *testing.T) {
	for _, d := range [][2]int{{0, 60000}, {10, -1}, {WebPMaxDimension, 1}, {1, WebPMaxDimension}, {3000, 8000}} {
		if got := ComputeTiles(d[0], d[1]); got != nil {
			t.Errorf("ComputeTiles%v = %v, want nil", d, got)
		}
	}
}

func TestComputeTilesCoverage(t *testing.T) {
	for _, d := range [][2]int{{1200, 60000}, {3000, 8001}, {1, WebPMaxDimension + 1}, {WebPMaxDimension + 1, 1}, {40001, 3000}} {
		w, h := d[0], d[1]
		tiles := ComputeTiles(w, h)
		if !slices.Equal(tiles, ComputeTiles(w, h)) {
			t.Fatalf("unstable tile layout for %v", d)
		}
		x, y, rowH := 0, 0, 0
		for i, tile := range tiles {
			if x == 0 {
				rowH = tile.Height
			}
			if tile.Index != i || tile.X != x || tile.Y != y || tile.Height != rowH || tile.Width <= 0 || tile.Height <= 0 || tile.Width > WebPMaxDimension || tile.Height > TileMaxHeight || int64(tile.Width)*int64(tile.Height) > TileMaxPixels || x+tile.Width > w || y+tile.Height > h {
				t.Fatalf("%v: invalid tile %+v at (%d,%d)", d, tile, x, y)
			}
			x += tile.Width
			if x == w {
				x = 0
				y += rowH
			}
		}
		if x != 0 || y != h {
			t.Fatalf("%v: incomplete coverage up to (%d,%d)", d, x, y)
		}
	}
}

func TestCropRecipeHash(t *testing.T) {
	spec := RenderSpec{PageNo: 1, Preset: PresetThumb, MaxWidth: 320, Format: "webp", Quality: 85}
	const legacy = "b83a421f0c91fccf88ac92dfd4b7b580fac810857982dbf2f599462d571de9c2"
	if RecipeHash(spec) != legacy {
		t.Fatal("full-page recipe no longer matches M1")
	}
	seen := map[string]bool{legacy: true}
	for _, crop := range [][4]int{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}, {0, 0, 320, 8192}} {
		spec.CropX, spec.CropY, spec.CropW, spec.CropH = crop[0], crop[1], crop[2], crop[3]
		hash := RecipeHash(spec)
		if seen[hash] {
			t.Fatalf("crop %v aliases another recipe", crop)
		}
		seen[hash] = true
	}
}
