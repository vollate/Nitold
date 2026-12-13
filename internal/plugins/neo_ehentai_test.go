package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"nitold/internal/plugins/builtin"
)

func TestNeoEHentaiLegacyURLInput(t *testing.T) {
	schemas, err := legacyBuiltinInputs()
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{
		"bef95a16da26a45ae2468316c8a88beca1412a35985a64e99b586d88dd69b4a5", // 077f055
		"a4dc6535e90c222d79284f452fa828796ee32300bd5efcc45ebe159890adb7d5", // before gdata diagnostics
	} {
		props, _ := schemas[hash]["properties"].(map[string]any)
		if props["url"] == nil {
			t.Fatal("lost legacy URL input", hash)
		}
	}
}

func TestNeoEHentaiGdataWarning(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	pkg, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	in := Invocation{Source: pkg.Source, TimeoutMs: 5000, Context: map[string]any{
		"config": struct{}{}, "input": map[string]string{"url": "1/a"},
	}}
	for _, tc := range []struct {
		err    error
		suffix string
	}{{errTransport, ": broker transport failed"}, {nil, ""}} {
		var b invocationBroker
		_, err := NewRunner("deno", "").Run(t.Context(), in, func(ctx context.Context, method string, raw Document) (any, error) {
			if method == "http.fetch" {
				return HttpResult{Status: 200, Body: []byte("private response")}, tc.err
			}
			return b.handle(ctx, method, raw)
		})
		var log struct{ Level, Message string }
		if err != nil || len(b.logs) != 1 || json.Unmarshal(b.logs[0], &log) != nil || log.Level != "warn" || log.Message != "E-Hentai gdata metadata unavailable"+tc.suffix {
			t.Fatal(err, log)
		}
	}
}

func TestNeoEHentaiHTTPEncoding(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	pkg, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the real HTML search, broker, framed IPC, r.text(), r.json()
	// and patch validation. Only the remote endpoints are substituted.
	for _, tc := range []struct{ wire, want string }{
		{`\u4e2d`, "中"},
		{"横声在中央", "横声在中央"},
		{"桜声", "桜声"},
		{"한글", "한글"},
		{"Café Müller Björk", "Café Müller Björk"},
		{`æ¡\u009cå£°`, "桜声"},
		{`\täºº\r\n`, "人"},
		{`ã\u0083©ã\u0083¼ã\u0083¡ã\u0083³`, "ラーメン"},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=UTF-8")
				if r.Method == "GET" {
					if r.URL.Query().Get("f_search") != "桜声" {
						t.Error("bad search query", r.URL)
					}
					fmt.Fprint(w, `<a href="/g/1/a/">Other</a><a href="/g/2/b/">桜声</a>`)
					return
				}
				var req struct{ GIDList json.RawMessage }
				if json.NewDecoder(r.Body).Decode(&req) != nil || string(req.GIDList) != `[[2,"b"]]` {
					t.Error("wrong gallery selected", string(req.GIDList))
				}
				fmt.Fprintf(w, `{"gmetadata":[{"title_jpn":"桜 &amp; 声","tags":["artist:猫"],"uploader":"%s"}]}`, tc.wire)
			}))
			defer ts.Close()
			local, _ := url.Parse(ts.URL)
			m := pkg.Parsed
			m.Capabilities.HTTP = &HTTPGrant{Domains: []string{local.Hostname()}, Methods: []string{"GET", "POST"}}
			broker := invocationBroker{HTTPBroker: HTTPBroker{
				Manifest: m, Grants: m.Capabilities, allowLoopbackHTTP: true, proxyFunc: http.ProxyURL(nil),
				tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
			}}
			route := strings.NewReplacer("https://e-hentai.org/", ts.URL+"/", "https://api.e-hentai.org/", ts.URL+"/")
			handle := func(ctx context.Context, method string, params Document) (any, error) {
				if method == "archive.getMeta" {
					return archiveMeta{Title: "桜声"}, nil
				}
				return broker.handle(ctx, method, Document(route.Replace(string(params))))
			}
			in := Invocation{Source: pkg.Source, TimeoutMs: 5000, Context: map[string]any{
				"config": map[string]bool{"useJapaneseTitle": true}, "input": struct{}{},
			}}
			raw, err := NewRunner("deno", "").Run(t.Context(), in, handle)
			if err != nil {
				t.Fatal(err)
			}
			patch, _, err := validatePatch(raw, m.Capabilities, m.Capabilities, 1)
			if err != nil || patch.Title == nil || *patch.Title != "桜 & 声" || !slices.Contains(patch.AddLabels, "artist:猫") || !slices.Contains(patch.AddLabels, "uploader:"+tc.want) {
				t.Fatal(string(raw), err)
			}
		})
	}
}
