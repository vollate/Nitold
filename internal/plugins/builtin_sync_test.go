package plugins

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/plugins/builtin"
	"nitold/internal/storage/pg"
)

func TestNeoSearchUpdateUsesSamePackage(t *testing.T) {
	b, err := builtin.Read("neo-ehentai")
	if err != nil || b.Parsed.Version != "1.0.0" {
		t.Fatal("a different version would orphan existing configs", err)
	}
	current, err := packageHash(b.Manifest, b.Source)
	if err != nil || !previousBuiltin(current) {
		t.Fatalf("record this exact shipped revision for future startup upgrades: %x", current)
	}
	old, err := hex.DecodeString("db880ff55e3cb8145ab4bfc5a68e4a2aab1ba673bc01d9b7307c66f3e2b3faeb")
	if err != nil || !previousBuiltin(old) {
		t.Fatal("admin-synced previous release not recognized")
	}
}

func TestStartupRefreshesManagedBuiltin(t *testing.T) {
	ctx := t.Context()
	s, admin := loginService(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := builtin.Read("neo-ehentai")
	must(err)
	old := b.Parsed
	old.Capabilities.ArchiveRead = []string{"meta", "coverThumb"}
	old.Capabilities.HTTP = &HTTPGrant{Domains: []string{"e-hentai.org", "exhentai.org", "api.e-hentai.org", "upld.e-hentai.org"}, Methods: []string{"GET", "POST"}}
	raw, err := json.Marshal(old)
	must(err)
	var plugin uuid.UUID
	must(pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		pkg, e := s.install(ctx, tx, uuid.Nil, raw, "export default () => ({})", seedBuiltin)
		if e == nil {
			plugin = docID(t, pkg)
		}
		return e
	}))
	loginPkg, err := s.InstallBuiltin(ctx, admin, "eh-login")
	must(err)
	loginConfig, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, loginPkg), Name: "login", Enabled: true})
	must(err)
	login := docID(t, loginConfig)
	var lib uuid.UUID
	must(s.pool.QueryRow(ctx, `insert into qi.libraries(name) values('local') returning id`).Scan(&lib))
	full, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: plugin, Name: "full", Enabled: true, HookEvents: []string{"archive.imported"}, LoginConfigID: &login, Config: Document(`{"languageFilter":"chinese"}`)})
	must(err)
	// Retired library configurations must stay untouched even on an explicit sync.
	var limited uuid.UUID
	must(s.pool.QueryRow(ctx, `insert into qi.plugin_configs(plugin_id, library_id, name, grants)
 values ($1, $2, 'limited', '{"archive.read":["meta"]}') returning id`, plugin, lib).Scan(&limited))
	for i := range 3 {
		if i == 2 {
			_, err := s.SyncBuiltins(ctx, admin)
			must(err)
		} else {
			must(s.SeedBuiltins(ctx))
		}
		var ok bool
		must(s.pool.QueryRow(ctx, `select j.entry_source=$2 and j.manifest=$3 and c.enabled and c.grants=j.manifest->'capabilities'
 and c.hook_events=ARRAY['archive.imported'] and c.run_as_user_id=$6 and c.grants->'archive.read' ? 'coverSha1'
 and c.id=$4 and c.login_config_id=$5 and c.config->>'languageFilter'='chinese' and c.row_version=2 and c.grant_version=2
 from qi.js_plugins j join qi.plugin_configs c on c.plugin_id=j.id where j.id=$1 and c.library_id is null`, plugin, b.Source, b.Manifest, docID(t, full), login, admin).Scan(&ok))
		if !ok {
			t.Fatal("startup did not refresh exactly once in place or lost the login/config")
		}
		must(s.pool.QueryRow(ctx, `select not enabled and grants='{"archive.read":["meta"]}'::jsonb and row_version=1 from qi.plugin_configs where id=$1`, limited).Scan(&ok))
		if !ok {
			t.Fatal("startup changed a retired configuration")
		}
	}
	// Replay a source-only update under the same manifest. No grant epoch
	// change or second config update on restart, including for subset grants.
	priorSource := b.Source + "// previous managed revision"
	priorSum, err := packageHash(b.Manifest, priorSource)
	must(err)
	_, err = s.pool.Exec(ctx, `update qi.js_plugins set entry_source=$2,package_sha256=$3 where id=$1`, plugin, priorSource, priorSum)
	must(err)
	must(s.SeedBuiltins(ctx))
	must(s.SeedBuiltins(ctx))
	var retained bool
	must(s.pool.QueryRow(ctx, `select j.entry_source=$2 and c.config=$3 and c.enabled and c.grants=j.manifest->'capabilities'
 and c.login_config_id=$4 and c.hook_events=ARRAY['archive.imported'] and c.run_as_user_id=$5 and c.grant_version=2 and c.row_version=3
 and exists(select from qi.plugin_configs where id=$6 and plugin_id=j.id and grants='{"archive.read":["meta"]}' and not enabled and row_version=1)
 from qi.js_plugins j join qi.plugin_configs c on c.plugin_id=j.id where j.id=$1 and c.id=$7`, plugin, b.Source, Document(`{"languageFilter":"chinese"}`), login, admin, limited, docID(t, full)).Scan(&retained))
	if !retained {
		t.Fatal("source-only update lost existing config or changed grants")
	}
	// A manual edit can leave the old package checksum in place.
	_, err = s.pool.Exec(ctx, `update qi.js_plugins set entry_source=entry_source || '//local' where id=$1`, plugin)
	must(err)
	must(s.SeedBuiltins(ctx))
	var local bool
	must(s.pool.QueryRow(ctx, `select entry_source=$2 from qi.js_plugins where id=$1`, plugin, b.Source+"//local").Scan(&local))
	if !local {
		t.Fatal("startup overwrote an edited script")
	}
}
