package plugins

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/plugins/builtin"
)

func TestAccessLevel(t *testing.T) {
	for _, tc := range []struct {
		c    Capabilities
		want string
	}{
		{Capabilities{}, "r"}, {Capabilities{ArchiveRead: []string{"meta"}, HTTP: &HTTPGrant{}}, "r"}, {Capabilities{LabelsWrite: &LabelsGrant{}}, "r"}, {Capabilities{MetadataWrite: []string{"title"}}, "rw"}, {Capabilities{LabelsWrite: &LabelsGrant{Remove: true}}, "rw"}, {Capabilities{LabelsWrite: &LabelsGrant{Add: true}}, "rw"}} {
		if got := AccessLevel(tc.c); got != tc.want {
			t.Errorf("%+v: got %s, want %s", tc.c, got, tc.want)
		}
	}
}
func TestResyncAccessLevel(t *testing.T) {
	ctx := t.Context()
	s, actor := loginService(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := builtin.Read("date-added")
	must(err)
	m := b.Parsed
	m.Capabilities.LabelsWrite = nil
	raw, err := json.Marshal(m)
	must(err)
	pkg, err := s.Install(ctx, actor, raw, b.Source)
	must(err)
	c, err := s.CreateConfig(ctx, actor, ConfigInput{PluginID: docID(t, pkg), Name: "test", Enabled: true})
	must(err)
	id := docID(t, c)
	state := func(enabled, declared bool) int64 {
		t.Helper()
		var ok, synced bool
		var version int64
		must(s.pool.QueryRow(ctx, `select enabled, grants=(j.manifest->'capabilities'),row_version from qi.plugin_configs c join qi.js_plugins j on c.plugin_id=j.id where c.id=$1`, id).Scan(&ok, &synced, &version))
		if ok != enabled || synced != declared {
			t.Fatal(ok, synced)
		}
		return version
	}
	_, err = s.InstallBuiltin(ctx, actor, "date-added")
	must(err)
	v := state(false, false)
	on := true
	_, err = s.UpdateConfig(ctx, actor, id, ConfigUpdate{RowVersion: v, Enabled: &on})
	must(err)
	state(true, true)
	s.settings.PluginsDevDir = t.TempDir()
	dir := filepath.Join(s.settings.PluginsDevDir, "date-added")
	must(os.Mkdir(dir, 0700))
	must(os.WriteFile(filepath.Join(dir, "index.js"), []byte(b.Source), 0600))
	sync := func() {
		t.Helper()
		raw, err := json.Marshal(m)
		must(err)
		must(os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0600))
		_, err = s.InstallFromDev(ctx, actor, "date-added")
		must(err)
		state(true, true)
	}
	m.Capabilities.MetadataWrite = []string{"title"}
	sync()
	m.Capabilities.MetadataWrite = nil
	sync()
	m.Description = "new description"
	sync()
}
func TestImportedConfigs(t *testing.T) {
	s, actor := loginService(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pkgs, err := s.SyncBuiltins(ctx, actor)
	must(err)
	date, login := docID(t, pkgs[0]), docID(t, pkgs[1])
	hooks := []string{"archive.imported"}
	lib, other := uuid.New(), uuid.New()
	_, err = s.pool.Exec(ctx, `insert into qi.libraries(id,name) values($1,'main'),($2,'other')`, lib, other)
	must(err)
	if _, err = s.CreateConfig(ctx, actor, ConfigInput{PluginID: login, Name: "bad login", HookEvents: hooks}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	lc, err := s.CreateConfig(ctx, actor, ConfigInput{PluginID: login, Name: "login"})
	must(err)
	if _, err = s.UpdateConfig(ctx, actor, docID(t, lc), ConfigUpdate{RowVersion: 1, HookEvents: hooks}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	create := func(scope *uuid.UUID, enabled bool, grants Document, events []string) uuid.UUID {
		t.Helper()
		raw, err := s.CreateConfig(ctx, actor, ConfigInput{PluginID: date, LibraryID: scope, Name: "import", Enabled: enabled, Grants: grants, HookEvents: events})
		must(err)
		id := docID(t, raw)
		var ok bool
		must(s.pool.QueryRow(ctx, `select grants=j.manifest->'capabilities' and (cardinality(hook_events)=0 or run_as_user_id=$2) from qi.plugin_configs c join qi.js_plugins j on j.id=c.plugin_id where c.id=$1`, id, actor).Scan(&ok))
		if !ok {
			t.Fatal(string(raw))
		}
		return id
	}
	global := create(nil, true, nil, hooks)
	local := create(&lib, true, Document(`{ }`), nil)
	create(&other, true, nil, hooks)
	_, err = s.UpdateConfig(ctx, actor, local, ConfigUpdate{RowVersion: 1, HookEvents: hooks})
	must(err)
	// Import a full chunk plus one. One duplicate must not create another run.
	_, err = s.pool.Exec(ctx, `insert into qi.archives(library_id,title,title_sort) select $1,'A','a' from generate_series(1,201)`, lib)
	must(err)
	_, err = s.pool.Exec(ctx, `insert into qi.archive_revisions(archive_id,revision_no,status,format,source_bytes,page_count,manifest_sha256,published_at,budget_checked) select id,1,'ready','zip',1,1,decode(repeat('ab',32),'hex'),now(),true from qi.archives`)
	must(err)
	_, err = s.pool.Exec(ctx, `update qi.archives a set status='ready',active_revision_id=r.id from qi.archive_revisions r where a.id=r.archive_id`)
	must(err)
	rows, err := s.pool.Query(ctx, `select id from qi.archives order by id`)
	must(err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	must(err)
	ids = append(ids, ids[0])
	run := func(expected map[uuid.UUID]int) {
		t.Helper()
		must(s.TriggerImported(ctx, lib, ids))
		rows, err := s.pool.Query(ctx, `delete from qi.jobs where kind='plugin.batch' returning payload,requested_by`)
		must(err)
		var in BatchInput
		var runAs uuid.UUID
		chunks := 0
		_, err = pgx.ForEachRow(rows, []any{&in, &runAs}, func() error {
			chunks++
			if in.DryRun == nil || *in.DryRun || runAs != actor || len(in.ArchiveIDs) > 200 {
				t.Error(in, runAs)
			}
			expected[in.ConfigID] -= len(in.ArchiveIDs)
			return nil
		})
		must(err)
		for _, n := range expected {
			if n != 0 {
				t.Fatal(expected)
			}
		}
		if chunks != 2*len(expected) {
			t.Fatal("wrong chunk count", chunks)
		}
	}
	run(map[uuid.UUID]int{global: 201, local: 201})
	off := false
	_, err = s.UpdateConfig(ctx, actor, global, ConfigUpdate{RowVersion: 1, Enabled: &off})
	must(err)
	run(map[uuid.UUID]int{local: 201})
	doc, err := s.UpdateConfig(ctx, actor, local, ConfigUpdate{RowVersion: 2, HookEvents: []string{}, RunAs: json.RawMessage(`null`)})
	must(err)
	var cfg ConfigInput
	must(json.Unmarshal(doc, &cfg))
	if cfg.RunAs != nil || len(cfg.HookEvents) != 0 {
		t.Fatal(cfg)
	}
	run(map[uuid.UUID]int{})
}
