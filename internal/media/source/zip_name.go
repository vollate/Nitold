package source

import (
	"archive/zip"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"

	"nitold/internal/media/scratch"
)

// This policy is only for virtual ZIP members, never filesystem discovery.
// Do not path.Clean: rejecting a parent segment is different from resolving it.
func zipPath(s string) string {
	if len(s) > 4096 || !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	for strings.HasPrefix(s, "./") {
		s = s[2:]
	}
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, "/.") {
		return ""
	}
	parts := strings.Split(s, "/")
	out := parts[:0]
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." || part == "__MACOSX" {
			return ""
		}
		// Keep hidden metadata out. Dot-only chapter names and numbered dot pages
		// are common in comics and are not parent segments or AppleDouble files.
		if part[0] == '.' {
			dots := len(part) >= 3 && strings.Trim(part, ".") == ""
			numbered := len(part) > 1 && part[1] >= '0' && part[1] <= '9'
			if !dots && !numbered {
				return ""
			}
		}
		out = append(out, part)
	}
	// Check drive prefixes only after removing leading ./ components.
	key := strings.Join(out, "/")
	if !scratch.ValidMemberName(key) {
		return ""
	}
	return key
}

// Info-ZIP Unicode Path: version 1, CRC32 of the original bytes, UTF-8 name.
func unicodeZIPPath(h *zip.FileHeader) (string, bool) {
	for b := h.Extra; len(b) >= 4; {
		tag, n := binary.LittleEndian.Uint16(b), int(binary.LittleEndian.Uint16(b[2:]))
		b = b[4:]
		if n > len(b) {
			break
		}
		v := b[:n]
		b = b[n:]
		if tag == 0x7075 && n >= 5 && v[0] == 1 && binary.LittleEndian.Uint32(v[1:]) == crc32.ChecksumIEEE([]byte(h.Name)) && utf8.Valid(v[5:]) {
			return string(v[5:]), true
		}
	}
	return "", false
}

// Quote opaque bytes without colliding with percent escapes within the same
// spelling. Any collision with a literal UTF-8 filename is rejected by pages.init.
func writeZIPBytes(b *strings.Builder, raw string, unknownCharset bool) {
	const hex = "0123456789ABCDEF"
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		// In a known component a backslash is a trail byte. For an unknown
		// charset only ASCII-adjacent backslashes are unambiguous separators.
		trail := c == '\\' && (!unknownCharset || i > 0 && raw[i-1] >= 0x80)
		if c >= 0x80 || c == '%' || trail {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		} else {
			b.WriteByte(c)
		}
	}
}

func zipMemberKey(h *zip.FileHeader) string {
	raw := h.Name
	if len(raw) > 4096 {
		return ""
	}
	extra, hasExtra := unicodeZIPPath(h)
	if utf8.ValidString(raw) {
		key := zipPath(raw)
		if key != "" && hasExtra {
			return zipPath(extra)
		}
		return key
	}
	if h.Flags&0x800 != 0 { // explicitly UTF-8 but malformed
		return ""
	}
	// NonUTF8 is not a charset indicator (even a comment can set it). Decode
	// before treating a backslash as a separator: 0x5c can be a trail byte.
	var key string
	var first encoding.Encoding
	ambiguous := false
	for _, enc := range []encoding.Encoding{japanese.ShiftJIS, simplifiedchinese.GBK} {
		name, err := enc.NewDecoder().String(raw)
		if err != nil || strings.ContainsRune(name, utf8.RuneError) {
			continue
		}
		back, err := enc.NewEncoder().String(name)
		if err != nil || back != raw {
			continue
		}
		k := zipPath(name)
		if k == "" { // unsafe under a plausible interpretation
			return ""
		}
		if first == nil {
			first, key = enc, k
		} else if k != key {
			ambiguous = true
		}
	}
	if first == nil {
		// Unknown legacy charset (e.g. OEM names). Validate both the most
		// conservative separator interpretation and the final virtual key.
		if zipPath(strings.ToValidUTF8(raw, "�")) == "" {
			return ""
		}
		var b strings.Builder
		writeZIPBytes(&b, raw, true)
		key = zipPath(b.String())
		if key == "" {
			return ""
		}
	}
	if hasExtra {
		return zipPath(extra)
	}
	if !ambiguous {
		return key
	}
	// No language tag distinguishes these round-tripping spellings. Use byte
	// escapes instead of guessing a title or collapsing names to U+FFFD. Keep
	// the normalized separators, ASCII page numbers and filename extension.
	var b strings.Builder
	for i, part := range strings.Split(key, "/") {
		if i > 0 {
			b.WriteByte('/')
		}
		bytes, err := first.NewEncoder().String(part)
		if err != nil {
			return ""
		}
		writeZIPBytes(&b, bytes, false)
	}
	return zipPath(b.String())
}
