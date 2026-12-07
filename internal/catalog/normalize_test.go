package catalog

import (
	"slices"
	"strings"
	"testing"
)

func TestLabelKeys(t *testing.T) {
	for _, tc := range []struct{ raw, ns, name string }{
		{"comedy", "", "comedy"}, {":comedy", "", "comedy"}, {"rating:R18", "rating", "r18"},
		{"　ＡＲＴ : Straße　", "art", "strasse"}, {"ns:a:b", "ns", "a:b"},
		{"cafe\u0301", "", "café"}, {"ΟΣ", "", "οσ"},
	} {
		ns, n, err := ParseLabel(tc.raw)
		if err != nil || ns != tc.ns || n != tc.name {
			t.Errorf("ParseLabel(%q) = %q,%q,%v", tc.raw, ns, n, err)
		}
		k, err := CanonicalKey(ns, n)
		if err != nil || k != tc.ns+":"+tc.name {
			t.Errorf("CanonicalKey(%q,%q) = %q,%v", ns, n, k, err)
		}
	}
}
func TestLabelSuggestionTerms(t *testing.T) {
	for _, tc := range []struct {
		prefix, norm string
		tokens       []string
	}{
		{"  ", "", nil},
		{"Artist:AL", "artist:al", []string{"artist:al"}},
		{" ＦＥＭＡ\t big ", "fema\t big", []string{"fema", "big"}},
		{"a b c d e f g h i", "a b c d e f g h i", strings.Fields("a b c d e f g h")},
	} {
		norm, tokens := labelSuggestionTerms(tc.prefix)
		if norm != tc.norm || !slices.Equal(tokens, tc.tokens) {
			t.Errorf("labelSuggestionTerms(%q) = %q, %q; want %q, %q", tc.prefix, norm, tokens, tc.norm, tc.tokens)
		}
	}
}

func TestInvalidLabel(t *testing.T) {
	for _, s := range []string{"", ":", "ns:　", "bad：ns:name", strings.Repeat("界", 501), "a\x00b", "\xff"} {
		if _, _, err := ParseLabel(s); err == nil {
			t.Errorf("accepted label %q", s)
		}
	}
	for _, s := range []string{"a:b", "a：b", strings.Repeat("n", 129)} {
		if _, err := CanonicalKey(s, "name"); err == nil {
			t.Errorf("accepted namespace %q", s)
		}
	}
}
