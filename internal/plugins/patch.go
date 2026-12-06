package plugins

import (
	"encoding/json"
	"nitold/internal/catalog"
	"slices"
	"strings"
)

type Label struct {
	Namespace string `json:"namespace"`
	Value     string `json:"value"`
}
type Diff struct {
	Before map[string]any `json:"before"`
	Patch  Document       `json:"patch"`
}

func validatePatch(raw Document, manifest, grants Capabilities, pages int) (in catalog.UpdateArchiveInput, clearCover bool, err error) {
	var fields map[string]Document
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return in, false, ErrInvalid
	}
	for k, v := range fields {
		null := string(v) == "null"
		switch k {
		case "title", "description", "sourceUrl", "coverPageNo":
			if !slices.Contains(manifest.MetadataWrite, k) || !slices.Contains(grants.MetadataWrite, k) {
				return in, false, errDenied
			}
			if k == "coverPageNo" {
				if null {
					clearCover = true
				} else if json.Unmarshal(v, &in.CoverPageNo) != nil {
					return in, false, ErrInvalid
				}
				continue
			}
			var text string
			if (null && k == "title") || json.Unmarshal(v, &text) != nil {
				return in, false, ErrInvalid
			}
			switch k {
			case "title":
				in.Title = &text
			case "description":
				in.Description = &text
			case "sourceUrl":
				in.SourceURL = &text
			}
		case "addLabels", "removeLabels":
			var labels []Label
			if strictShape(v, &labels) != nil || len(labels) > 256 {
				return in, false, ErrInvalid
			}
			for _, l := range []*LabelsGrant{manifest.LabelsWrite, grants.LabelsWrite} {
				if l == nil || k == "addLabels" && !l.Add || k == "removeLabels" && !l.Remove {
					return in, false, errDenied
				}
				for _, tag := range labels {
					key, e := catalog.CanonicalKey(tag.Namespace, tag.Value)
					if e != nil || key == ":untag" || strings.Contains(tag.Namespace, ":") || !slices.Contains(l.Namespaces, tag.Namespace) {
						return in, false, errDenied
					}
				}
			}
			for _, tag := range labels {
				v := tag.Namespace + ":" + tag.Value
				if k == "addLabels" {
					in.AddLabels = append(in.AddLabels, v)
				} else {
					in.RemoveLabels = append(in.RemoveLabels, v)
				}
			}
		default:
			return in, false, ErrInvalid
		}
	}
	return in, clearCover, catalog.ValidatePatch(in, pages)
}
