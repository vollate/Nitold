// Package source discovers comics and provides confined access to archive, PDF and folder pages.
package source

import (
	"bytes"
	"io/fs"
	"path"
	"strings"
)

// NaturalLess compares ASCII digit runs numerically (without integer overflow),
// folds case, and uses the original spelling as a deterministic final tie-break.
func NaturalLess(a, b string) bool {
	x, y := strings.ToLower(a), strings.ToLower(b)
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for len(x) > 0 && len(y) > 0 {
		if digit(x[0]) && digit(y[0]) {
			i, j := 1, 1
			for i < len(x) && digit(x[i]) {
				i++
			}
			for j < len(y) && digit(y[j]) {
				j++
			}
			p, q := strings.TrimLeft(x[:i], "0"), strings.TrimLeft(y[:j], "0")
			if len(p) != len(q) {
				return len(p) < len(q)
			}
			if p != q {
				return p < q
			}
			x, y = x[i:], y[j:]
			continue
		}
		if x[0] != y[0] {
			return x[0] < y[0]
		}
		x, y = x[1:], y[1:]
	}
	if x != y {
		return x < y
	}
	return a < b
}

func visible(name string) bool {
	if len(name) > 4096 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, s := range strings.Split(name, "/") {
		if strings.HasPrefix(s, ".") || s == "__MACOSX" {
			return false
		}
	}
	return true
}

func imageName(s string) bool {
	return imageMIME(s) != ""
}

// ZIP names may have spaces or dots after the extension. Ignore them for
// type detection only, never for key identity or filesystem discovery.
func memberMIME(key string) string {
	return imageMIME(strings.TrimRight(key, " ."))
}

func imageMIME(s string) string {
	switch strings.ToLower(path.Ext(s)) {
	case ".jpg", ".jpeg", ".jfif", ".jpe":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return ""
}

func sniff(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}
