package plugins

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/plugins/builtin"
	"nitold/internal/storage/pg"
)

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
	full, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: plugin, Name: "full", Enabled: true, LoginConfigID: &login, Config: Document(`{"languageFilter":"chinese"}`)})
	must(err)
	limited, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: plugin, Name: "limited", LibraryID: &lib, Grants: Document(`{"archive.read":["meta"]}`)})
	must(err)
	for range 2 {
		must(s.SeedBuiltins(ctx))
		var ok bool
		must(s.pool.QueryRow(ctx, `select j.entry_source=$2 and j.manifest=$3 and c.enabled and c.grants=j.manifest->'capabilities'
 and c.id=$4 and c.login_config_id=$5 and c.config->>'languageFilter'='chinese' and c.row_version=2 and c.grant_version=2
 from qi.js_plugins j join qi.plugin_configs c on c.plugin_id=j.id where j.id=$1 and c.library_id is null`, plugin, b.Source, b.Manifest, docID(t, full), login).Scan(&ok))
		if !ok {
			t.Fatal("startup did not refresh exactly once in place or lost the login/config")
		}
		must(s.pool.QueryRow(ctx, `select not enabled and grants='{"archive.read":["meta"]}'::jsonb and row_version=2 from qi.plugin_configs where id=$1`, docID(t, limited)).Scan(&ok))
		if !ok {
			t.Fatal("startup enabled a disabled config or broadened a custom grant")
		}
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
