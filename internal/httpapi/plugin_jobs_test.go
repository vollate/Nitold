package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/config"
	"nitold/internal/jobs"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/plugins"
)

func TestMissingPluginSchema(t *testing.T) {
	// Simulate the old projection on a private cluster, without changing tables.
	pool := jobstest.Pool(t)
	_, err := pool.Exec(t.Context(), `select changed from (select id from qi.plugin_runs) old_runs`)
	w := httptest.NewRecorder()
	if e := pluginResult(w, 200, "", nil, err); e != nil || w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), `"plugin_schema_mismatch"`) || strings.Contains(w.Body.String(), "changed") {
		t.Fatal("missing plugin column should return a safe migration diagnostic")
	}
}

func TestPluginJobHistoryACL(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	execSQL := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		check(err)
	}
	cfg := config.Config{PluginsEnabled: true, PublicBaseURL: "https://test.invalid", RateLimitKey: []byte("mock"), SessionIdleTTL: time.Hour, SessionAbsoluteTTL: time.Hour, Argon2: config.Argon2Params{MemoryKiB: 32, Iterations: 1}}
	authn, err := auth.NewService(pool, cfg, nil)
	check(err)
	a := API{Config: cfg, Pool: pool, ACL: authz.NewLoader(pool), Cache: cache.NewAuthCache(time.Minute, nil), Limiter: cache.NewRateLimiter(nil, cfg.RateLimitKey), Auth: authn, Jobs: jobs.NewStore(pool, nil)}
	a.Plugins = plugins.NewService(pool, a.ACL, nil, cfg, a.Jobs)
	router := a.Router()
	user := func(role, name string) (uuid.UUID, string, string) {
		t.Helper()
		id, sid := uuid.New(), uuid.New()
		token, hash, err := auth.GenerateToken()
		check(err)
		csrf, csrfHash, err := auth.GenerateCSRF(sid)
		check(err)
		execSQL(`insert into qi.users(id,login_key,display_name,role) values($1,$2,$2,$3)`, id, name, role)
		execSQL(`insert into qi.sessions(id,user_id,token_hash,csrf_hash,session_epoch,expires_at,idle_expires_at) values($1,$2,$3,$4,1,now()+interval '1 hour',now()+interval '1 hour')`, sid, id, hash[:], csrfHash[:])
		return id, token, csrf
	}
	manager, ownToken, _ := user("manager", "requester")
	peer, peerToken, _ := user("manager", "peer")
	admin, adminToken, adminCSRF := user("admin", "admin")
	_, userToken, _ := user("user", "reader")
	lib, archive, rev, pkg, configID, job, run := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	execSQL(`insert into qi.libraries(id,name) values($1,'Mock library')`, lib)
	execSQL(`insert into qi.library_grants(library_id,user_id,can_manage) values($1,$2,true),($1,$3,true)`, lib, manager, peer)
	execSQL(`insert into qi.archives(id,library_id,title,title_sort) values($1,$2,'Mock archive','mock archive')`, archive, lib)
	execSQL(`insert into qi.archive_revisions(id,archive_id,revision_no,format,status,source_bytes,page_count,manifest_sha256,published_at,budget_checked) values($1,$2,1,'zip','ready',1,1,decode(repeat('ab',32),'hex'),now(),true)`, rev, archive)
	execSQL(`update qi.archives set active_revision_id=$1,status='ready' where id=$2`, rev, archive)
	execSQL(`insert into qi.js_plugins(id,plugin_key,version,display_name,entry_source,manifest,package_sha256) values($1,'test.plugin','1.0.0','Mock','fake','{}',digest('mock','sha256'))`, pkg)
	execSQL(`insert into qi.plugin_configs(id,plugin_id,name) values($1,$2,'Mock')`, configID, pkg)
	execSQL(`insert into qi.jobs(id,kind,requested_by,status,finished_at,result,payload) values($1,'plugin.batch',$2,'failed',now(),'{"done":1,"total":1,"failed":1,"changed":0,"unchanged":0,"completed":1,"unsafe":"mock-private-result"}',jsonb_build_object('archive_ids', jsonb_build_array($3::uuid)))`, job, manager, archive)
	execSQL(`insert into qi.plugin_runs(id,config_id,plugin_id,job_id,archive_id,revision_id,requested_by,idempotency_key,config_version,grant_version,credential_version,metadata_version,labels_version,status,finished_at,error_code) values($1,$2,$3,$4,$5,$6,$7,digest('fake','sha256'),1,1,1,1,1,'failed',now(),'parse_error')`, run, configID, pkg, job, archive, rev, manager)
	_, err = a.Jobs.AppendEvent(ctx, job, "plugin.progress", map[string]any{"done": 1, "total": 1, "failed": 1, "changed": 0, "unchanged": 0, "title": "mock-private-event"})
	check(err)
	_, err = a.Jobs.AppendEvent(ctx, job, "plugin.log", map[string]any{"run_id": run, "log": map[string]string{"level": "warn", "message": "synthetic-log"}})
	check(err)

	get := func(token, path string, status int) string {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		r := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil).WithContext(wait)
		r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: token})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: HTTP %d, want %d", path, w.Code, status)
		}
		return w.Body.String()
	}
	path := "/plugins/runs?limit=200&job_id="
	for _, bad := range []string{"", "not-a-uuid", "%zz", uuid.Nil.String(), job.String() + "&job_id=" + job.String()} {
		get(ownToken, path+bad, 400)
	}
	get(userToken, path+job.String(), 403)
	read := func(token string, id uuid.UUID, wantRuns int, wantLogs bool) {
		t.Helper()
		var rows struct {
			Items []struct {
				Title string    `json:"archive_title"`
				Job   uuid.UUID `json:"job_id"`
				Logs  []struct{ Message string }
			}
		}
		check(json.Unmarshal([]byte(get(token, path+id.String(), 200)), &rows))
		if rows.Items == nil || len(rows.Items) != wantRuns {
			t.Fatal("unexpected set of visible runs")
		}
		if wantRuns == 0 {
			return
		}
		r := rows.Items[0]
		if r.Title != "Mock archive" || r.Job != job || (len(r.Logs) == 1) != wantLogs || wantLogs && r.Logs[0].Message != "synthetic-log" {
			t.Fatal("unexpected run projection")
		}
	}
	read(ownToken, job, 1, true)
	read(peerToken, job, 1, false)
	read(adminToken, job, 1, true)
	read(ownToken, uuid.New(), 0, false)
	// Restrict label visibility while the requester's generic job remains visible.
	execSQL(`update qi.libraries set default_label_visible=false where id=$1`, lib)
	read(ownToken, job, 0, false)
	read(adminToken, job, 1, true)
	for _, token := range []string{ownToken, adminToken} {
		body := get(token, "/jobs/"+job.String()+"/events", 200)
		for _, private := range []string{"plugin.log", "synthetic-log", "Mock archive", archive.String(), run.String(), "mock-private"} {
			if strings.Contains(body, private) {
				t.Fatal("SSE exposed private fields")
			}
		}
		if !strings.Contains(body, "plugin.progress") || !strings.Contains(body, `"done":1`) || !strings.Contains(body, "event: status") || !strings.Contains(body, `"status":"failed"`) {
			t.Fatal("missing progress or terminal status")
		}
	}

	// Exercise the real batch POST, worker, Deno and history GET with NeoEHentai.
	// One work has no usable title and the other has no HTTP grant, so neither
	// can contact a gallery. The separate plugin tests mock successful HTTP.
	if _, err := exec.LookPath("deno"); err != nil {
		t.Log("skipping real worker round trip: requires Deno")
		return
	}
	miss, missRev := uuid.New(), uuid.New()
	execSQL(`insert into qi.archives(id,library_id,title,title_sort) values($1,$2,'---','---')`, miss, lib)
	execSQL(`insert into qi.archive_revisions(id,archive_id,revision_no,format,status,source_bytes,page_count,manifest_sha256,published_at,budget_checked) values($1,$2,1,'zip','ready',1,1,decode(repeat('ab',32),'hex'),now(),true)`, missRev, miss)
	execSQL(`update qi.archives set active_revision_id=$1,status='ready' where id=$2`, missRev, miss)
	installed, err := a.Plugins.InstallBuiltin(ctx, admin, "neo-ehentai")
	check(err)
	idOf := func(raw plugins.Document) uuid.UUID {
		var doc struct{ ID uuid.UUID }
		check(json.Unmarshal(raw, &doc))
		if doc.ID == uuid.Nil {
			t.Fatal("missing fixture ID")
		}
		return doc.ID
	}
	configured, err := a.Plugins.CreateConfig(ctx, admin, plugins.ConfigInput{PluginID: idOf(installed), Name: "Offline", Enabled: true,
		Config: plugins.Document(`{"useCoverSearch":false}`), Grants: plugins.Document(`{"archive.read":["meta"]}`)})
	check(err)
	postPlugin := func(endpoint string, input any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		check(err)
		post := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/"+endpoint, strings.NewReader(string(body))).WithContext(ctx)
		post.Header.Set("Origin", cfg.PublicBaseURL)
		post.Header.Set("Content-Type", "application/json")
		post.Header.Set("X-CSRF-Token", adminCSRF)
		post.AddCookie(&http.Cookie{Name: a.cookieName(), Value: adminToken})
		res := httptest.NewRecorder()
		router.ServeHTTP(res, post)
		return res
	}
	res := postPlugin("runs", map[string]any{"config_id": idOf(configured), "archive_id": archive, "dry_run": true})
	failedJob, err := uuid.Parse(res.Header().Get("X-Nitold-Job-ID"))
	check(err)
	if res.Code != http.StatusBadGateway || !strings.Contains(res.Body.String(), `"permission_denied"`) {
		t.Fatal("missing single-run failure reason")
	}
	if history := get(adminToken, path+failedJob.String(), 200); !strings.Contains(history, `"request_denied"`) || strings.Contains(history, "synthetic-log") {
		t.Fatal("failed request did not identify its own diagnostics")
	}
	enqueue := func(input any, wantDelay int) jobDTO {
		t.Helper()
		res := postPlugin("batch", input)
		if res.Code != http.StatusAccepted {
			t.Fatalf("batch POST returned %d", res.Code)
		}
		var queued struct {
			Job struct {
				jobDTO
				Payload plugins.BatchInput `json:"payload"`
			}
		}
		check(json.Unmarshal(res.Body.Bytes(), &queued))
		if queued.Job.Payload.DelayMS != wantDelay {
			t.Fatalf("queued delay_ms = %d, want %d", queued.Job.Payload.DelayMS, wantDelay)
		}
		return queued.Job.jobDTO
	}
	batchConfigID := idOf(configured)
	enqueue(map[string]any{"config_id": batchConfigID, "archive_ids": []uuid.UUID{miss}}, 8000)
	queued := enqueue(plugins.BatchInput{ConfigID: batchConfigID, ArchiveIDs: []uuid.UUID{archive, miss}, DelayMS: 0}, 0)
	if queued.ID == uuid.Nil || queued.Kind != jobs.KindPluginBatch || queued.Status != "queued" {
		t.Fatal("batch POST did not return a linked queued job")
	}
	runCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	runner := jobs.NewRunner(a.Jobs, 1)
	runner.Register(jobs.KindPluginBatch, a.Plugins.HandleBatch)
	stopped := make(chan struct{})
	go func() { defer close(stopped); runner.Run(runCtx) }()
	defer func() { stop(); <-stopped }()
	for {
		j, err := a.Jobs.Get(runCtx, queued.ID)
		check(err)
		if j.FinishedAt != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var finished jobDTO
	check(json.Unmarshal([]byte(get(adminToken, "/jobs/"+queued.ID.String(), 200)), &finished))
	var summary struct {
		jobs.PluginCounts
		Completed int
	}
	check(json.Unmarshal(finished.Result, &summary))
	if finished.Status != "failed" || finished.Progress != 1 || summary.Completed != 2 || summary.PluginCounts != (jobs.PluginCounts{Done: 2, Total: 2, Failed: 1, Unchanged: 1}) {
		t.Fatal("wrong terminal outcome for failure plus ordinary miss")
	}
	var history struct {
		Items []struct {
			ArchiveID   uuid.UUID `json:"archive_id"`
			Title       string    `json:"archive_title"`
			Status      string
			ApplyStatus string `json:"apply_status"`
			ErrorCode   string `json:"error_code"`
			Logs        []struct{ Fields struct{ Event string } }
		}
	}
	check(json.Unmarshal([]byte(get(adminToken, path+queued.ID.String(), 200)), &history))
	if len(history.Items) != 2 {
		t.Fatal("real worker did not persist both runs")
	}
	for _, run := range history.Items {
		if run.ApplyStatus != "none" || len(run.Logs) == 0 {
			t.Fatal("unexpected apply state or missing run logs")
		}
		event := run.Logs[len(run.Logs)-1].Fields.Event
		switch run.ArchiveID {
		case miss:
			if run.Title != "---" || run.Status != "succeeded" || run.ErrorCode != "" || event != "no_match" {
				t.Fatal("miss was not stored as a successful no-op")
			}
		case archive:
			if run.Title != "Mock archive" || run.Status != "failed" || run.ErrorCode != "permission_denied" || event != "error" {
				t.Fatal("permission failure was not diagnosable")
			}
		default:
			t.Fatal("unexpected archive in job history")
		}
	}
}
