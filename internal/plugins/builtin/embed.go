// Package builtin contains the versioned, embedded plugin packages.
package builtin

import (
	"embed"
	"encoding/json"
	"io/fs"
	"strings"

	"nitold/internal/plugins/manifest"
)

//go:embed */plugin.json */index.js
var packages embed.FS

type Builtin struct {
	Name     string
	Manifest json.RawMessage
	Source   string
	Parsed   manifest.Manifest
}

func Read(name string) (Builtin, error) {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") {
		return Builtin{}, manifest.ErrInvalid
	}
	raw, err := packages.ReadFile(name + "/plugin.json")
	if err != nil {
		return Builtin{}, manifest.ErrInvalid
	}
	src, err := packages.ReadFile(name + "/index.js")
	if err != nil {
		return Builtin{}, err
	}
	source := string(src)
	parsed, err := manifest.ValidateManifest(raw, source)
	if err != nil {
		return Builtin{}, err
	}
	return Builtin{name, raw, source, parsed}, nil
}

func List() ([]Builtin, error) {
	dirs, err := packages.ReadDir(".") // embed.FS returns entries sorted by name.
	if err != nil {
		return nil, err
	}
	items := make([]Builtin, 0, len(dirs))
	for _, dir := range dirs {
		b, err := Read(dir.Name())
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return items, nil
}
