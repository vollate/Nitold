// Package web serves the Quic-Image browser application and its bundled assets.
package web

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var build embed.FS

func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		section, _, _ := strings.Cut(name, "/")
		if section == "api" || section == "media" || (name != "" && !fs.ValidPath(strings.TrimSuffix(name, "/"))) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", 405)
			return
		}
		cache := "no-cache"
		if name == "" || (section != "assets" && path.Ext(name) == "") {
			name = "index.html"
		}
		f, err := build.Open("dist/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		file, ok := f.(io.ReadSeeker)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if section == "assets" {
			cache = "public, max-age=31536000, immutable"
		}
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, time.Time{}, file)
	})
}
