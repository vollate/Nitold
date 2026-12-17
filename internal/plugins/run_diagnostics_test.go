package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"nitold/internal/jobs"
)

func TestRunnerSafeFailures(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "runner"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = NewRunner("deno", "").ServeSocket(ctx, l) }()
	defer func() { stop(); <-done }()
	for _, endpoint := range []string{"", "unix://" + l.Addr().String()} {
		r := NewRunner("deno", endpoint)
		for _, tc := range []struct{ src, want string }{
			{`throw Object.assign(new Error('mock-detail'), {code:'auth_failed'})`, "auth_failed"},
			{`JSON.parse('{mock-detail')`, "parse_error"},
			{`throw Object.assign(new Error('mock-detail'), {code:'mock-detail'})`, "execution_failed"},
		} {
			var logs int
			_, err := r.Run(ctx, Invocation{Source: `export default () => {
				console.group('diagnostic'); console.assert(false, 'synthetic'); console.groupEnd(); ` + tc.src + `
			}`, TimeoutMs: 5000}, func(_ context.Context, method string, raw Document) (any, error) {
				if method != "log" || !validLog(raw) {
					t.Fatal("unexpected log frame")
				}
				logs++
				return nil, nil
			})
			if !errors.Is(err, errExecution) || err.Error() != tc.want || logs != 2 {
				t.Fatalf("want error %s and two flushed logs; got %d logs", tc.want, logs)
			}
		}
	}
}

func TestLogCredentialRedaction(t *testing.T) {
	b := invocationBroker{secretValues: map[string]struct{}{`mock"key`: {}, "123456789": {}}, logs: []Document{
		Document(`{"level":"warn","message":"echo: mock\"key","fields":{"Cookie":"omit","X-Api-Key":"omit","ipb_pass_hash":"omit","arg":"mock\"key","detail":123456789,"ok":true}}`),
	}}
	logs := b.safeLogs()
	if len(logs) != 1 || strings.Contains(string(logs[0]), "mock") || strings.Contains(string(logs[0]), "123456789") || strings.Contains(string(logs[0]), "omit") || !strings.Contains(string(logs[0]), "redacted") || !strings.Contains(string(logs[0]), `"ok":true`) {
		t.Fatal("unexpected sanitized log")
	}
	if validLog(Document(`{"level":"info","message":"not PG JSONB: \u0000"}`)) {
		t.Fatal("NUL log would roll back persistence")
	}
}

func TestExpiredPluginLeaseFinalizesRun(t *testing.T) {
	s, admin, cfg, ids := batchFixture(t, `export default () => ({})`)
	ctx := t.Context()
	doc, err := s.EnqueueBatch(ctx, admin, BatchInput{ConfigID: cfg, ArchiveIDs: ids[:1]})
	if err != nil {
		t.Fatal(err)
	}
	worker := uuid.New()
	j, err := s.jobs.Claim(ctx, worker, time.Minute)
	if err != nil || j == nil || j.ID != docID(t, doc) {
		t.Fatal("failed to claim", err)
	}
	if _, err := s.pool.Exec(ctx, `insert into qi.plugin_runs(config_id,plugin_id,job_id,archive_id,revision_id,requested_by,idempotency_key,config_version,grant_version,credential_version,metadata_version,labels_version)
 select c.id,c.plugin_id,$1,a.id,a.active_revision_id,$2,digest('mock','sha256'),c.row_version,c.grant_version,c.credential_version,a.metadata_version,a.labels_version
 from qi.plugin_configs c cross join qi.archives a where c.id=$3 and a.id=$4`, j.ID, admin, cfg, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `update qi.jobs set lease_until=now()-interval '1 second' where id=$1`, j.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.jobs.ReapExpired(ctx); err != nil || n != 1 {
		t.Fatal("failed to reap job", n, err)
	}
	job, err := s.jobs.Get(ctx, j.ID)
	var counts jobs.PluginCounts
	if err != nil || job.Status != "failed" || json.Unmarshal(job.Result, &counts) != nil || counts.Total != 1 || counts.Done != 0 {
		t.Fatal("expired job lost its summary or status", err)
	}
	list, err := s.ListRuns(ctx, admin, RunFilter{JobID: &j.ID})
	var run struct {
		Status string
		Code   string `json:"error_code"`
	}
	if err != nil || len(list) != 1 || json.Unmarshal(list[0], &run) != nil || run.Status != "failed" || run.Code != "lease_expired" {
		t.Fatal("expired run remains running", err)
	}
	if err := s.jobs.AppendOwnedEvent(ctx, *j, "plugin.progress", (jobs.PluginCounts{Total: 1, Done: 1, Changed: 1}).Event()); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatal("stale worker published progress", err)
	}
}

func TestEmptyPatchDoesNotSwallowBrokerFailure(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("requires Deno")
	}
	s, admin, cfg, ids := batchFixture(t, `export default async () => {
		try { await nitold.http.fetch('https://blocked.invalid/'); } catch {}
		return {};
	}`)
	// The config has no HTTP capability: the broker denies before any network I/O.
	_, err := s.RunArchive(t.Context(), admin, RunInput{ConfigID: cfg, ArchiveID: ids[0]})
	if !errors.Is(err, errExecution) || runErrorCode(err) != "permission_denied" {
		t.Fatal("a swallowed broker denial looked like a successful miss")
	}
}
