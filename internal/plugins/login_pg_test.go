package plugins

import (
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/authz"
	"nitold/internal/config"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/plugins/builtin"
	"nitold/internal/storage/pg"
)

func loginService(t *testing.T) (*Service, uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	pool := jobstest.Pool(t)
	admin := uuid.New()
	if _, e := pool.Exec(ctx, `insert into qi.users(id,login_key,display_name,role) values($1,'admin','Admin','admin')`, admin); e != nil {
		t.Fatal(e)
	}
	return NewService(pool, authz.NewLoader(pool), nil, config.Config{PluginsEnabled: true, VaultKEK: random(32)}, nil), admin
}
func docID(t *testing.T, doc Document) uuid.UUID {
	t.Helper()
	var row struct{ ID uuid.UUID }
	if json.Unmarshal(doc, &row) != nil || row.ID == uuid.Nil {
		t.Fatal("missing id:", string(doc))
	}
	return row.ID
}
func TestLoginConfigLifecycle(t *testing.T) {
	ctx := t.Context()
	s, admin := loginService(t)
	if e := s.SeedBuiltins(ctx); e != nil {
		t.Fatal(e)
	}
	var seeded int
	if e := s.pool.QueryRow(ctx, `select count(*) from qi.js_plugins where installed_by is null`).Scan(&seeded); e != nil || seeded != 3 {
		t.Fatal(seeded, e)
	}
	packages, e := s.SyncBuiltins(ctx, admin)
	if e != nil || len(packages) != 3 {
		t.Fatal(e)
	}
	login, neo, date := docID(t, packages[1]), docID(t, packages[2]), docID(t, packages[0])
	var lib uuid.UUID
	if e = s.pool.QueryRow(ctx, `insert into qi.libraries(name) values('local') returning id`).Scan(&lib); e != nil {
		t.Fatal(e)
	}
	create := func(plugin uuid.UUID, link *uuid.UUID) (Document, error) {
		return s.CreateConfig(ctx, admin, ConfigInput{PluginID: plugin, LoginConfigID: link, Enabled: true})
	}
	must := func(d Document, e error) uuid.UUID {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
		return docID(t, d)
	}
	for _, plugin := range []uuid.UUID{login, neo} {
		if _, e := s.CreateConfig(ctx, admin, ConfigInput{PluginID: plugin, LibraryID: &lib, Name: "legacy"}); !errors.Is(e, ErrInvalid) {
			t.Fatalf("library-scoped config accepted for %v: %v", plugin, e)
		}
	}
	global := must(create(login, nil))
	var local uuid.UUID
	if e = s.pool.QueryRow(ctx, `insert into qi.plugin_configs(plugin_id,library_id,name) values($1,$2,'retired') returning id`, login, lib).Scan(&local); e != nil {
		t.Fatal(e)
	}
	listed, e := s.ListConfigs(ctx, admin)
	if e != nil || len(listed) != 1 || docID(t, listed[0]) != global {
		t.Fatal("expected only the global login", e)
	}
	// Saved URLs to a retired configuration must not enable editing,
	// credential changes, testing, or cascading deletion of the old account.
	on := true
	if _, e := s.UpdateConfig(ctx, admin, local, ConfigUpdate{RowVersion: 1, Enabled: &on}); !errors.Is(e, ErrConflict) {
		t.Fatal("updated retired login", e)
	}
	if _, e := s.RunLogin(ctx, admin, local, nil); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("tested retired login", e)
	}
	if _, e := s.ListSecrets(ctx, admin, local); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("listed credentials of retired login", e)
	}
	if e := s.PutSecret(ctx, admin, local, "mock", "replacement"); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("changed retired login", e)
	}
	if e := s.DeleteConfig(ctx, admin, local); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("deleted retired login", e)
	}
	missing := uuid.New()
	for _, id := range []*uuid.UUID{&local, &missing} {
		if _, e := create(neo, id); !errors.Is(e, ErrInvalid) {
			t.Fatal("invalid scope or id", e)
		}
	}
	otherPkg, e := builtin.Read("eh-login")
	if e != nil {
		t.Fatal(e)
	}
	otherManifest := otherPkg.Parsed
	otherManifest.ID = "example.other-login"
	raw, _ := json.Marshal(otherManifest)
	other := must(create(must(s.Install(ctx, admin, raw, otherPkg.Source)), nil))
	if _, e := create(neo, &other); !errors.Is(e, ErrInvalid) {
		t.Fatal("ignored loginFrom", e)
	}
	consumer := must(create(neo, &global))
	if _, e := create(date, &consumer); !errors.Is(e, ErrInvalid) {
		t.Fatal("non-login provider", e)
	}
	asJSON := func(id uuid.UUID) Document { b, _ := json.Marshal(id); return b }
	for _, tc := range []struct {
		id   uuid.UUID
		link Document
	}{{consumer, asJSON(consumer)}, {global, asJSON(local)}, {consumer, asJSON(local)}, {consumer, Document(`[]`)}} {
		if _, e := s.UpdateConfig(ctx, admin, tc.id, ConfigUpdate{RowVersion: 1, LoginConfigID: tc.link}); !errors.Is(e, ErrInvalid) {
			t.Fatal(tc, e)
		}
	}
	// A startup seed is a no-op even after configs have been created. Omitting
	// login_config_id preserves the link; JSON null clears; a UUID restores it.
	if e = s.SeedBuiltins(ctx); e != nil {
		t.Fatal(e)
	}
	s.runner.Bin = filepath.Join(t.TempDir(), "missing-deno")
	rows, e := s.ListRunnableConfigs(ctx, admin, nil)
	if e != nil || !rows.Runtime.Enabled || rows.Runtime.Available || len(rows.Items) != 1 {
		t.Fatal(rows, e)
	}
	for _, doc := range rows.Items {
		var item map[string]Document
		if json.Unmarshal(doc, &item) != nil || len(item) != 11 || string(item["builtin_differs"]) != "false" ||
			string(item["plugin_key"]) != `"org.nitold.neo-ehentai"` || string(item["name"]) != `"NeoEHentai"` || string(item["library_id"]) != "null" {
			t.Fatal(string(doc))
		}
		for _, key := range []string{"id", "plugin_id", "plugin_key", "library_id", "name", "enabled", "version", "types", "description", "input_schema"} {
			if _, ok := item[key]; !ok {
				t.Fatal("missing field", key)
			}
		}
		var schema struct{ Properties map[string]Document }
		if json.Unmarshal(item["input_schema"], &schema) != nil || schema.Properties["url"] == nil {
			t.Fatal("missing URL schema")
		}
	}
	s.settings.PluginsEnabled = false
	off, e := s.ListRunnableConfigs(ctx, admin, &lib)
	if e != nil || off.Runtime.Enabled || off.Runtime.Available || off.Items == nil || len(off.Items) != 0 {
		t.Fatal(off, e)
	}
	s.settings.PluginsEnabled = true
	for i, tc := range []struct {
		link Document
		want *uuid.UUID
	}{{nil, &global}, {Document(`null`), nil}, {asJSON(global), &global}} {
		d, e := s.UpdateConfig(ctx, admin, consumer, ConfigUpdate{RowVersion: int64(i + 1), LoginConfigID: tc.link})
		if e != nil {
			t.Fatal(e)
		}
		var r struct {
			Login *uuid.UUID `json:"login_config_id"`
		}
		if json.Unmarshal(d, &r) != nil || (tc.want == nil) != (r.Login == nil) || tc.want != nil && *tc.want != *r.Login {
			t.Fatal(string(d))
		}
	}
	if e = s.DeleteConfig(ctx, admin, global); e != nil {
		t.Fatal(e)
	}
	var cleared bool
	if e = s.pool.QueryRow(ctx, `select login_config_id is null from qi.plugin_configs where id=$1`, consumer).Scan(&cleared); e != nil || !cleared {
		t.Fatal(cleared, e)
	}
}

func pluginTestArchive(t *testing.T, s *Service) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	// Publish a minimal one-page revision through the same constraints as a real archive.
	_, e := s.pool.Exec(ctx, `do $$ declare lib uuid; a uuid; r uuid; begin
 insert into qi.libraries(name) values('library') returning id into lib;
 insert into qi.archives(library_id,title,title_sort) values(lib,'Test','test') returning id into a;
 insert into qi.archive_revisions(archive_id,revision_no,format,manifest_sha256,source_bytes,page_count,budget_checked) values(a,1,'zip',decode(repeat('ab',32),'hex'),32,1,true) returning id into r;
 insert into qi.archive_pages(archive_id,revision_id,page_no,source_member_key,source_member_index,media_type,width,height,content_sha256) values(a,r,1,'a.jpg',0,'image/jpeg',1,1,decode(repeat('cd',32),'hex'));
 perform qi.publish_revision(a,r);end $$`)
	if e != nil {
		t.Fatal(e)
	}
	var id uuid.UUID
	if e = s.pool.QueryRow(ctx, `select id from qi.archives`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	return id
}

func TestLinkedArchiveSnapshot(t *testing.T) {
	ctx := t.Context()
	s, admin := loginService(t)
	pkgs, e := s.SyncBuiltins(ctx, admin)
	if e != nil {
		t.Fatal(e)
	}
	lc, e := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkgs[1]), Name: "login", Enabled: true, Grants: Document(`{"http":{"domains":["exhentai.org"],"methods":["GET"]}}`)})
	if e != nil {
		t.Fatal(e)
	}
	login := docID(t, lc)
	c, e := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkgs[2]), Name: "consumer", Enabled: true, LoginConfigID: &login})
	if e != nil {
		t.Fatal(e)
	}
	in := RunInput{ConfigID: docID(t, c), ArchiveID: pluginTestArchive(t, s)}
	p, e := s.policy(ctx, admin)
	if e != nil {
		t.Fatal(e)
	}
	var v snapshot
	snap := func(tx pgx.Tx) error { var e error; v, e = s.snapshot(ctx, tx, p, in, false); return e }
	tx := func(fn func(pgx.Tx) error) error { return pg.WithUserTx(ctx, s.pool, admin, fn) }
	if e = tx(snap); e != nil {
		t.Fatal(e)
	}
	if v.loginConfigID == nil || *v.loginConfigID != login || v.loginManifest.ID != "org.nitold.eh-login" || v.loginGrants.HTTP == nil {
		t.Fatal("missing login snapshot")
	}
	invalid := in
	invalid.Input = map[string]any{"url": false}
	if _, err := s.RunArchive(ctx, admin, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid manual input", err)
	}
	// Preserve a manually installed pre-schema variant not known to be a shipped build.
	var prior Document
	if err := s.pool.QueryRow(ctx, `select manifest-'inputSchema' from qi.js_plugins where id=$1`, v.plugin).Scan(&prior); err != nil {
		t.Fatal(err)
	}
	sum, err := packageHash(prior, v.source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `update qi.js_plugins set manifest=$2,package_sha256=$3,installed_by=$4 where id=$1`, v.plugin, prior, sum, admin); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRunnableConfigs(ctx, admin, nil)
	var item struct {
		Schema  struct{ Properties map[string]Document } `json:"input_schema"`
		Differs bool                                     `json:"builtin_differs"`
	}
	if err != nil || len(rows.Items) != 1 || json.Unmarshal(rows.Items[0], &item) != nil || !item.Differs || item.Schema.Properties["url"] == nil {
		t.Fatal("missing manual inputs for existing builtin", rows, err)
	}
	if _, err := s.RunArchive(ctx, admin, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid manual input accepted for existing builtin", err)
	}
	var recorded bool
	if err := s.pool.QueryRow(ctx, `select exists(select from qi.jobs where kind='plugin.run') or exists(select from qi.plugin_runs)`).Scan(&recorded); err != nil || recorded {
		t.Fatal("invalid input created job/run", recorded, err)
	}
	e = s.pool.QueryRow(ctx, `insert into qi.jobs(kind,library_id,archive_id,requested_by,status,lease_owner,lease_until,lease_token,attempt,max_attempts) values('plugin.run',$1,$2,$3,'running',$4,now()+interval '1 minute',1,1,1) returning id,lease_token`, v.library, v.ID, admin, uuid.New()).Scan(&v.job, &v.leaseToken)
	if e != nil {
		t.Fatal(e)
	}
	check := func(tx pgx.Tx) error { return v.authorize(ctx, tx, p, in.ConfigID) }
	if e = tx(check); e != nil {
		t.Fatal(e)
	}
	if e = s.PutSecret(ctx, admin, login, "eh_cookie", "ipb_member_id=changed"); e != nil {
		t.Fatal(e)
	}
	if e = tx(check); !errors.Is(e, errDenied) {
		t.Fatal("stale credential epoch", e)
	}
	disabled := false
	if _, e = s.UpdateConfig(ctx, admin, login, ConfigUpdate{RowVersion: 1, Enabled: &disabled}); e != nil {
		t.Fatal(e)
	}
	if e = tx(snap); !errors.Is(e, errDenied) {
		t.Fatal("disabled login snapshot", e)
	}
	if rows, err := s.ListRunnableConfigs(ctx, admin, nil); err != nil || len(rows.Items) != 0 {
		t.Fatal("listed consumer with disabled login", rows, err)
	}
}

func TestRunLoginAuthority(t *testing.T) {
	ctx := t.Context()
	s, admin := loginService(t)
	pkg, e := s.InstallBuiltin(ctx, admin, "eh-login")
	if e != nil {
		t.Fatal(e)
	}
	cfg, e := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkg), Name: "disabled login"})
	if e != nil {
		t.Fatal(e)
	}
	id := docID(t, cfg)
	if _, e = s.RunLogin(ctx, uuid.New(), id, nil); !errors.Is(e, authz.ErrNotAdmin) {
		t.Fatal(e)
	}
	// Omitted grants inherit the declared HTTP access, even before enabling
	// this provider as a credential source for other configs.
	// A scripted sidecar exercises the real RPC and publication paths without
	// needing a network service, live cookies or a local Deno installation.
	socket := filepath.Join(t.TempDir(), "runner.sock")
	listener, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	s.runner.Endpoint = "unix://" + socket
	for _, rotate := range []bool{false, true} {
		done := make(chan error, 1)
		go func() {
			conn, e := listener.Accept()
			if e != nil {
				done <- e
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			var in struct {
				Context struct {
					Type   string
					DryRun bool
					Input  map[string]any
				}
			}
			if e = unframe(conn, &in); e != nil {
				done <- e
				return
			}
			if in.Context.Type != "login" || in.Context.DryRun || in.Context.Input == nil {
				done <- ErrInvalid
				return
			}
			for _, req := range []message{{Version: "2.0", ID: 1, Method: "archive.getMeta", Params: Document(`{}`)}, {Version: "2.0", ID: 2, Method: "log", Params: Document(`{"level":"info","message":"tested","fields":{}}`)}} {
				if e = frame(conn, req); e != nil {
					done <- e
					return
				}
				var reply message
				if e = unframe(conn, &reply); e != nil {
					done <- e
					return
				}
				if (reply.Error != nil) != (req.ID == 1) {
					done <- errDenied
					return
				}
			}
			if rotate {
				if e = s.PutSecret(ctx, admin, id, "eh_cookie", "ipb_member_id=rotated"); e != nil {
					done <- e
					return
				}
			}
			done <- frame(conn, message{Version: "2.0", Method: "result", Params: Document(`{"ok":true,"message":"verified"}`)})
		}()
		r, e := s.RunLogin(ctx, admin, id, nil)
		if e != nil && !errors.Is(e, ErrConflict) {
			t.Fatal(e)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if rotate {
			if !errors.Is(e, ErrConflict) {
				t.Fatal("stale result", r, e)
			}
		} else if e != nil || !r.OK || len(r.Logs) != 1 || r.Message != "verified" {
			t.Fatal(r, e)
		}
	}
}
