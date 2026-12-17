// Package manifest validates the package format shared by installed and embedded plugins.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
	InputSchema     map[string]any  `json:"inputSchema,omitempty"`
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
	return list(c.ArchiveRead, 4, "meta", "coverThumb", "imageHash", "coverSha1") && list(c.MetadataWrite, 4, "title", "description", "sourceUrl", "coverPageNo")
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

// InputScalar returns a comparable JSON scalar, or nil for a type mismatch.
// Manifest numbers are json.Number, while HTTP input uses float64.
func InputScalar(kind string, value any) any {
	switch kind {
	case "string":
		if s, ok := value.(string); ok {
			return s
		}
	case "boolean":
		if b, ok := value.(bool); ok {
			return b
		}
	case "number", "integer":
		var n float64
		switch v := value.(type) {
		case json.Number:
			var err error
			if n, err = v.Float64(); err != nil {
				return nil
			}
		case float64:
			n = v
		case int:
			n = float64(v)
		case int64:
			n = float64(v)
		default:
			return nil
		}
		if !math.IsNaN(n) && !math.IsInf(n, 0) && (kind == "number" || math.Trunc(n) == n) {
			return n
		}
	}
	return nil
}

func inputKeys(schema map[string]any, allowed ...string) bool {
	for key, value := range schema {
		switch key {
		case "title", "description":
			text, ok := value.(string)
			if !ok || !length(text, 0, 1024) || key == "title" && !length(text, 0, 128) {
				return false
			}
		default:
			if !slices.Contains(allowed, key) {
				return false
			}
		}
	}
	return true
}

func validInputSchema(schema map[string]any) bool {
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) > 32 || schema["type"] != "object" || !inputKeys(schema, "type", "properties", "required", "additionalProperties") {
		return false
	}
	if extra, exists := schema["additionalProperties"]; exists && extra != false {
		return false
	}
	if raw, exists := schema["required"]; exists {
		required, ok := raw.([]any)
		if !ok || len(required) > len(props) {
			return false
		}
		seen := map[string]bool{}
		for _, key := range required {
			name, ok := key.(string)
			if !ok || props[name] == nil || seen[name] {
				return false
			}
			seen[name] = true
		}
	}
	for name, raw := range props {
		prop, ok := raw.(map[string]any)
		if !ok || !length(name, 1, 64) || strings.TrimSpace(name) != name || name == "$ref" || !inputKeys(prop, "type", "enum") {
			return false
		}
		kind, _ := prop["type"].(string)
		switch kind {
		case "string", "boolean", "integer", "number":
		default:
			return false
		}
		if raw, exists := prop["enum"]; exists {
			values, ok := raw.([]any)
			if !ok || len(values) == 0 || len(values) > 64 {
				return false
			}
			seen := map[any]bool{}
			for _, value := range values {
				v := InputScalar(kind, value)
				if v == nil || seen[v] || kind == "string" && !length(v.(string), 0, 1024) {
					return false
				}
				seen[v] = true
			}
		}
	}
	return true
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
	if m.InputSchema != nil && !validInputSchema(m.InputSchema) {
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
