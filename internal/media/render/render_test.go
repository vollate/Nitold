package render_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/gif"
	"image/png"
	"math"
	"testing"

	"quic-image/internal/media"
	"quic-image/internal/media/render"
)

func fixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDownscale(t *testing.T) {
	for _, tc := range []struct {
		width, height, wantW, wantH int
		format                      string
	}{{640, 113, 320, 57, "png"}, {11, 23, 11, 23, "jpeg"}, {640, 1, 320, 1, "jpeg"}} {
		s := media.RenderSpec{Preset: media.PresetThumb, Format: tc.format}
		data, w, h, mime, err := (render.PureGo{}).Render(context.Background(), fixture(t, tc.width, tc.height), "image/png", s)
		if err != nil {
			t.Fatal(err)
		}
		cfg, f, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || mime != "image/"+tc.format || f != tc.format || w != tc.wantW || h != tc.wantH || cfg.Width != w || cfg.Height != h {
			t.Fatalf("got %dx%d %v %s %v", w, h, cfg, mime, err)
		}
	}
}

func TestRejectPixelBomb(t *testing.T) {
	for _, size := range [][2]uint32{{20000, 20000}, {media.MaxImageWidth + 1, 1}, {1, media.MaxImageHeight + 1}} {
		b := fixture(t, 1, 1)
		binary.BigEndian.PutUint32(b[16:], size[0])
		binary.BigEndian.PutUint32(b[20:], size[1])
		binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
		_, _, _, _, err := (render.PureGo{}).Render(context.Background(), b, "image/png", media.RenderSpec{})
		if err == nil || err.Error() != "source exceeds image dimensions" {
			t.Fatalf("expected pre-decode rejection, got %v", err)
		}
	}
}

func TestDecodeGIFAndWebP(t *testing.T) {
	webp, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAAAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	var g bytes.Buffer
	if err = gif.Encode(&g, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	for mime, b := range map[string][]byte{"image/webp": webp, "image/gif": g.Bytes()} {
		_, w, h, mt, err := (render.PureGo{}).Render(context.Background(), b, mime, media.RenderSpec{Format: "png"})
		if err != nil || w != 1 || h != 1 || mt != "image/png" {
			t.Errorf("%s: %dx%d %s %v", mime, w, h, mt, err)
		}
	}
}

func TestLongStripTiles(t *testing.T) {
	const width, height = 1200, 60000
	tiles := media.ComputeTiles(width, height)
	if len(tiles) != 8 {
		t.Fatal(tiles)
	}
	last := tiles[len(tiles)-1]
	im := image.NewGray(image.Rect(0, 0, width, height))
	for i := last.Y * width; i < len(im.Pix); i++ {
		im.Pix[i] = 255
	}
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"webp", "jpeg"} {
		s := media.RenderSpec{CropX: last.X, CropY: last.Y, CropW: last.Width, CropH: last.Height, Format: format}
		wantW, wantH := last.Width, last.Height
		if format == "jpeg" {
			s.MaxWidth = 600
			wantW, wantH = 600, last.Height/2
		}
		out, w, h, mt, err := (render.PureGo{}).Render(context.Background(), b.Bytes(), "image/png", s)
		if err != nil {
			t.Fatal(err)
		}
		tile, _, err := image.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		red, _, _, _ := tile.At(0, 0).RGBA()
		if w != wantW || h != wantH || mt != "image/"+format || tile.Bounds() != image.Rect(0, 0, w, h) || red < 0xf000 {
			t.Fatalf("wrong tile: %dx%d %s pixel %x", w, h, mt, red)
		}
	}
}
func TestInvalidCrop(t *testing.T) {
	data := fixture(t, 10, 20)
	for _, s := range []media.RenderSpec{{CropX: 1}, {CropY: -1, CropW: 1, CropH: 1}, {CropX: math.MaxInt, CropW: 2, CropH: 1}, {CropW: 1, CropH: 21}} {
		_, _, _, _, err := (render.PureGo{}).Render(context.Background(), data, "image/png", s)
		if !errors.Is(err, media.ErrTileOutOfRange) {
			t.Fatal(s, err)
		}
	}
}
