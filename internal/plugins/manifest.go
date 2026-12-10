// Package plugins coordinates untrusted JS handlers. Only Go holds grants and credentials.
package plugins

import (
	"errors"
	"nitold/internal/plugins/manifest"
	"unicode/utf8"
)

type Manifest = manifest.Manifest
type Execution = manifest.Execution
type Capabilities = manifest.Capabilities
type HTTPGrant = manifest.HTTPGrant
type LabelsGrant = manifest.LabelsGrant
type SecretBinding = manifest.SecretBinding
type Injection = manifest.Injection

const maxManifest = manifest.MaxManifest
const maxSource = manifest.MaxSource

var ErrInvalid = manifest.ErrInvalid
var ErrConflict = errors.New("plugin version conflict")

func AccessLevel(c Capabilities) string { return manifest.AccessLevel(c) }

func ValidateManifest(raw []byte, source string) (Manifest, error) {
	return manifest.ValidateManifest(raw, source)
}
func strictShape(raw []byte, dst any) error { return manifest.StrictShape(raw, dst) }
func length(s string, min, max int) bool    { n := utf8.RuneCountInString(s); return n >= min && n <= max }
