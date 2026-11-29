package web

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedRoutes(t *testing.T) {
	assets, err := fs.Glob(build, "dist/assets/*.js")
	if err != nil || len(assets) == 0 {
		t.Fatal("missing production assets", err)
	}
	for _, tc := range []struct {
		path   string
		status int
		cache  string
	}{
		{"/", 200, "no-cache"}, {"/login", 200, "no-cache"}, {"/read/abc", 200, "no-cache"}, {"/admin", 200, "no-cache"}, {strings.TrimPrefix(assets[0], "dist"), 200, "public, max-age=31536000, immutable"}, {"/assets/missing.js", 404, ""}, {"/api/v1/auth/me", 404, ""}, {"/media/v1/archives/a/cover", 404, ""}, {"/../index.html", 404, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			Handler().ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
			if w.Code != tc.status || w.Header().Get("Cache-Control") != tc.cache {
				t.Fatalf("%d %q", w.Code, w.Header().Get("Cache-Control"))
			}
			if tc.cache == "no-cache" && !strings.Contains(w.Body.String(), `<div id="root">`) {
				t.Fatal("not SPA shell")
			}
		})
	}
}
