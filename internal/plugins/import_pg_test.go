package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/jobs"
	"nitold/internal/media/source"
	"nitold/internal/plugins/builtin"
)

func TestImportSubsetAndAuthority(t *testing.T) {
	ctx := t.Context()
	s, admin, cfg, ids := batchFixture(t, `export default () => ({})`)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var lib, manager uuid.UUID
	must(s.pool.QueryRow(ctx, `select library_id from qi.archives where id=$1`, ids[0]).Scan(&lib))
	must(s.pool.QueryRow(ctx, `insert into qi.users(login_key,display_name,role) values('mgr','Manager','manager') returning id`).Scan(&manager))
	must(s.loader.GrantLibrary(ctx, admin, lib, authz.Principal{UserID: &manager}, true))
	_, err := s.pool.Exec(ctx, `insert into qi.labels(namespace_id,namespace_key,name,name_key) select id,'','hidden','hidden' from qi.namespaces where name_key='';
 insert into qi.label_gates(label_id) select id from qi.labels where normalized_key=':hidden'`)
	must(err)
	_, err = s.pool.Exec(ctx, `insert into qi.archive_labels(archive_id,label_id) select $1,id from qi.labels where normalized_key=':hidden'`, ids[1])
	must(err)
	actor, err := json.Marshal(manager)
	must(err)
	hooks := []string{"archive.imported"}
	_, err = s.UpdateConfig(ctx, admin, cfg, ConfigUpdate{RowVersion: 1, HookEvents: hooks, RunAs: actor})
	must(err)
	_, err = s.UpdateConfig(ctx, admin, cfg, ConfigUpdate{RowVersion: 2, HookEvents: hooks})
	must(err)
	if _, err := s.EnqueueBatch(ctx, manager, BatchInput{ConfigID: cfg, ArchiveIDs: ids}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("manual request was not rejected", err)
	}
	must(s.TriggerImported(ctx, lib, []uuid.UUID{ids[1], uuid.New()}))
	must(s.TriggerImported(ctx, lib, []uuid.UUID{ids[3], ids[1], uuid.New(), ids[0], ids[3]}))
	p, err := s.policy(ctx, manager)
	must(err)
	list, err := s.jobs.Visible(ctx, p, uuid.Nil, &lib, "", 30)
	must(err)
	if len(list) != 1 || *list[0].RequestedBy != manager {
		t.Fatal(list)
	}
	var payload batchPayload
	must(json.Unmarshal(list[0].Payload, &payload))
	if payload.ImportGroup == "" || !slices.Equal(payload.ArchiveIDs, []uuid.UUID{ids[3], ids[0]}) {
		t.Fatal(payload)
	}
	// Revoking the hook after enqueue also fences a waiting worker.
	_, err = s.UpdateConfig(ctx, admin, cfg, ConfigUpdate{RowVersion: 3, HookEvents: []string{}})
	must(err)
	j, err := s.jobs.Claim(ctx, uuid.New(), time.Minute)
	must(err)
	_, err = s.run(ctx, manager, RunInput{ArchiveID: ids[3], ConfigID: cfg, imported: true}, j)
	if !errors.Is(err, errConfigUnavailable) {
		t.Fatal(err)
	}
	_, err = s.UpdateConfig(ctx, admin, cfg, ConfigUpdate{RowVersion: 4, HookEvents: hooks, RunAs: actor})
	must(err)
	_, err = s.pool.Exec(ctx, `update qi.users set status='disabled' where id=$1`, manager)
	must(err)
	if err := s.TriggerImported(ctx, lib, ids); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("inactive actor silently ignored", err)
	}
}

func TestBatchLibraryAttribution(t *testing.T) {
	ctx := t.Context()
	s, admin, cfg, ids := batchFixture(t, `export default () => ({})`)
	var lib uuid.UUID
	if err := s.pool.QueryRow(ctx, `select library_id from qi.archives where id=$1`, ids[0]).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	queue := func(targets []uuid.UUID) *uuid.UUID {
		t.Helper()
		doc, err := s.EnqueueBatch(ctx, admin, BatchInput{ConfigID: cfg, ArchiveIDs: targets})
		if err != nil {
			t.Fatal(err)
		}
		job, err := s.jobs.Get(ctx, docID(t, doc))
		if err != nil {
			t.Fatal(err)
		}
		return job.LibraryID
	}
	if got := queue(ids); got == nil || *got != lib {
		t.Fatal(got)
	}
	var other uuid.UUID
	if err := s.pool.QueryRow(ctx, `insert into qi.libraries(name) values('second') returning id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `update qi.archives set library_id=$1 where id=$2`, other, ids[1]); err != nil {
		t.Fatal(err)
	}
	if got := queue(ids); got != nil {
		t.Fatal("mixed-library job attributed to one library", got)
	}
}

func TestImportHTTPQueueAcrossWorkers(t *testing.T) {
	ctx := t.Context()
	s, admin := loginService(t)
	s.jobs = jobs.NewStore(s.pool, nil)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := pluginTestArchive(t, s)
	var lib uuid.UUID
	must(s.pool.QueryRow(ctx, `select library_id from qi.archives where id=$1`, id).Scan(&lib))
	pkgs, err := s.SyncBuiltins(ctx, admin)
	must(err)
	login, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkgs[1]), Name: "disabled login"})
	must(err)
	link := docID(t, login)
	hooks := []string{"archive.imported"}
	_, err = s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkgs[2]), Name: "neo", Enabled: true, HookEvents: hooks, LoginConfigID: &link})
	must(err)
	for range 2 {
		must(s.TriggerImported(ctx, lib, []uuid.UUID{id}))
	}
	claim := func() *jobs.Job {
		t.Helper()
		j, err := s.jobs.Claim(ctx, uuid.New(), time.Minute)
		must(err)
		return j
	}
	// Even before a competing claim is committed, SKIP LOCKED must not
	// let a second worker grab a later import from the same plugin.
	tx, err := s.pool.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx)
	var head uuid.UUID
	must(tx.QueryRow(ctx, `select id from qi.jobs order by created_at,id limit 1 for update`).Scan(&head))
	if claim() != nil {
		t.Fatal("overtook locked queue head")
	}
	must(tx.Rollback(ctx))
	j := claim()
	if j == nil || j.ID != head || claim() != nil {
		t.Fatal("concurrent HTTP jobs")
	}
	var in batchPayload
	must(json.Unmarshal(j.Payload, &in))
	if in.ImportGroup == "" || in.AutoHTTPPlugin != "org.nitold.neo-ehentai" || in.DelayMS != 8000 || in.DryRun == nil || *in.DryRun {
		t.Fatal(in)
	}
	_, err = s.HandleBatch(ctx, *j, func(float64) {})
	if !errors.Is(err, errExecution) {
		t.Fatal(err)
	}
	var code string
	must(s.pool.QueryRow(ctx, `select error_code from qi.plugin_runs where job_id=$1`, head).Scan(&code))
	if code != "login_unavailable" {
		t.Fatal(code)
	}
	must(s.jobs.Fail(ctx, j.ID, *j.LeaseOwner, j.LeaseToken, "handler_failed", 0))
	if claim() != nil {
		t.Fatal("no quiet period after failure")
	}
	_, err = s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkgs[0]), Name: "date", Enabled: true, HookEvents: hooks})
	must(err)
	must(s.TriggerImported(ctx, lib, []uuid.UUID{id}))
	local := claim()
	if local == nil {
		t.Fatal("local job blocked by HTTP cooldown")
	}
	in = batchPayload{}
	must(json.Unmarshal(local.Payload, &in))
	if in.DelayMS != 0 || in.AutoHTTPPlugin != "" || in.ImportGroup == "" {
		t.Fatal(in)
	}
	_, err = s.pool.Exec(ctx, `update qi.jobs set finished_at=now()-interval '9 seconds' where id=$1`, head)
	must(err)
	next := claim()
	if next == nil || claim() != nil {
		t.Fatal("cooldown did not release exactly one job")
	}
	must(s.jobs.Complete(ctx, next.ID, *next.LeaseOwner, next.LeaseToken, nil))
	_, err = s.pool.Exec(ctx, `update qi.jobs set finished_at=now()-interval '9 seconds' where id=$1`, next.ID)
	must(err)
	if claim() != nil {
		t.Fatal("two plugins raced on the same import")
	}
	must(s.jobs.Complete(ctx, local.ID, *local.LeaseOwner, local.LeaseToken, nil))
	if claim() == nil {
		t.Fatal("local completion did not release the next plugin")
	}
}

func TestAutoNeoEHentaiFromScanToApply(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	ctx := t.Context()
	s, admin := loginService(t)
	s.jobs = jobs.NewStore(s.pool, nil)
	s.catalog = catalog.NewService(s.pool, s.loader, auth.ErrForbidden)
	s.Sources = source.Opener{}
	s.settings.LibraryRoot = t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var lib uuid.UUID
	must(s.pool.QueryRow(ctx, `insert into qi.libraries(name) values('books') returning id`).Scan(&lib))
	dir := filepath.Join(s.settings.LibraryRoot, "Synthetic title")
	must(os.Mkdir(dir, 0700))
	file, err := os.Create(filepath.Join(dir, "01.png"))
	must(err)
	must(png.Encode(file, image.NewGray(image.Rect(0, 0, 4, 4))))
	must(file.Close())
	b, err := builtin.Read("neo-ehentai")
	must(err)
	// Substitute only upstream responses. Exercise the shipped search, result
	// parser, original-cover broker, patch validation and real database apply.
	const request = `async function request(stage, url, options, fields = {}) {`
	script := strings.Replace(b.Source, request, request+`
	  if (stage === 'cover_hash' && /f_shash=[0-9a-f]{40}/.test(url)) return {url,headers:{},text:async()=>'<p>No hits found</p>'};
	  if (stage === 'title' && options.credentials === 'omit') return {url,headers:{},text:async()=>'<a href="/g/123/abc/"><div class="glink">Synthetic title</div></a>'};
	  if (stage === 'gdata') return {json:async()=>({gmetadata:[{gid:123,token:'abc',title:'Resolved',tags:['artist:example']}]})};
	  throw Error('unexpected request');`, 1)
	if script == b.Source {
		t.Fatal("offline fixture not installed")
	}
	pkg, err := s.Install(ctx, admin, b.Manifest, script)
	must(err)
	_, err = s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkg), Name: "Neo", Enabled: true, HookEvents: []string{"archive.imported"}, Config: Document(`{"strictMatch":true,"useCoverSearch":true}`)})
	must(err)
	var applied atomic.Int32
	s.AfterApply = func() { applied.Add(1) }
	scanner := catalog.NewScanner(s.pool, s.Sources, s.settings.LibraryRoot)
	scanner.OnArchivesCreated = func(ctx context.Context, lib uuid.UUID, ids []uuid.UUID) {
		if err := s.TriggerImported(ctx, lib, ids); err != nil {
			t.Error(err)
		}
	}
	runner := jobs.NewRunner(s.jobs, 2)
	runner.RegisterLibraryScan(scanner)
	runner.Register(jobs.KindPluginBatch, s.HandleBatch)
	_, _, err = s.jobs.Enqueue(ctx, jobs.EnqueueInput{Kind: jobs.KindLibraryScan, LibraryID: &lib, RequestedBy: &admin})
	must(err)
	work, stop := context.WithTimeout(ctx, 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); runner.Run(work) }()
	defer func() { stop(); <-done }()
	for {
		list, err := s.jobs.List(work, jobs.ListFilter{LibraryID: &lib, Kind: jobs.KindPluginBatch})
		must(err)
		if len(list) == 1 && list[0].FinishedAt != nil {
			j := list[0]
			runs, err := s.ListRuns(ctx, admin, RunFilter{JobID: &j.ID})
			must(err)
			if j.Status != "succeeded" || len(runs) != 1 || applied.Load() != 1 || !strings.Contains(string(runs[0]), "cover_hash") {
				t.Fatalf("%s %s runs=%s", j.Status, j.Result, runs)
			}
			var ok bool
			must(s.pool.QueryRow(ctx, `select not r.dry_run and r.changed and r.apply_status='applied' and a.title='Resolved' and a.source_url='https://e-hentai.org/g/123/abc/' and exists(select from qi.archive_labels al join qi.labels l on l.id=al.label_id where al.archive_id=a.id and l.normalized_key='artist:example') from qi.plugin_runs r join qi.archives a on a.id=r.archive_id where r.job_id=$1`, j.ID).Scan(&ok))
			if !ok {
				t.Fatal(string(runs[0]))
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}
