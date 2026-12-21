package plugins

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"nitold/internal/jobs"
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

type neoLookupLog struct {
	Level, Message string
	Fields         struct{ Stage, Event, Code string }
}

func TestNeoEHentaiGdataFailure(t *testing.T) {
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
		detail, code, body string
		status             int
		err                error
	}{
		{"network_error", "network_error", "", 0, errTransport},
		{"network_timeout", "timeout", "", 0, context.DeadlineExceeded},
		{"invalid_json", "parse_error", "fixture-private-response", 200, nil},
		{"gallery_error", "upstream_error", `{"gmetadata":[{"error":"fixture-private-response"}]}`, 200, nil},
		{"access_denied", "auth_failed", "fixture-private-response", 403, nil},
	} {
		t.Run(tc.detail, func(t *testing.T) {
			var b invocationBroker
			requests := 0
			_, err := NewRunner("deno", "").Run(t.Context(), in, func(ctx context.Context, method string, raw Document) (any, error) {
				if method == "http.fetch" {
					requests++
					return HttpResult{Status: tc.status, Body: []byte(tc.body)}, tc.err
				}
				return b.handle(ctx, method, raw)
			})
			if !errors.Is(err, errExecution) || runErrorCode(err) != tc.code || requests != 1 || len(b.logs) != 3 {
				t.Fatalf("execution=%v, requests=%d, logs=%d", err, requests, len(b.logs))
			}
			var log neoLookupLog
			// The JS logger returns before its RPC resolves. In particular the
			// final error must be delivered before the harness sends "failed".
			last := b.logs[len(b.logs)-1]
			if json.Unmarshal(last, &log) != nil || log.Level != "error" || log.Fields.Stage != "gdata" || log.Fields.Event != "error" || log.Fields.Code != tc.detail {
				t.Fatal("missing final diagnostic")
			}
			for _, l := range b.logs {
				if strings.Contains(string(l), "fixture-private-response") || strings.Contains(string(l), "1/a") {
					t.Fatal("diagnostic leaked response or token")
				}
			}
		})
	}
}

func TestNeoEHentaiRejectedLogin(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	pkg, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		http.SetCookie(w, &http.Cookie{Name: "igneous", Value: "mystery", Path: "/"})
		fmt.Fprint(w, `<div class="itg"><p>No hits found</p></div>`)
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	m := pkg.Parsed
	m.Capabilities.HTTP = &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}
	m.SecretBindings[0].Origin = ts.URL
	b := invocationBroker{HTTPBroker: HTTPBroker{
		Manifest: m, Grants: m.Capabilities, allowLoopbackHTTP: true, proxyFunc: http.ProxyURL(nil),
		tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
		Secret: func(context.Context, SecretBinding, string, string) ([]byte, error) {
			return []byte("igneous=mock-session"), nil
		},
	}}
	in := Invocation{Source: pkg.Source, TimeoutMs: 5000, Context: map[string]any{
		"config": map[string]any{"useExhentai": true, "languageFilter": "english"},
	}}
	_, err = NewRunner("deno", "").Run(t.Context(), in, func(ctx context.Context, method string, raw Document) (any, error) {
		switch method {
		case "archive.getMeta":
			return archiveMeta{Title: "Synthetic title"}, nil
		case "http.fetch":
			raw = Document(strings.Replace(string(raw), "https://exhentai.org/", ts.URL+"/", 1))
		}
		return b.handle(ctx, method, raw)
	})
	var last neoLookupLog
	if runErrorCode(err) != "auth_failed" || b.httpFailure != "auth_failed" || b.requests.Load() != 1 ||
		len(b.logs) == 0 || json.Unmarshal(b.logs[len(b.logs)-1], &last) != nil || last.Fields.Code != "authentication_required" {
		t.Fatal("login denial must fail without a language retry")
	}
	jar := b.jars["eh_cookie"]
	if jar == nil || jar.dirty {
		t.Fatal("login rejection must not refresh the stored cookie")
	}
}

func TestNeoEHentaiExpiredLogin(t *testing.T) {
	pkg, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	const seed = "ipb_member_id=mock; ipb_pass_hash=mock; star=preference"
	if missingEHLogin(seed, seed) || !missingEHLogin(seed, "star=preference; ipb_member_id=mock") || !missingEHLogin(seed, "") {
		t.Fatal("lost account cookies must not silently authenticate with preference cookies")
	}
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://forums.e-hentai.org/index.php?act=Login", http.StatusFound)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "ipb_pass_hash", MaxAge: -1, Path: "/"})
		fmt.Fprint(w, `<p>No results</p>`)
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	m := pkg.Parsed
	m.Capabilities.HTTP = &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}
	m.SecretBindings[0].Origin = ts.URL
	for _, path := range []string{"/redirect", "/expired"} {
		b := HTTPBroker{
			Manifest: m, Grants: m.Capabilities, allowLoopbackHTTP: true, proxyFunc: http.ProxyURL(nil),
			tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
			Secret:    func(context.Context, SecretBinding, string, string) ([]byte, error) { return []byte(seed), nil },
		}
		if _, err := b.Fetch(t.Context(), ts.URL+path, FetchOptions{Credentials: "plugin-bound"}); !errors.Is(err, errCredential) || b.requests.Load() != 1 {
			t.Fatal(path, err)
		}
	}
}

func TestNeoEHentaiSearchFallback(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	pkg, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	in := Invocation{Source: pkg.Source, TimeoutMs: 5000, Context: map[string]any{
		"config": map[string]any{"useExhentai": true, "languageFilter": "Chinese", "useCoverSearch": true, "searchByCoverFirst": false, "allowCoverUpload": true}, "loginLinked": true,
	}}
	var b invocationBroker
	const warning = `<div class=searchwarn data-test="&#X26;">You provided too many keywords: private-query</div>`
	var calls int
	patch, err := NewRunner("deno", "").Run(t.Context(), in, func(ctx context.Context, method string, raw Document) (any, error) {
		switch method {
		case "archive.getMeta":
			return archiveMeta{Title: "4054630 (Pixiv) emoji - vveltall2 (81143220)"}, nil
		case "archive.readCoverSha1":
			return strings.Repeat("f", 40), nil
		case "archive.readCoverThumb":
			return map[string]any{"bytes": []byte("sample"), "mime": "image/jpeg"}, nil
		case "http.fetch":
			var req struct {
				URL     string
				Options FetchOptions
			}
			if json.Unmarshal(raw, &req) != nil || req.Options.Credentials != "plugin-bound" {
				return nil, errDenied
			}
			u, e := url.Parse(req.URL)
			if e != nil || u.Hostname() != "exhentai.org" || strings.Contains(u.Query().Get("f_search"), " - ") {
				return nil, errDenied
			}
			calls++
			body := "<section>No unfiltered results in this page range.</section>"
			switch calls {
			case 1:
				body = warning
			case 4:
				if !u.Query().Has("f_shash") {
					return nil, errDenied
				}
			case 5:
				if len(req.Options.Multipart) == 0 {
					return nil, errDenied
				}
			}
			return HttpResult{Status: 200, URL: req.URL, Headers: map[string]string{"content-type": "text/html; other=private-header"}, Body: []byte(body)}, nil
		}
		return b.handle(ctx, method, raw)
	})
	logs, _ := json.Marshal(b.safeLogs())
	if err != nil || calls != 5 || string(patch) != "{}" || !strings.Contains(string(logs), `"reason":"search_warning"`) || !strings.Contains(string(logs), fmt.Sprintf(`"bodyBytes":%d`, len(warning))) || !strings.Contains(string(logs), `"event":"no_match"`) || strings.Contains(string(logs), "private-") || strings.Contains(string(logs), "vveltall2") {
		t.Fatalf("unexpected outcome: %s %v (%d requests) %s", patch, err, calls, logs)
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
					if r.Header.Get("Accept-Encoding") != "gzip" || !strings.Contains(r.Header.Get("Accept"), "text/html") || !strings.Contains(r.UserAgent(), "Nitold") {
						t.Error("missing negotiation headers")
					}
					if r.URL.Path == "/results" {
						if r.Header.Get("Cookie") != "session=renewed" {
							t.Error("redirect lost refreshed cookie")
						}
						w.Header().Set("Content-Encoding", "gzip")
						gz := gzip.NewWriter(w)
						fmt.Fprint(gz, `<a href="/g/1/a/"><div class="glink">Other &#X26; &AMP;</div></a><a href="/g/2/b/"><div class="glink">桜声</div></a>`)
						gz.Close()
						return
					}
					if r.URL.RawQuery != "advsearch=1&f_sfu=on&f_sft=on&f_sfl=on&f_search=%E6%A1%9C%E5%A3%B0+language%3Achinese" {
						t.Error("bad search query")
					}
					if r.Header.Get("Cookie") != "session=fixture" {
						t.Error("linked E-Hentai search was anonymous")
					}
					http.SetCookie(w, &http.Cookie{Name: "session", Value: "renewed", Path: "/"})
					http.Redirect(w, r, "/results", http.StatusFound)
					return
				}
				if r.URL.Path != "/api.php" || r.Header.Get("Cookie") != "" {
					t.Error("unexpected API path or credentials")
				}
				w.Header().Set("Content-Type", "application/json")
				var req struct{ GIDList json.RawMessage }
				if json.NewDecoder(r.Body).Decode(&req) != nil || string(req.GIDList) != `[[1,"a"]]` {
					t.Error("wrong gallery selected")
				}
				fmt.Fprintf(w, `{"gmetadata":[{"title_jpn":"桜 &amp; 声","tags":["artist:猫"],"uploader":"%s"}]}`, tc.wire)
			}))
			defer ts.Close()
			local, _ := url.Parse(ts.URL)
			m := pkg.Parsed
			m.SecretBindings = slices.Clone(m.SecretBindings)
			for i, binding := range m.SecretBindings {
				if binding.Origin == "https://e-hentai.org" {
					m.SecretBindings[i].Origin = ts.URL
				}
			}
			m.Capabilities.HTTP = &HTTPGrant{Domains: []string{local.Hostname()}, Methods: []string{"GET", "POST"}}
			broker := invocationBroker{HTTPBroker: HTTPBroker{
				Manifest: m, Grants: m.Capabilities, allowLoopbackHTTP: true, proxyFunc: http.ProxyURL(nil),
				tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
				Secret: func(context.Context, SecretBinding, string, string) ([]byte, error) {
					return []byte("session=fixture"), nil
				},
			}}
			handle := func(ctx context.Context, method string, params Document) (any, error) {
				switch method {
				case "archive.getMeta":
					return archiveMeta{Title: "桜声"}, nil
				case "http.fetch":
					result, err := broker.handle(ctx, method, Document(strings.Replace(string(params), "https://e-hentai.org/", ts.URL+"/", 1)))
					if err != nil {
						return nil, err
					}
					r := result.(HttpResult)
					r.URL = strings.Replace(r.URL, ts.URL+"/", "https://e-hentai.org/", 1)
					return r, nil
				default:
					return broker.handle(ctx, method, params)
				}
			}
			in := Invocation{Source: pkg.Source, TimeoutMs: 5000, Context: map[string]any{
				"config": map[string]any{"useJapaneseTitle": true, "languageFilter": "chinese"}, "input": struct{}{}, "loginLinked": true,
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

// Use a local database and the real worker path. Both outcomes are offline:
// the success has nothing to search, and the failure lacks an HTTP grant.
func TestNeoEHentaiResyncAndBatchLogs(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	ctx := t.Context()
	s, admin := loginService(t)
	s.jobs = jobs.NewStore(s.pool, nil)
	b, err := builtin.Read("neo-ehentai")
	if err != nil {
		t.Fatal(err)
	}
	priorManifest := b.Parsed
	// Model previous permissions, including the legacy API host. Replace only
	// the fixture source, not the embedded release or actual user configs.
	priorManifest.Capabilities.HTTP = &HTTPGrant{Domains: []string{"e-hentai.org", "exhentai.org", "api.e-hentai.org", "upld.e-hentai.org"}, Methods: []string{"GET", "POST"}}
	prior, err := json.Marshal(priorManifest)
	if err != nil {
		t.Fatal(err)
	}
	const oldSource = "export default () => ({})"
	old, err := s.Install(ctx, admin, prior, oldSource)
	if err != nil {
		t.Fatal(err)
	}
	pluginID := docID(t, old)
	cfg, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: pluginID, Name: "legacy config", Enabled: true,
		Config: Document(`{"useCoverSearch":false,"languageFilter":"english"}`), Grants: Document(`{"archive.read":["meta"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	configID := docID(t, cfg)
	if err := s.SeedBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	if err := s.pool.QueryRow(ctx, `select entry_source=$2 from qi.js_plugins where id=$1`, pluginID, oldSource).Scan(&preserved); err != nil || !preserved {
		t.Fatal("startup unexpectedly replaced the prior package", err)
	}
	updated, err := s.InstallBuiltin(ctx, admin, b.Name)
	if err != nil || docID(t, updated) != pluginID {
		t.Fatal("resync must refresh the existing package", err)
	}
	if err := s.pool.QueryRow(ctx, `select enabled and config->>'languageFilter'='english' and grants='{"archive.read":["meta"]}'::jsonb and plugin_id=$2 from qi.plugin_configs where id=$1`, configID, pluginID).Scan(&preserved); err != nil || !preserved {
		t.Fatal("resync lost config or broadened grants", err)
	}

	archiveID := pluginTestArchive(t, s)
	for _, tc := range []struct {
		title, status, event, code string
	}{
		{"---", "succeeded", "no_match", ""},
		{"Local fixture", "failed", "error", "request_denied"},
	} {
		if _, err := s.pool.Exec(ctx, `update qi.archives set title=$1,title_sort=$1 where id=$2`, tc.title, archiveID); err != nil {
			t.Fatal(err)
		}
		queued, err := s.EnqueueBatch(ctx, admin, BatchInput{ConfigID: configID, ArchiveIDs: []uuid.UUID{archiveID}})
		if err != nil {
			t.Fatal(err)
		}
		j, err := s.jobs.Claim(ctx, uuid.New(), time.Minute)
		if err != nil || j == nil || j.ID != docID(t, queued) {
			t.Fatal("batch claim failed", err)
		}
		_, err = s.HandleBatch(ctx, *j, func(float64) {})
		if (tc.status == "failed" && !errors.Is(err, errExecution)) || (tc.status != "failed" && err != nil) {
			t.Fatal("unexpected batch result", err)
		}
		rows, err := s.ListRuns(ctx, admin, RunFilter{JobID: &j.ID, Limit: 200})
		if err != nil || len(rows) != 1 {
			t.Fatal("missing run for job", err)
		}
		var run struct {
			Status      string
			ApplyStatus string  `json:"apply_status"`
			ErrorCode   *string `json:"error_code"`
			Changed     *bool
			Logs        []neoLookupLog
		}
		if json.Unmarshal(rows[0], &run) != nil || run.Status != tc.status || run.ApplyStatus != "none" || len(run.Logs) == 0 {
			t.Fatal("missing durable batch run diagnostics")
		}
		if tc.status == "failed" && (run.ErrorCode == nil || *run.ErrorCode != "permission_denied") ||
			tc.status == "succeeded" && (run.ErrorCode != nil || run.Changed == nil || *run.Changed) {
			t.Fatal("bad failure classification or unchanged status")
		}
		last := run.Logs[len(run.Logs)-1]
		if last.Fields.Event != tc.event || last.Fields.Code != tc.code {
			t.Fatal("missing terminal lookup event in persisted logs")
		}
	}
}
