package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"nitold/internal/auth"
	"nitold/internal/catalog"
	"nitold/internal/config"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func example(t *testing.T) (Document, string, Manifest) {
	t.Helper()
	m, src, e := readDev("../../sdk/plugin/examples", "title-tagger")
	if e != nil {
		t.Fatal(e)
	}
	v, e := ValidateManifest(m, src)
	if e != nil {
		t.Fatal(e)
	}
	return m, src, v
}
func TestManifest(t *testing.T) {
	raw, src, _ := example(t)
	for _, r := range [][2]string{{`"manifestVersion": 1`, `"manifestVersion": 1,"x":true`}, {`"id":`, `"ID":`}, {`"maxHttpRequests": 0`, `"maxHttpRequests": null`}, {`"archive.read":`, `"http":{"methods":["GET"],"domains":["*.test"]},"archive.read":`}, {`"metadata", "tagger"`, `"metadata", "metadata"`}, {`"add": true,`, ``}} {
		bad := strings.Replace(string(raw), r[0], r[1], 1)
		if _, e := ValidateManifest([]byte(bad), src); e == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, data := range []Document{nil, append(bytes.Clone(raw), '!'), bytes.Repeat([]byte{' '}, maxManifest+1)} {
		if _, e := ValidateManifest(data, src); e == nil {
			t.Fatal("accepted malformed manifest")
		}
	}
	if _, e := ValidateManifest(raw, ""); e == nil {
		t.Fatal("empty source")
	}
	if _, _, e := readDev("../../sdk/plugin/examples", ".."); e == nil {
		t.Fatal("dev traversal")
	}
	root := t.TempDir()
	os.Symlink(t.TempDir(), filepath.Join(root, "escape"))
	if _, _, e := readDev(root, "escape"); e == nil {
		t.Fatal("dev symlink escaped root")
	}
}
func TestEnvelope(t *testing.T) {
	v := Vault{random(32)}
	id := uuid.New()
	ad := aad(id, "cookie", 2)
	b, e := v.seal([]byte("secret"), ad)
	if e != nil || len(b.Wrapped) != 48 || len(b.WrapNonce) != 12 || len(b.Nonce) != 12 {
		t.Fatal(e)
	}
	p, e := v.open(b, ad)
	if e != nil || string(p) != "secret" {
		t.Fatal(e)
	}
	for _, tampered := range [][]byte{aad(uuid.New(), "cookie", 2), aad(id, "pass", 2), aad(id, "cookie", 1)} {
		if _, e = v.open(b, tampered); e == nil {
			t.Fatal("accepted wrong AAD")
		}
	}
	b.Ciphertext[0] ^= 1
	if _, e = v.open(b, ad); e == nil {
		t.Fatal("accepted corrupted ciphertext")
	}
}
func TestBroker(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.2.3.4", "169.254.169.254", "::ffff:8.8.8.8", "100.64.0.9", "ff02::1", "::", "fc00::2"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Error(ip)
		}
	}
	var credential string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://blocked.invalid/", 302)
			return
		}
		credential = r.Header.Get("Authorization")
		w.Header().Set("Set-Cookie", "s=private")
		w.Write([]byte("ok"))
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}}
	name, prefix := "Authorization", "Bearer "
	b := HTTPBroker{Manifest: Manifest{Capabilities: g, Execution: Execution{MaxHttpRequests: 20}, SecretBindings: []SecretBinding{{Origin: ts.URL, PathPrefix: "/api/", Secret: "token", Inject: Injection{Type: "header", Name: &name, Prefix: &prefix}}}}, Grants: g, tlsConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig, Secret: func(context.Context, SecretBinding, string, string) ([]byte, error) { return []byte("value"), nil }}
	b.proxyFunc = http.ProxyURL(nil)
	for _, blocked := range []string{ts.URL, "https://127.0.0.1/", "http://127.0.0.1/", "https://blocked.invalid/"} {
		if _, e := b.Fetch(t.Context(), blocked, FetchOptions{}); e == nil {
			t.Fatal(blocked)
		}
	}
	b.allowLoopbackHTTP = true
	r, e := b.Fetch(t.Context(), ts.URL+"/api/resource", FetchOptions{Credentials: "plugin-bound"})
	if e != nil || credential != "Bearer value" || r.Headers["set-cookie"] != "" || string(r.Body) != "ok" {
		t.Fatal(r, e, credential)
	}
	if _, e = b.Fetch(t.Context(), ts.URL+"/redirect", FetchOptions{}); e == nil {
		t.Fatal("followed unlisted redirect")
	}
	if _, e = b.Fetch(t.Context(), ts.URL+"/public", FetchOptions{Credentials: "plugin-bound"}); e != nil || credential != "" {
		t.Fatal("out of scope injection", e)
	}
	b.Grants = Capabilities{}
	if _, e = b.Fetch(t.Context(), ts.URL, FetchOptions{}); e == nil {
		t.Fatal("ignored grants")
	}
}

func TestRunArchiveLogs(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	ctx := t.Context()
	s, admin := loginService(t)
	s.catalog = catalog.NewService(s.pool, s.loader, auth.ErrForbidden)
	manifest, _, _ := example(t)
	pkg, err := s.Install(ctx, admin, manifest, `export default ({input}) => {
		if (input.quiet) return {};
		nitold.log.info('start');
		nitold.log.warn('warning', {failed: !!input.fail});
		if (input.fail) throw Error('failed');
		return {title:'Updated title'};
	}`)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkg), Name: "logs", Enabled: true,
		Grants: Document(`{"metadata.write":["title"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	in := RunInput{ConfigID: docID(t, cfg), ArchiveID: pluginTestArchive(t, s)}
	check := func(doc Document, failed bool) {
		t.Helper()
		var run struct {
			Status string
			Logs   []struct {
				Level, Message string
				Fields         map[string]bool
			}
		}
		if json.Unmarshal(doc, &run) != nil || (run.Status == "failed") != failed || len(run.Logs) != 2 ||
			run.Logs[0].Message != "start" || run.Logs[1].Level != "warn" || run.Logs[1].Message != "warning" || run.Logs[1].Fields["failed"] != failed {
			t.Fatal(string(doc))
		}
	}
	for _, decide := range []func(context.Context, uuid.UUID, uuid.UUID) (Document, error){s.RejectRun, s.ApplyRun} {
		doc, err := s.RunArchive(ctx, admin, in)
		if err != nil {
			t.Fatal(err)
		}
		check(doc, false)
		doc, err = decide(ctx, admin, docID(t, doc))
		if err != nil {
			t.Fatal(err)
		}
		check(doc, false)
	}
	in.Input = map[string]any{"fail": true}
	if _, err := s.RunArchive(ctx, admin, in); !errors.Is(err, errExecution) {
		t.Fatal(err)
	}
	list, err := s.ListRuns(ctx, admin, RunFilter{ArchiveID: &in.ArchiveID})
	if err != nil || len(list) != 3 {
		t.Fatal(len(list), err)
	}
	for i, doc := range list {
		check(doc, i == 0)
	}
	in.Input = map[string]any{"quiet": true}
	doc, err := s.RunArchive(ctx, admin, in)
	var quiet struct {
		JobID       uuid.UUID `json:"job_id"`
		ApplyStatus string    `json:"apply_status"`
		Changed     *bool
		Logs        []Document
	}
	if err != nil || json.Unmarshal(doc, &quiet) != nil || quiet.Logs == nil || len(quiet.Logs) != 0 || quiet.JobID == uuid.Nil ||
		quiet.ApplyStatus != "none" || quiet.Changed == nil || *quiet.Changed {
		t.Fatal("empty invocation should finish with no change or logs", err)
	}
	runs, err := s.ListRuns(ctx, admin, RunFilter{JobID: &quiet.JobID, Limit: 200})
	if err != nil || len(runs) != 1 || docID(t, runs[0]) != docID(t, doc) {
		t.Fatal("single invocation missing from job history", len(runs), err)
	}
}

func TestRunnerUnavailable(t *testing.T) {
	dir := t.TempDir()
	for name, r := range map[string]*Runner{
		"local":   NewRunner(filepath.Join(dir, "missing-deno"), ""),
		"sidecar": NewRunner("deno", "unix://"+filepath.Join(dir, "missing.sock")),
	} {
		t.Run(name, func(t *testing.T) {
			if r.Available(t.Context()) {
				t.Fatal("missing runtime reported as available")
			}
			_, err := r.Run(t.Context(), Invocation{TimeoutMs: 5000, Source: `export default () => ({})`}, nil)
			if !errors.Is(err, ErrRuntimeUnavailable) {
				t.Fatalf("expected unavailable runtime, got %v", err)
			}
		})
	}
}

func TestPluginsDisabled(t *testing.T) {
	s := NewService(nil, nil, nil, config.Config{PluginsEnabled: false}, nil)
	if _, err := s.RunArchive(t.Context(), uuid.New(), RunInput{}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestRunner(t *testing.T) {
	if _, e := exec.LookPath("deno"); e != nil {
		t.Skip("requires Deno")
	}
	_, src, _ := example(t)
	for _, sidecar := range []bool{false, true} {
		r := NewRunner("deno", "")
		if sidecar {
			l, e := net.Listen("unix", filepath.Join(t.TempDir(), "runner"))
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go NewRunner("deno", "").ServeSocket(ctx, l)
			r.Endpoint = "unix://" + l.Addr().String()
		}
		h := func(ctx context.Context, method string, p Document) (any, error) {
			if method != "archive.getMeta" {
				return nil, errDenied
			}
			return map[string]string{"title": "[Circle (Artist)] Book [EN]"}, nil
		}
		raw, e := r.Run(t.Context(), Invocation{Source: src, TimeoutMs: 5000}, h)
		var result struct {
			Title     string
			AddLabels []Label
		}
		if e != nil || json.Unmarshal(raw, &result) != nil || result.Title != "Book" || len(result.AddLabels) != 3 {
			t.Fatal("example", string(raw), e)
		}
		raw, e = r.Run(t.Context(), Invocation{TimeoutMs: 5000, Source: `export default async ()=>{for(const f of [()=>Deno.readTextFile('/etc/hostname'),()=>Deno.env.get('HOME'),()=>fetch('http://127.0.0.1/')]){try{await f();return {denied:false}}catch(e){if(e.name!=='NotCapable'&&e.name!=='PermissionDenied') throw e}};const d=nitold.html.parse('<section id="s"><div class="c"><b data-x="val">ok</b></div></section>');return {denied:Object.isFrozen(nitold)&&d.first('section#s .c > b[data-x="val"]').text()==='ok'}}`}, h)
		if e != nil || string(raw) != `{"denied":true}` {
			t.Fatal("sandbox", string(raw), e)
		}
		failures := []error{errors.Join(errTransport, context.DeadlineExceeded), errTransport, errors.New("private details")}
		raw, e = r.Run(t.Context(), Invocation{TimeoutMs: 5000, Source: `export default async () => {
			const errors = [];
			for (let i = 0; i < 3; i++) {
				try { await nitold.http.fetch('https://gallery.test'); } catch (e) { errors.push(e.message); }
			}
			return errors;
		}`}, func(context.Context, string, Document) (any, error) {
			err := failures[0]
			failures = failures[1:]
			return nil, err
		})
		if e != nil || string(raw) != `["broker request timed out","broker transport failed","broker denied request"]` {
			t.Fatal("broker errors", sidecar, string(raw), e)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, e := NewRunner("deno", "").Run(ctx, Invocation{Source: `export default ()=>{while(true){}}`, TimeoutMs: 5000}, nil); e == nil {
		t.Fatal("uncancelled runner")
	}
}
