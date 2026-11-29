// Package render implements the worker's portable image backend.
package render

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/riff"
	"golang.org/x/image/vp8"
	"golang.org/x/image/vp8l"
	_ "golang.org/x/image/webp"

	"quic-image/internal/media"
)

// PureGo decodes JPEG, PNG, first-frame GIF and WebP and emits JPEG, PNG or lossless WebP.
// A native build can supply an alternative media.Renderer to worker.RunChild.
type PureGo struct{}

var _ media.Renderer = PureGo{}

type output struct {
	bytes.Buffer
	err error
}

func (o *output) Write(p []byte) (int, error) {
	if len(p) > media.MaxPageBytes-o.Len() {
		o.err = errors.New("encoded image exceeds byte limit")
		return 0, o.err
	}
	return o.Buffer.Write(p)
}

func (PureGo) Render(ctx context.Context, data []byte, mime string, s media.RenderSpec) (out []byte, w, h int, outMIME string, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	if len(data) > media.MaxPageBytes {
		return nil, 0, 0, "", errors.New("source exceeds byte limit")
	}
	format := strings.TrimPrefix(strings.ToLower(s.Format), "image/")
	if format == "" || format == "jpg" {
		format = "jpeg"
	}
	if format != "jpeg" && format != "png" && format != "webp" {
		return nil, 0, 0, "", errors.New("unsupported output format")
	}
	width := s.MaxWidth
	if width < 0 || s.Quality < 0 || s.Quality > 100 {
		return nil, 0, 0, "", errors.New("invalid render parameters")
	}
	if width == 0 {
		switch s.Preset {
		case media.PresetThumb:
			width = media.PresetThumbWidth
		case media.PresetDesktop:
			width = media.PresetDesktopWidth
		}
	}
	c, f, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, "", err
	}
	switch f {
	case "png", "gif", "jpeg", "webp":
	default:
		return nil, 0, 0, "", errors.New("unsupported source image")
	}
	if mime != "" && mime != "image/"+f {
		return nil, 0, 0, "", errors.New("source MIME mismatch")
	}
	if c.Width < 1 || c.Height < 1 || c.Width > media.MaxImageWidth || c.Height > media.MaxImageHeight || int64(c.Width)*int64(c.Height) > media.MaxImagePixels {
		return nil, 0, 0, "", errors.New("source exceeds image dimensions")
	}
	crop := s.CropX != 0 || s.CropY != 0 || s.CropW != 0 || s.CropH != 0
	if crop && (s.CropX < 0 || s.CropY < 0 || s.CropW <= 0 || s.CropH <= 0 || s.CropX > c.Width-s.CropW || s.CropY > c.Height-s.CropH) {
		return nil, 0, 0, "", media.ErrTileOutOfRange
	}
	if f == "webp" {
		if err := checkWebPFrame(data, c); err != nil {
			return nil, 0, 0, "", err
		}
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, "", err
	}
	if err = ctx.Err(); err != nil {
		return
	}
	w, h = c.Width, c.Height
	// A GIF's first frame can occupy a subrectangle of the logical screen.
	rect := image.Rect(0, 0, w, h)
	if im.Bounds() != rect {
		if f != "gif" || !im.Bounds().In(rect) {
			return nil, 0, 0, "", errors.New("inconsistent decoded dimensions")
		}
		canvas := image.NewRGBA(rect)
		draw.Draw(canvas, im.Bounds(), im, im.Bounds().Min, draw.Src)
		im = canvas
	}
	if crop {
		rect = image.Rect(s.CropX, s.CropY, s.CropX+s.CropW, s.CropY+s.CropH)
		if sub, ok := im.(interface {
			SubImage(image.Rectangle) image.Image
		}); ok {
			im = sub.SubImage(rect)
		} else {
			dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
			draw.Draw(dst, dst.Bounds(), im, rect.Min, draw.Src)
			im = dst
		}
		w, h = rect.Dx(), rect.Dy()
	}
	if width > 0 && w > width {
		h = max(1, int((int64(h)*int64(width)+int64(w)/2)/int64(w)))
		w = width
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		// Scale's separable kernel requires 32 bytes of scratch per (output
		// column, source row). Use the same kernel's direct transform when
		// that workspace would be disproportionate for a tall comic page.
		if int64(w)*int64(im.Bounds().Dy())*32 <= 64<<20 {
			draw.CatmullRom.Scale(dst, dst.Bounds(), im, im.Bounds(), draw.Src, nil)
		} else {
			b := im.Bounds()
			sx, sy := float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy())
			transform := f64.Aff3{sx, 0, -sx * float64(b.Min.X), 0, sy, -sy * float64(b.Min.Y)}
			draw.CatmullRom.Transform(dst, transform, im, im.Bounds(), draw.Src, nil)
		}
		im = dst
	}
	if err = ctx.Err(); err != nil {
		return
	}
	var buf output
	if format == "webp" {
		if w > 16384 || h > 16384 {
			return nil, 0, 0, "", errors.New("image exceeds WebP dimensions")
		}
		// Grayscale comic panels with only a handful of shades can use
		// VP8L color indexing without quantization. Avoid the encoder's
		// costly predictor search on multi-megapixel ink/white tiles.
		if g, ok := im.(*image.Gray); crop && ok {
			im = indexedGray(g)
		}
		err = nativewebp.Encode(&buf, im, nil)
		if err == nil {
			err = buf.err
		}
	} else if format == "png" {
		err = png.Encode(&buf, im)
	} else {
		quality := s.Quality
		if quality == 0 {
			quality = 85
		}
		err = jpeg.Encode(&buf, im, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		return nil, 0, 0, "", err
	}
	return buf.Bytes(), w, h, "image/" + format, ctx.Err()
}

// DecodeConfig can report the extended canvas rather than the VP8/VP8L
// frame. Check the actual still-frame dimensions before allocating pixels.
func checkWebPFrame(data []byte, canvas image.Config) error {
	if len(data) < 12 || uint64(binary.LittleEndian.Uint32(data[4:8])) > uint64(len(data)-8) {
		return errors.New("invalid WebP container length")
	}
	_, r, err := riff.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	for {
		id, n, chunk, err := r.Next()
		if err != nil {
			return err
		}
		var w, h int
		switch string(id[:]) {
		case "VP8 ":
			d := vp8.NewDecoder()
			d.Init(chunk, int(n))
			f, err := d.DecodeFrameHeader()
			if err != nil {
				return err
			}
			w, h = f.Width, f.Height
		case "VP8L":
			c, err := vp8l.DecodeConfig(chunk)
			if err != nil {
				return err
			}
			w, h = c.Width, c.Height
		default:
			continue
		}
		if w != canvas.Width || h != canvas.Height {
			return errors.New("inconsistent WebP frame dimensions")
		}
		return nil
	}
}

// Both representations use one byte per pixel. Preserve the actual gray value
// as the palette index so a crop can reuse the original stride and storage.
func indexedGray(g *image.Gray) image.Image {
	var seen [256]bool
	n := 0
	for y := 0; y < g.Rect.Dy(); y++ {
		for _, v := range g.Pix[y*g.Stride : y*g.Stride+g.Rect.Dx()] {
			if !seen[v] {
				seen[v] = true
				n++
				if n > 16 {
					return g
				}
			}
		}
	}
	pal := make(color.Palette, 256)
	for i := range pal {
		pal[i] = color.Gray{Y: uint8(i)}
	}
	return &image.Paletted{Pix: g.Pix, Stride: g.Stride, Rect: g.Rect, Palette: pal}
}
