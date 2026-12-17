package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"nitold/internal/auth"
	"nitold/internal/catalog"
	"nitold/internal/jobs"
)

func batchFixture(t *testing.T, source string) (*Service, uuid.UUID, uuid.UUID, []uuid.UUID) {
	t.Helper()
	s, admin := loginService(t)
	s.jobs = jobs.NewStore(s.pool, nil)
	s.catalog = catalog.NewService(s.pool, s.loader, auth.ErrForbidden)
	ctx := t.Context()
	manifest, _, parsed := example(t)
	pkg, err := s.Install(ctx, admin, manifest, source)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := json.Marshal(parsed.Capabilities)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.CreateConfig(ctx, admin, ConfigInput{PluginID: docID(t, pkg), Name: "batch", Enabled: true, Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	var lib uuid.UUID
	if err = s.pool.QueryRow(ctx, `insert into qi.libraries(name) values('mock') returning id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	var archives []uuid.UUID
	for _, title := range []string{"changed", "same", "miss", "bad"} {
		a, r := uuid.New(), uuid.New()
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{`insert into qi.archives(id,library_id,title,title_sort) values($1,$2,$3,$3)`, []any{a, lib, title}},
			{`insert into qi.archive_revisions(id,archive_id,revision_no,format,status,source_bytes,page_count,manifest_sha256,published_at,budget_checked) values($1,$2,1,'zip','ready',1,1,decode(repeat('ab',32),'hex'),now(),true)`, []any{r, a}},
			{`update qi.archives set active_revision_id=$1,status='ready' where id=$2`, []any{r, a}},
		} {
			if _, err := s.pool.Exec(ctx, stmt.q, stmt.args...); err != nil {
				t.Fatal(err)
			}
		}
		archives = append(archives, a)
	}
	return s, admin, docID(t, cfg), archives
}

func TestBatchHistoryAndPartialFailure(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	s, admin, cfg, ids := batchFixture(t, `export default async () => {
		const {title} = await nitold.archive.getMeta();
		console.info('starting', {notSerialized: true});
		await new Promise(resolve => setTimeout(resolve, 200));
		nitold.log.info('complete', {title});
		if (title === 'bad') { JSON.parse('{invalid'); }
		if (title === 'miss') return {};
		return {title: title === 'changed' ? 'updated' : title};
	}`)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	queue := func(ids []uuid.UUID, dry bool, delayMS int) uuid.UUID {
		t.Helper()
		d, err := s.EnqueueBatch(ctx, admin, BatchInput{ConfigID: cfg, ArchiveIDs: ids, DryRun: &dry, DelayMS: delayMS})
		if err != nil {
			t.Fatal(err)
		}
		return docID(t, d)
	}
	id := queue(ids, true, 0)
	if v, err := s.ListRuns(ctx, admin, RunFilter{JobID: &id, Limit: 200}); err != nil || v == nil || len(v) != 0 {
		t.Fatal("queued batch should have an empty history", len(v), err)
	}
	runner := jobs.NewRunner(s.jobs, 1)
	runner.Register(jobs.KindPluginBatch, s.HandleBatch)
	wait := make(chan struct{})
	go func() { defer close(wait); runner.Run(ctx) }()
	defer func() { cancel(); <-wait }()
	var observedRunning bool
	waitJob := func(id uuid.UUID) jobs.Job {
		t.Helper()
		for ctx.Err() == nil {
			j, e := s.jobs.Get(ctx, id)
			if e != nil {
				t.Fatal(e)
			}
			if j.FinishedAt != nil {
				return j
			}
			if !observedRunning {
				runs, e := s.ListRuns(ctx, admin, RunFilter{JobID: &id, Limit: 200})
				if e != nil {
					t.Fatal(e)
				}
				for _, raw := range runs {
					var r struct{ Status string }
					if json.Unmarshal(raw, &r) != nil {
						t.Fatal("invalid run")
					}
					observedRunning = observedRunning || r.Status == "running"
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("batch did not finish")
		return jobs.Job{}
	}
	assertCounts := func(j jobs.Job, status string, want jobs.PluginCounts) {
		t.Helper()
		var counts struct {
			jobs.PluginCounts
			Completed int
		}
		if err := json.Unmarshal(j.Result, &counts); err != nil || j.Status != status || counts.PluginCounts != want || counts.Completed != want.Done {
			t.Fatalf("unexpected job state: %s %s, %v", j.Status, j.Result, err)
		}
	}
	j := waitJob(id)
	assertCounts(j, "failed", jobs.PluginCounts{Done: 4, Total: 4, Failed: 1, Changed: 1, Unchanged: 2})
	if j.Progress != 1 || j.ErrorCode == nil || !observedRunning {
		t.Fatal("missing terminal error, progress, or running run")
	}
	runs, err := s.ListRuns(ctx, admin, RunFilter{JobID: &id, Limit: 200})
	if err != nil || len(runs) != 4 {
		t.Fatal("missing runs", len(runs), err)
	}
	for _, raw := range runs {
		var r struct {
			JobID        uuid.UUID `json:"job_id"`
			ArchiveTitle string    `json:"archive_title"`
			ErrorCode    *string   `json:"error_code"`
			Status       string
			ApplyStatus  string `json:"apply_status"`
			PatchDiff    *Diff  `json:"patch_diff"`
			Changed      *bool
			Logs         []struct{ Message string }
		}
		if json.Unmarshal(raw, &r) != nil || r.JobID != id || len(r.Logs) != 2 || r.Logs[0].Message != "starting [object]" || r.Logs[1].Message != "complete" {
			t.Fatal("unexpected run or missing ordered logs")
		}
		if r.ArchiveTitle == "bad" {
			if r.Status != "failed" || r.ErrorCode == nil || *r.ErrorCode != "parse_error" {
				t.Fatal("expected safe parse error")
			}
		} else if r.Status != "succeeded" || r.ErrorCode != nil || r.Changed == nil || *r.Changed != (r.ArchiveTitle == "changed") {
			t.Fatal("unexpected success outcome")
		} else if *r.Changed && (r.ApplyStatus != "preview" || r.PatchDiff == nil) ||
			!*r.Changed && (r.ApplyStatus != "none" || r.PatchDiff != nil) {
			t.Fatal("unchanged run must not offer a preview")
		}
	}
	events, err := s.jobs.PublicEventsAfter(ctx, id, 0, 64)
	if err != nil || len(events) != 4 {
		t.Fatal("expected only progress events", len(events), err)
	}
	for i, ev := range events {
		var p jobs.PluginCounts
		if ev.EventType != "plugin.progress" || json.Unmarshal(ev.Payload, &p) != nil || p.Total != 4 || p.Done != i+1 || p.Done != p.Changed+p.Unchanged+p.Failed {
			t.Fatal("invalid progress event")
		}
	}
	var beforeVersion int
	if err := s.pool.QueryRow(ctx, `select metadata_version from qi.archives where id=$1`, ids[1]).Scan(&beforeVersion); err != nil {
		t.Fatal(err)
	}
	apply := queue(ids[:2], false, 100)
	assertCounts(waitJob(apply), "succeeded", jobs.PluginCounts{Done: 2, Total: 2, Changed: 1, Unchanged: 1})
	var spaced bool
	err = s.pool.QueryRow(ctx, `select b.started_at >= a.finished_at + interval '100 milliseconds'
		from qi.plugin_runs a join qi.plugin_runs b on b.job_id=a.job_id
		where a.job_id=$1 and a.archive_id=$2 and b.archive_id=$3`, apply, ids[0], ids[1]).Scan(&spaced)
	if err != nil || !spaced {
		t.Fatal("delay must start after the preceding work finishes", err)
	}
	var first, second string
	var version int
	if err := s.pool.QueryRow(ctx, `select a.title,b.title,b.metadata_version from qi.archives a cross join qi.archives b where a.id=$1 and b.id=$2`, ids[0], ids[1]).Scan(&first, &second, &version); err != nil || first != "updated" || second != "same" || version != beforeVersion {
		t.Fatal("actual metadata change or no-op version mismatch", err)
	}
	var audits int
	if err := s.pool.QueryRow(ctx, `select count(*) from qi.audit_events where action='plugin.apply'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatal("no-op auto-apply must not write an apply audit", err)
	}
	for _, test := range []struct {
		archive uuid.UUID
		status  string
	}{{ids[0], "applied"}, {ids[1], "none"}} {
		rows, err := s.ListRuns(ctx, admin, RunFilter{JobID: &apply, ArchiveID: &test.archive})
		var r struct {
			ApplyStatus string `json:"apply_status"`
		}
		if err != nil || len(rows) != 1 || json.Unmarshal(rows[0], &r) != nil || r.ApplyStatus != test.status {
			t.Fatal("unexpected batch apply state", err)
		}
	}
	for _, extra := range []RunFilter{{JobID: &apply, ArchiveID: &ids[0]}, {JobID: &id, ArchiveID: &ids[0]}, {JobID: &id, ConfigID: &cfg, Limit: 1}} {
		if rows, err := s.ListRuns(ctx, admin, extra); len(rows) != 1 || err != nil {
			t.Fatal("run filters did not narrow results", len(rows), err)
		}
	}
}

func TestBatchDelayBounds(t *testing.T) {
	in := BatchInput{ArchiveIDs: []uuid.UUID{uuid.New()}}
	for _, ms := range []int{-1, 0, 1, 600_000, 600_001} {
		in.DelayMS = ms
		if in.valid() != (ms >= 0 && ms <= 600_000) {
			t.Errorf("unexpected validation for delay_ms=%d", ms)
		}
	}
}

func TestBatchUnavailableAndCancellation(t *testing.T) {
	s, admin, cfg, ids := batchFixture(t, `export default () => ({})`)
	ctx := t.Context()
	enqueue := func() uuid.UUID {
		t.Helper()
		d, err := s.EnqueueBatch(ctx, admin, BatchInput{ConfigID: cfg, ArchiveIDs: ids[:1]})
		if err != nil {
			t.Fatal(err)
		}
		return docID(t, d)
	}
	worker := uuid.New()
	id := enqueue()
	if _, err := s.pool.Exec(ctx, `update qi.plugin_configs set enabled=false where id=$1`, cfg); err != nil {
		t.Fatal(err)
	}
	j, err := s.jobs.Claim(ctx, worker, time.Minute)
	if err != nil || j == nil || j.ID != id {
		t.Fatal("failed to claim job", err)
	}
	v, err := s.HandleBatch(ctx, *j, func(float64) {})
	if !errors.Is(err, errExecution) || v != (jobs.PluginCounts{Done: 1, Total: 1, Failed: 1}) {
		t.Fatal("disabled config not recorded as failure")
	}
	if err := s.jobs.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.jobs.Fail(ctx, id, worker, j.LeaseToken, "", 0); err != nil {
		t.Fatal(err)
	}
	ended, err := s.jobs.Get(ctx, id)
	if err != nil || ended.Status != "cancelled" || ended.ErrorCode != nil {
		t.Fatal("job did not settle as cancelled", err)
	}
	var summary jobs.PluginCounts
	if json.Unmarshal(ended.Result, &summary) != nil || summary.Failed != 1 || summary.Done != 1 {
		t.Fatal("cancel lost partial summary")
	}
	rows, err := s.ListRuns(ctx, admin, RunFilter{JobID: &id})
	if err != nil || len(rows) != 1 {
		t.Fatal("missing config failure history", err)
	}
	var run struct {
		ErrorCode string `json:"error_code"`
	}
	if json.Unmarshal(rows[0], &run) != nil || run.ErrorCode != "config_unavailable" {
		t.Fatal("missing config failure code")
	}
}
