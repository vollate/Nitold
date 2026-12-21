package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMixedDNSAnswersDenied(t *testing.T) {
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"gallery.test"}, Methods: []string{"GET"}}}
	b := HTTPBroker{Manifest: Manifest{Capabilities: g}, Grants: g, proxyFunc: http.ProxyURL(nil), lookupIP: func(context.Context, string, string) ([]netip.Addr, error) {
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

func TestBrokerProxy(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://direct.test/", http.StatusFound)
			return
		}
		io.WriteString(w, "through proxy")
	}))
	defer target.Close()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "example.com:443" {
			t.Error("unexpected proxy request", r.Method, r.Host)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		connects.Add(1)
		upstream, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go io.Copy(upstream, client)
		io.Copy(client, upstream)
	}))
	defer proxy.Close()
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "socks5h://127.0.0.1:1")
	t.Setenv("NO_PROXY", "direct.test")
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"example.com", "direct.test"}, Methods: []string{"GET"}}}
	var lookups []string
	b := HTTPBroker{
		Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 20}}, Grants: g,
		tlsConfig: target.Client().Transport.(*http.Transport).TLSClientConfig,
		lookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			lookups = append(lookups, host)
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		},
	}
	const base = "https://example.com"
	res, err := b.Fetch(t.Context(), base, FetchOptions{})
	if err != nil || string(res.Body) != "through proxy" || connects.Load() != 1 || len(lookups) != 0 {
		t.Fatal(res, err, connects.Load(), lookups)
	}
	// ALL_PROXY should handle the first hop, but not the NO_PROXY redirect.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", proxy.URL)
	if _, err := b.Fetch(t.Context(), base+"/redirect", FetchOptions{}); err != errDenied || len(lookups) != 1 || lookups[0] != "direct.test" {
		t.Fatal("redirect bypassed direct DNS policy", err, lookups)
	}
	for _, tc := range []struct {
		url  string
		opts FetchOptions
	}{
		{"https://blocked.test", FetchOptions{}}, {"http://example.com", FetchOptions{}},
		{base + ":8443", FetchOptions{}}, {base + ":", FetchOptions{}}, {"https://user@example.com", FetchOptions{}},
		{base, FetchOptions{Method: "POST"}},
		{base, FetchOptions{Headers: map[string]string{"pRoXy-Authorization": "blocked"}}},
		{base, FetchOptions{Headers: map[string]string{"Proxy-X": "blocked"}}},
	} {
		if _, err := b.Fetch(t.Context(), tc.url, tc.opts); err != errDenied {
			t.Error(tc, err)
		}
	}
	if connects.Load() != 2 || len(lookups) != 1 {
		t.Fatal("unexpected network access", connects.Load(), lookups)
	}
}

func TestBrokerSOCKSFallback(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	req, _ := http.NewRequest("GET", "https://gallery.test", nil)
	const want = "socks5h://127.0.0.1:1080"
	for _, key := range []string{"ALL_PROXY", "all_proxy"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("ALL_PROXY", "")
			t.Setenv("all_proxy", "")
			t.Setenv(key, want)
			proxy, err := brokerProxyFromEnvironment(req)
			if err != nil || proxy == nil || proxy.String() != want {
				t.Fatalf("got proxy %v, %v; want %s", proxy, err, want)
			}
		})
	}
}

func TestBrokerDNSErrors(t *testing.T) {
	t.Setenv("NO_PROXY", "gallery.test")
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"gallery.test"}, Methods: []string{"GET"}}}
	b := HTTPBroker{Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 3}}, Grants: g}
	for _, tc := range []struct {
		err     error
		timeout bool
	}{
		{context.DeadlineExceeded, true},
		{&net.DNSError{Err: "resolver timed out", IsTimeout: true}, true},
		{&net.DNSError{Err: "resolver unavailable"}, false},
	} {
		b.lookupIP = func(context.Context, string, string) ([]netip.Addr, error) { return nil, tc.err }
		_, err := b.Fetch(t.Context(), "https://gallery.test", FetchOptions{})
		if !errors.Is(err, errTransport) || errors.Is(err, context.DeadlineExceeded) != tc.timeout || strings.Contains(err.Error(), "resolver") {
			t.Errorf("lookup %v: got %v", tc.err, err)
		}
	}
}

func TestBrokerTransportErrors(t *testing.T) {
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"gallery.test"}, Methods: []string{"GET"}}}
	b := HTTPBroker{Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 5}}, Grants: g}
	const target = "https://gallery.test"
	for _, fn := range []func(*http.Request) (*url.URL, error){
		func(*http.Request) (*url.URL, error) { return nil, errors.New("sensitive proxy error") },
		http.ProxyURL(&url.URL{Scheme: "ftp"}),
	} {
		b.proxyFunc = fn
		if _, err := b.Fetch(t.Context(), target, FetchOptions{}); err != errTransport {
			t.Error(err)
		}
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	b.proxyFunc = http.ProxyURL(u)
	if _, err := b.Fetch(t.Context(), target, FetchOptions{}); err != errTransport {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	if _, err := b.Fetch(ctx, target, FetchOptions{}); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errTransport) {
		t.Error(err)
	}
}

func TestBrokerBodyErrors(t *testing.T) {
	var flushed atomic.Bool
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		io.WriteString(w, "partial")
		if r.URL.Path == "/stall" {
			w.(http.Flusher).Flush()
			flushed.Store(true)
			<-r.Context().Done()
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}}
	b := HTTPBroker{
		Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 2}}, Grants: g,
		allowLoopbackHTTP: true, proxyFunc: http.ProxyURL(nil), tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
	}
	if _, err := b.Fetch(t.Context(), ts.URL+"/truncated", FetchOptions{}); err != errTransport {
		t.Fatalf("truncated body: %v", err)
	}
	_, err := b.Fetch(t.Context(), ts.URL+"/stall", FetchOptions{TimeoutMs: 500})
	if !flushed.Load() || !errors.Is(err, errTransport) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled body: %v (flushed: %v)", err, flushed.Load())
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
	b.proxyFunc = http.ProxyURL(nil)
	r, e := b.Fetch(t.Context(), ts.URL+"/redirect", FetchOptions{Credentials: "plugin-bound"})
	if e != nil || r.URL != dest.URL || leaked || b.requests.Load() != 2 {
		t.Fatal("redirect scope or budget", r, e, leaked)
	}
	_, e = b.Fetch(t.Context(), ts.URL+"/upload", FetchOptions{Method: "POST", Multipart: []MultipartPart{{"image", base64.StdEncoding.EncodeToString([]byte{0, 1, 255}), true, "cover.jpg", "image/jpeg"}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.Fetch(t.Context(), ts.URL+"/large", FetchOptions{}); e != ErrInvalid {
		t.Fatal("oversized response:", e)
	}
	if _, e = b.Fetch(t.Context(), ts.URL, FetchOptions{Body: strings.Repeat("x", maxRequest+1)}); e == nil {
		t.Fatal("oversized request accepted")
	}
	b.Manifest.Execution.MaxHttpRequests = int(b.requests.Load())
	if _, e = b.Fetch(t.Context(), ts.URL, FetchOptions{}); e == nil {
		t.Fatal("ignored request budget")
	}
}
func TestEHCookieScopeAndExpiry(t *testing.T) {
	jar, err := loadCookies([]byte("session=seed; "))
	if err != nil {
		t.Fatal(err)
	}
	ex, _ := url.Parse("https://exhentai.org/")
	eh, _ := url.Parse("https://e-hentai.org/")
	if jar.header(ex) != "session=seed" {
		t.Fatal("failed to seed bound host")
	}
	if err := jar.update(ex, []*http.Cookie{
		{Name: "session", Value: "seed", Domain: ".ExHentai.org"},
		{Name: "other", Value: "bad", Domain: ".e-hentai.org"},
	}); err != nil || jar.dirty {
		t.Fatal("unnecessary vault update", err)
	}
	if err := jar.update(ex, []*http.Cookie{{Name: "session", Value: "next", Domain: ".ExHentai.org"}}); err != nil || !jar.dirty || jar.header(ex) != "session=next" || jar.header(eh) != "session=seed" {
		t.Fatal("incorrect update scope", err)
	}
	if err := jar.update(ex, []*http.Cookie{{Name: "session", MaxAge: -1}}); err != nil {
		t.Fatal(err)
	}
	raw, err := jar.encoded()
	if err != nil {
		t.Fatal(err)
	}
	jar, err = loadCookies(raw)
	if err != nil || jar.header(ex) != "" || jar.header(eh) != "session=seed" {
		t.Fatal("expired cookie restored or unrelated host affected", err)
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
	b.proxyFunc = http.ProxyURL(nil)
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
