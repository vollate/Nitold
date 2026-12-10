package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestMixedDNSAnswersDenied(t *testing.T) {
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"gallery.test"}, Methods: []string{"GET"}}}
	b := HTTPBroker{Manifest: Manifest{Capabilities: g}, Grants: g, lookupIP: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("192.168.20.2")}, nil
	}}
	u, _ := url.Parse("https://gallery.test")
	if _, e := b.transport(t.Context(), u, "GET"); e != errDenied {
		t.Fatal("accepted mixed public/private DNS answer")
	}
	b.Grants.HTTP = &HTTPGrant{Domains: g.HTTP.Domains, Methods: []string{"GET", "POST"}}
	if _, e := b.transport(t.Context(), u, "POST"); e != errDenied {
		t.Fatal("grants broadened manifest methods")
	}
}
func TestRedirectUploadAndLimits(t *testing.T) {
	var leaked bool
	dest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization") != ""
		io.WriteString(w, "hello")
	}))
	defer dest.Close()
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, dest.URL, 302)
		case "/large":
			io.CopyN(w, strings.NewReader(strings.Repeat("x", maxResponse+1)), maxResponse+1)
		case "/upload":
			f, h, e := r.FormFile("image")
			if e != nil {
				t.Error(e)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if !bytes.Equal(data, []byte{0, 1, 255}) || h.Filename != "cover.jpg" || h.Header.Get("Content-Type") != "image/jpeg" {
				t.Error("bad multipart payload")
			}
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET", "POST"}}}
	name, prefix := "Authorization", "Bearer "
	b := HTTPBroker{Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 8}, SecretBindings: []SecretBinding{{Secret: "token", Origin: ts.URL, PathPrefix: "/", Inject: Injection{Type: "header", Name: &name, Prefix: &prefix}}, {Secret: "token", Origin: dest.URL, PathPrefix: "/", Inject: Injection{Type: "header", Name: &name, Prefix: &prefix}}}}, Grants: g, allowLoopbackHTTP: true, tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig, Secret: func(context.Context, SecretBinding, string, string) ([]byte, error) { return []byte("token"), nil }}
	r, e := b.Fetch(t.Context(), ts.URL+"/redirect", FetchOptions{Credentials: "plugin-bound"})
	if e != nil || r.URL != dest.URL || leaked || b.requests.Load() != 2 {
		t.Fatal("redirect scope or budget", r, e, leaked)
	}
	_, e = b.Fetch(t.Context(), ts.URL+"/upload", FetchOptions{Method: "POST", Multipart: []MultipartPart{{"image", base64.StdEncoding.EncodeToString([]byte{0, 1, 255}), true, "cover.jpg", "image/jpeg"}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.Fetch(t.Context(), ts.URL+"/large", FetchOptions{}); e == nil {
		t.Fatal("oversized response accepted")
	}
	if _, e = b.Fetch(t.Context(), ts.URL, FetchOptions{Body: strings.Repeat("x", maxRequest+1)}); e == nil {
		t.Fatal("oversized request accepted")
	}
	b.Manifest.Execution.MaxHttpRequests = int(b.requests.Load())
	if _, e = b.Fetch(t.Context(), ts.URL, FetchOptions{}); e == nil {
		t.Fatal("ignored request budget")
	}
}
func TestBoundCookieRefresh(t *testing.T) {
	var seen string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Cookie")
		w.Header().Add("Set-Cookie", "session=rotated; HttpOnly; Secure; Path=/bound")
		w.Header().Add("Set-Cookie", "foreign=ignored; Domain=other.test")
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}}
	b := HTTPBroker{Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 5}, SecretBindings: []SecretBinding{{Secret: "jar", Origin: ts.URL, PathPrefix: "/bound", Inject: Injection{Type: "cookie"}}}}, Grants: g, allowLoopbackHTTP: true, tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig, Secret: func(context.Context, SecretBinding, string, string) ([]byte, error) { return []byte("seed=abc"), nil }}
	o := FetchOptions{Credentials: "plugin-bound"}
	r, e := b.Fetch(t.Context(), ts.URL+"/bound", o)
	if e != nil || seen != "seed=abc" || r.Headers["set-cookie"] != "" {
		t.Fatal(r, seen, e)
	}
	_, e = b.Fetch(t.Context(), ts.URL+"/bound/nested", o)
	if e != nil || seen != "session=rotated; seed=abc" {
		t.Fatal(seen, e)
	}
	_, e = b.Fetch(t.Context(), ts.URL+"/outside", o)
	if e != nil || seen != "" {
		t.Fatal("out-of-scope cookie", seen, e)
	}
	raw, e := b.jars["jar"].encoded()
	if e != nil {
		t.Fatal(e)
	}
	jar, e := loadCookies(raw)
	if e != nil || jar.header(u) != "seed=abc" {
		t.Fatal("cookie path lost on reload", e)
	}
}
func TestPatchAuthority(t *testing.T) {
	_, _, m := example(t)
	g := m.Capabilities
	for _, input := range []string{`{"description":"no grant"}`, `{"addLabels":[{"namespace":"artist:group","value":"A"}]}`, `{"addLabels":[{"namespace":"rating","value":"A"}]}`, `{"removeLabels":[]}`, `{"admin":true}`, `{"title":null}`, `null`} {
		if _, _, e := validatePatch(Document(input), m.Capabilities, g, 10); e == nil {
			t.Fatal(input)
		}
	}
	g.LabelsWrite = &LabelsGrant{Add: true, Remove: true, Namespaces: []string{""}}
	for _, field := range []string{"addLabels", "removeLabels"} {
		if _, _, e := validatePatch(Document(`{"`+field+`":[{"namespace":"","value":" UnTag "}]}`), g, g, 10); e == nil {
			t.Fatal("system label allowed")
		}
	}
	if _, _, e := validatePatch(Document(`{"title":"no"}`), m.Capabilities, Capabilities{}, 10); e == nil {
		t.Fatal("ignored grants")
	}
}
