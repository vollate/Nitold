// Package manifest validates the package format shared by installed and embedded plugins.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxManifest = 64 << 10
const MaxSource = 2 << 20

var ErrInvalid = errors.New("invalid plugin input")

var pluginID = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
var hostLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type Manifest struct {
	ManifestVersion int             `json:"manifestVersion"`
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description,omitempty"`
	Version         string          `json:"version"`
	SDKVersion      string          `json:"sdkVersion"`
	Entry           string          `json:"entry"`
	LoginFrom       string          `json:"loginFrom,omitempty"`
	Types           []string        `json:"types"`
	Capabilities    Capabilities    `json:"capabilities"`
	ConfigSchema    map[string]any  `json:"configSchema"`
	SecretsSchema   map[string]any  `json:"secretsSchema"`
	SecretBindings  []SecretBinding `json:"secretBindings"`
	Execution       Execution       `json:"execution"`
}
type Execution struct {
	TimeoutMs       int `json:"timeoutMs"`
	MaxHttpRequests int `json:"maxHttpRequests"`
}
type Capabilities struct {
	HTTP          *HTTPGrant   `json:"http,omitempty"`
	ArchiveRead   []string     `json:"archive.read,omitempty"`
	MetadataWrite []string     `json:"metadata.write,omitempty"`
	LabelsWrite   *LabelsGrant `json:"labels.write,omitempty"`
}

// AccessLevel summarizes declared writes; it is not a runtime authorization check.
func AccessLevel(c Capabilities) string {
	if len(c.MetadataWrite) > 0 || c.LabelsWrite != nil && (c.LabelsWrite.Add || c.LabelsWrite.Remove) {
		return "rw"
	}
	return "r"
}

type HTTPGrant struct {
	Domains []string `json:"domains"`
	Methods []string `json:"methods"`
}
type LabelsGrant struct {
	Add        bool     `json:"add"`
	Remove     bool     `json:"remove"`
	Namespaces []string `json:"namespaces"`
}
type SecretBinding struct {
	Secret     string    `json:"secret"`
	Origin     string    `json:"origin"`
	PathPrefix string    `json:"pathPrefix"`
	Inject     Injection `json:"inject"`
}
type Injection struct {
	Type   string  `json:"type"`
	Name   *string `json:"name,omitempty"`
	Prefix *string `json:"prefix,omitempty"`
}

// Validate exact (case-sensitive) keys, required properties and nullability before
// decoding. encoding/json alone silently matches folded keys and accepts null.
func shape(v any, t reflect.Type) bool {
	if v == nil {
		return false
	}
	if t.Kind() == reflect.Pointer {
		return shape(v, t.Elem())
	}
	switch t.Kind() {
	case reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		n := 0
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			k, opt, _ := strings.Cut(f.Tag.Get("json"), ",")
			x, exists := m[k]
			if !exists {
				if opt == "omitempty" {
					continue
				}
				return false
			}
			if !shape(x, f.Type) {
				return false
			}
			n++
		}
		return n == len(m)
	case reflect.Slice:
		a, ok := v.([]any)
		if !ok {
			return false
		}
		for _, x := range a {
			if !shape(x, t.Elem()) {
				return false
			}
		}
	case reflect.Map:
		_, ok := v.(map[string]any)
		return ok
	}
	return true
}

// Read one JSON value without losing duplicate keys. Otherwise Go struct merging
// and PostgreSQL jsonb's last-key-wins behavior can approve different manifests.
func uniqueValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, ErrInvalid
	}
	t, e := d.Token()
	if e != nil {
		return nil, e
	}
	switch t {
	case json.Delim('{'):
		obj := map[string]any{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return nil, e
			}
			s, ok := k.(string)
			if !ok {
				return nil, ErrInvalid
			}
			if _, ok = obj[s]; ok {
				return nil, ErrInvalid
			}
			v, e := uniqueValue(d, depth+1)
			if e != nil {
				return nil, e
			}
			obj[s] = v
		}
		_, e = d.Token()
		return obj, e
	case json.Delim('['):
		a := []any{}
		for d.More() {
			v, e := uniqueValue(d, depth+1)
			if e != nil {
				return nil, e
			}
			a = append(a, v)
		}
		_, e = d.Token()
		return a, e
	}
	return t, nil
}
func StrictShape(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, e := uniqueValue(d, 0)
	if !utf8.Valid(raw) || e != nil || d.Decode(new(any)) != io.EOF || !shape(v, reflect.TypeOf(dst).Elem()) {
		return ErrInvalid
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(dst) != nil {
		return ErrInvalid
	}
	return nil
}
func hostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, p := range strings.Split(s, ".") {
		if !hostLabel.MatchString(p) {
			return false
		}
	}
	return true
}
func list(a []string, max int, allowed ...string) bool {
	if len(a) > max {
		return false
	}
	for i, v := range a {
		if slices.Contains(a[:i], v) || (len(allowed) > 0 && !slices.Contains(allowed, v)) {
			return false
		}
	}
	return true
}
func length(s string, min, max int) bool { n := utf8.RuneCountInString(s); return n >= min && n <= max }
func (c Capabilities) Valid() bool {
	if h := c.HTTP; h != nil {
		if !list(h.Domains, 32) || !list(h.Methods, 3, "GET", "HEAD", "POST") {
			return false
		}
		for _, d := range h.Domains {
			if !hostname(d) {
				return false
			}
		}
	}
	if l := c.LabelsWrite; l != nil {
		if !list(l.Namespaces, 64) {
			return false
		}
		for _, ns := range l.Namespaces {
			if !length(ns, 0, 128) {
				return false
			}
		}
	}
	return list(c.ArchiveRead, 3, "meta", "coverThumb", "imageHash") && list(c.MetadataWrite, 4, "title", "description", "sourceUrl", "coverPageNo")
}
func bindingOrigin(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || !hostname(u.Hostname()) || s != "https://"+u.Host {
		return false
	}
	if u.Host == u.Hostname() {
		return true
	}
	p, e := strconv.ParseUint(u.Port(), 10, 16)
	return e == nil && p > 0 && u.Host == u.Hostname()+":"+u.Port()
}
func ValidateManifest(raw []byte, source string) (Manifest, error) {
	var m Manifest
	if len(raw) > MaxManifest || len(source) > MaxSource || strings.TrimSpace(source) == "" || !utf8.ValidString(source) || strings.IndexByte(source, 0) >= 0 {
		return m, ErrInvalid
	}
	if err := StrictShape(raw, &m); err != nil {
		return m, err
	}
	if m.ManifestVersion != 1 || len(m.ID) > 200 || !pluginID.MatchString(m.ID) || !length(m.Name, 1, 200) || !length(m.Version, 1, 64) || !length(m.Description, 0, 4000) || m.SDKVersion != "^1.0.0" || m.Entry != "index.js" || len(m.Types) == 0 || !list(m.Types, 5, "metadata", "tagger", "hook", "script", "login") || !m.Capabilities.Valid() || len(m.SecretBindings) > 16 || m.Execution.TimeoutMs < 1000 || m.Execution.TimeoutMs > 120000 || m.Execution.MaxHttpRequests < 0 || m.Execution.MaxHttpRequests > 30 {
		return m, ErrInvalid
	}
	if m.LoginFrom != "" && (len(m.LoginFrom) > 200 || !pluginID.MatchString(m.LoginFrom)) {
		return m, ErrInvalid
	}
	if slices.Contains(m.Types, "login") && (len(m.Types) != 1 || m.LoginFrom != "" || len(m.Capabilities.ArchiveRead) != 0 || len(m.Capabilities.MetadataWrite) != 0 || m.Capabilities.LabelsWrite != nil) {
		return m, ErrInvalid
	}
	for _, b := range m.SecretBindings {
		if !bindingOrigin(b.Origin) || !length(b.Origin, 1, 2048) || !length(b.Secret, 1, 200) || !length(b.PathPrefix, 1, 1024) || !strings.HasPrefix(b.PathPrefix, "/") {
			return m, ErrInvalid
		}
		i := b.Inject
		switch i.Type {
		case "cookie":
			if i.Name != nil || i.Prefix != nil {
				return m, ErrInvalid
			}
		case "header":
			if i.Name == nil || (*i.Name != "Authorization" && *i.Name != "X-Api-Key") || i.Prefix == nil || !length(*i.Prefix, 0, 64) {
				return m, ErrInvalid
			}
		default:
			return m, fmt.Errorf("%w: inject", ErrInvalid)
		}
	}
	return m, nil
}
