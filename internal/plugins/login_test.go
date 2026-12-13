package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/plugins/builtin"
)

func TestEmbeddedPackages(t *testing.T) {
	bs, e := builtin.List()
	if e != nil {
		t.Fatal(e)
	}
	var names []string
	for _, b := range bs {
		names = append(names, b.Name)
		r, e := builtin.Read(b.Name)
		if e != nil || !reflect.DeepEqual(b, r) {
			t.Fatalf("Read(%q): %v", b.Name, e)
		}
		m, e := ValidateManifest(b.Manifest, b.Source)
		if e != nil || !reflect.DeepEqual(m, b.Parsed) || m.ID != "org.nitold."+b.Name {
			t.Fatal(b.Name, e)
		}
	}
	if !slices.Equal(names, []string{"date-added", "eh-login", "neo-ehentai"}) {
		t.Fatal(names)
	}
	for _, name := range []string{"../eh-login", "missing", ""} {
		if _, e := builtin.Read(name); e == nil {
			t.Fatal(name)
		}
	}
}
func TestLoginManifest(t *testing.T) {
	b, e := builtin.Read("eh-login")
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Types = append(m.Types, "tagger") }, func(m *Manifest) { m.LoginFrom = "org.example.login" }, func(m *Manifest) { m.Capabilities.ArchiveRead = []string{"meta"} }, func(m *Manifest) { m.Capabilities.MetadataWrite = []string{"title"} }, func(m *Manifest) { m.Capabilities.LabelsWrite = &LabelsGrant{Namespaces: []string{}} },
		func(m *Manifest) { m.Types = []string{"script"}; m.LoginFrom = "bad-id" }, func(m *Manifest) { m.Types = []string{"metadata"}; m.LoginFrom = "org." + strings.Repeat("x", 197) },
	} {
		m := b.Parsed
		change(&m)
		raw, e := json.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := ValidateManifest(raw, b.Source); !errors.Is(e, ErrInvalid) {
			t.Fatalf("accepted %s", raw)
		}
	}
	c, e := builtin.Read("neo-ehentai")
	if e != nil {
		t.Fatal(e)
	}
	if c.Parsed.LoginFrom != b.Parsed.ID {
		t.Fatal(c.Parsed.LoginFrom)
	}
	if _, e := ValidateManifest([]byte(strings.Replace(string(c.Manifest), "loginFrom", "LoginFrom", 1)), c.Source); e == nil {
		t.Fatal("case-folded loginFrom")
	}
}
func TestLoginResult(t *testing.T) {
	for _, bad := range []string{`{}`, `null`, `{"ok":null}`, `{"ok":1}`, `{"OK":true}`, `{"ok":true,"logs":[]}`, `{"ok":false,"message":null}`, `{"ok":false,"message":3}`, `{"ok":true,"ok":false}`, `{"ok":true,"message":"` + strings.Repeat("界", 501) + `"}`} {
		if _, e := validateLoginResult(Document(bad)); e == nil {
			t.Fatal(bad)
		}
	}
	if r, e := validateLoginResult(Document(`{"ok":true,"message":"verified"}`)); e != nil || !r.OK || r.Message != "verified" {
		t.Fatal(r, e)
	}
	if _, e := validateLoginResult(Document(`{"ok":false}`)); e != nil {
		t.Fatal(e)
	}
}
func TestLoginSecretAllowed(t *testing.T) {
	origin := "https://example.org"
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{"example.org"}, Methods: []string{"GET"}}}
	m := Manifest{Capabilities: g, SecretBindings: []SecretBinding{{Secret: "a", Origin: origin, PathPrefix: "/g/", Inject: Injection{Type: "cookie"}}}}
	for _, tc := range []struct {
		name, origin, path, kind string
		allowed                  bool
	}{{"a", origin, "/g/one", "cookie", true}, {"a", origin, "/g/", "cookie", true}, {"b", origin, "/g/one", "cookie", false}, {"a", origin, "/other", "cookie", false}, {"a", origin, "/g/", "header", false}, {"a", "https://other.org", "/g/", "cookie", false}, {"a", "https://example.org:123", "/g/", "cookie", false}} {
		if loginSecretAllowed(m, g, m, g, tc.name, tc.origin, tc.path, tc.kind) != tc.allowed {
			t.Fatal(tc)
		}
	}
	for _, side := range []string{"consumer", "login"} {
		for _, missing := range []string{"grant", "manifest", "binding", "domain"} {
			c, l, cg, lg := m, m, g, g
			mm, gg := &c, &cg
			if side == "login" {
				mm, gg = &l, &lg
			}
			switch missing {
			case "grant":
				gg.HTTP = nil
			case "manifest":
				mm.Capabilities.HTTP = nil
			case "binding":
				mm.SecretBindings = nil
			case "domain":
				gg.HTTP = &HTTPGrant{Domains: []string{"other.org"}}
			}
			if loginSecretAllowed(c, cg, l, lg, "a", origin, "/g/", "cookie") {
				t.Fatal(side, missing)
			}
		}
	}
}
func TestBrokerCredentialOwner(t *testing.T) {
	var cookie string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		http.SetCookie(w, &http.Cookie{Name: "igneous", Value: "updated", Path: "/"})
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	g := Capabilities{HTTP: &HTTPGrant{Domains: []string{u.Hostname()}, Methods: []string{"GET"}}}
	binding := SecretBinding{Secret: "session", Origin: ts.URL, PathPrefix: "/", Inject: Injection{Type: "cookie"}}
	m := Manifest{Capabilities: g, SecretBindings: []SecretBinding{binding}, Execution: Execution{MaxHttpRequests: 10}}
	consumer, login := uuid.New(), uuid.New()
	v := snapshot{manifest: m, grants: g, loginManifest: m, loginGrants: g, loginConfigID: &login}
	ctx := t.Context()
	for _, local := range []bool{false, true} {
		want := login
		if local {
			want = consumer
		}
		var reads []uuid.UUID
		b := newInvocationBroker(&v, consumer, func(_ context.Context, f func(pgx.Tx) error) error { return f(nil) }, func(_ context.Context, _ pgx.Tx, id uuid.UUID, _ string) ([]byte, int64, error) {
			reads = append(reads, id)
			if id != want {
				return nil, 0, pgx.ErrNoRows
			}
			return []byte("ipb_member_id=abc"), 9, nil
		})
		b.proxyFunc = http.ProxyURL(nil)
		b.allowLoopbackHTTP = true
		b.tlsConfig = ts.Client().Transport.(*http.Transport).TLSClientConfig
		if _, e := b.Fetch(ctx, ts.URL, FetchOptions{Credentials: "plugin-bound"}); e != nil || cookie != "ipb_member_id=abc" {
			t.Fatal(e, cookie)
		}
		wantReads := []uuid.UUID{consumer}
		if !local {
			wantReads = append(wantReads, login)
		}
		if !slices.Equal(reads, wantReads) {
			t.Fatal(reads)
		}
		called := false
		e := b.refresh(ctx, nil, func(_ context.Context, _ pgx.Tx, id uuid.UUID, name string, ver int64, jar *cookieState) error {
			called = true
			if id != want || name != "session" || ver != 9 || !strings.Contains(jar.header(u), "igneous=updated") {
				t.Fatal(id, name, ver)
			}
			return nil
		})
		if e != nil || !called {
			t.Fatal(e, called)
		}
		if !local { // Even a cached dirty jar must not bypass the login binding on the next request.
			v.loginManifest.SecretBindings = []SecretBinding{{Secret: "session", Origin: ts.URL, PathPrefix: "/approved/", Inject: binding.Inject}}
			reads = nil
			if _, e := b.Fetch(ctx, ts.URL+"/outside", FetchOptions{Credentials: "plugin-bound"}); !errors.Is(e, errDenied) || !slices.Equal(reads, []uuid.UUID{consumer}) {
				t.Fatal("unauthorized linked secret lookup", reads, e)
			}
			v.loginManifest = m
			unapproved := Capabilities{HTTP: &HTTPGrant{Domains: []string{"other.example"}, Methods: []string{"GET"}}}
			v.loginGrants = unapproved
			reads = nil
			if _, e := b.Fetch(ctx, ts.URL, FetchOptions{Credentials: "plugin-bound"}); !errors.Is(e, errDenied) || slices.Contains(reads, login) {
				t.Fatal("login domain grant bypassed", reads, e)
			}
			v.loginGrants = g
			b.Grants = unapproved
			reads = nil
			if _, e := b.Fetch(ctx, ts.URL, FetchOptions{Credentials: "plugin-bound"}); !errors.Is(e, errDenied) || len(reads) != 0 {
				t.Fatal("consumer domain grant bypassed", reads, e)
			}
		}
	}
}
