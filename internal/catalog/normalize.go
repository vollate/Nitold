// Package catalog implements catalog identity and normalization rules.
package catalog

import (
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// NormalizeKey applies the v1 identity transform; display strings stay unchanged.
func NormalizeKey(raw string) string {
	return strings.TrimSpace(cases.Fold().String(norm.NFKC.String(raw)))
}

// CanonicalKey normalizes both components and checks the schema's key constraints.
func CanonicalKey(namespace, name string) (string, error) {
	ns, n, err := labelKeys(namespace, name)
	if err != nil {
		return "", err
	}
	return ns + ":" + n, nil
}

// ParseLabel splits on the first ASCII colon. Further colons belong to the name.
func ParseLabel(raw string) (namespaceKey, nameKey string, err error) {
	ns, name, ok := strings.Cut(raw, ":")
	if !ok {
		return labelKeys("", raw)
	}
	return labelKeys(ns, name)
}

func labelKeys(ns, name string) (string, string, error) {
	if !utf8.ValidString(ns) || !utf8.ValidString(name) || strings.ContainsRune(ns+name, '\x00') {
		return "", "", errors.New("invalid label text")
	}
	ns, name = NormalizeKey(ns), NormalizeKey(name)
	if strings.Contains(ns, ":") || utf8.RuneCountInString(ns) > 128 {
		return "", "", errors.New("invalid label namespace")
	}
	if name == "" || utf8.RuneCountInString(name) > 500 {
		return "", "", errors.New("invalid label name")
	}
	return ns, name, nil
}
