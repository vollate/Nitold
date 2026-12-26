package integration

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"nitold/internal/app"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginRuntimeUnavailable(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("requires PostgreSQL and Redis")
	}
	for _, mode := range []string{"local", "sidecar"} {
		t.Run(mode, func(t *testing.T) {
			cfg, _ := database(t, owner, redis)
			cfg.PluginsEnabled = true
			if mode == "local" {
				cfg.DenoBin = filepath.Join(t.TempDir(), "missing-deno")
			} else {
				cfg.PluginEndpoint = "unix://" + filepath.Join(t.TempDir(), "missing.sock")
			}
			ts := httptest.NewUnstartedServer(nil)
			cfg.PublicBaseURL = "https://" + ts.Listener.Addr().String()
			a, err := app.New(t.Context(), cfg)
			check(t, err)
			defer a.Close()
			_, err = a.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
			check(t, err)
			ts.Config.Handler = a.Handler
			ts.StartTLS()
			defer ts.Close()
			h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
			boss := h.login("admin")
			runtime := h.get("plugins/configs", boss)["runtime"].(obj)
			assertFields(t, runtime, obj{"enabled": true, "available": false})
			pkg := h.post("admin/plugins", 201, obj{"builtin_name": "eh-login"}, boss)
			login := h.post("admin/plugin-configs", 201, obj{"plugin_id": pkg["id"], "name": "Login"}, boss)
			result := h.post("admin/plugin-configs/"+login["id"].(string)+"/test-login", 503, obj{}, boss)
			assertFields(t, result, obj{"code": "plugin_runtime_unavailable"})
		})
	}
}

func TestPlugins(t *testing.T) {
	owner, redis := os.Getenv("NITOLD_TEST_DATABASE_URL"), os.Getenv("NITOLD_TEST_REDIS_URL")
	if owner == "" || redis == "" {
		t.Skip("requires PostgreSQL and Redis")
	}
	if _, e := exec.LookPath("deno"); e != nil {
		t.Skip("requires Deno")
	}
	cfg, _ := database(t, owner, redis)
	cfg.PluginsEnabled = true
	cfg.PluginsDevDir = "../../sdk/plugin/examples"
	cfg.VaultKEK = []byte(strings.ReplaceAll(uuid.NewString(), "-", ""))
	cfg.LibraryRoot = t.TempDir()
	comics(t, cfg.LibraryRoot)
	ts := httptest.NewUnstartedServer(nil)
	defer ts.Close()
	cfg.PublicBaseURL = "https://" + ts.Listener.Addr().String()
	app, e := app.New(t.Context(), cfg)
	check(t, e)
	defer app.Close()
	_, e = app.Auth.BootstrapAdmin(t.Context(), "admin", "Admin", "secret")
	check(t, e)
	ts.Config.Handler = app.Handler
	ts.StartTLS()
	h := apiTest{t, ts.URL, cfg.PublicBaseURL, ts.Client()}
	boss := h.login("admin")
	lib := h.post("admin/libraries", 201, obj{"name": "Plugins", "root_path": "main", "auto_timestamp_new_archives": false}, boss)["id"].(string)
	mgrID := h.post("admin/users", 201, obj{"name": "Manager", "login": "manager", "role": "manager", "password": "secret"}, boss)["id"]
	h.post("admin/libraries/"+lib+"/grants", 204, obj{"user_id": mgrID, "can_manage": true}, boss)
	mgr := h.login("manager")
	h.post("admin/users", 201, obj{"name": "Reader", "login": "reader", "role": "user", "password": "secret"}, boss)
	reader := h.login("reader")
	h.post("libraries/"+lib+"/scan", 200, nil, boss)
	books := h.get("archives?library_id="+lib, mgr)["items"].([]any)
	id := books[0].(obj)["id"].(string)
	other := books[1].(obj)["id"].(string)
	name := "[Group (Artist)] New Title [English]"
	h.mutate("PATCH", "archives/"+id, 200, obj{"title": name}, mgr)
	items := h.get("admin/plugins", boss)
	if len(items["dev_items"].([]any)) != 1 {
		t.Fatal(items)
	}
	// Freshly seeded packages must compare equal in the admin inventory.
	installed := map[string]any{}
	for _, item := range items["items"].([]any) {
		p := item.(obj)
		installed[p["plugin_key"].(string)] = p["package_sha256"]
	}
	for _, item := range items["builtin_items"].([]any) {
		b := item.(obj)
		id := b["manifest"].(obj)["id"].(string)
		if b["package_sha256"] == nil || b["package_sha256"] != installed[id] {
			t.Fatalf("built-in hash mismatch for %s", id)
		}
	}
	pkg := h.post("admin/plugins", 201, obj{"dev_dir_name": "title-tagger"}, boss)
	h.post("admin/plugin-configs", 400, obj{"plugin_id": pkg["id"], "library_id": lib, "name": "Offline"}, boss)
	created := h.post("admin/plugin-configs", 201, obj{"plugin_id": pkg["id"], "enabled": true, "grants": pkg["manifest"].(obj)["capabilities"]}, boss)
	assertFields(t, created, obj{"name": "Title Tagger", "library_id": nil})
	cfgID := created["id"].(string)
	configPath := "admin/plugin-configs/" + cfgID
	h.post("admin/plugin-configs", 409, obj{"plugin_id": pkg["id"], "library_id": nil, "name": "Duplicate"}, boss)
	h.mutate("PATCH", configPath, 400, obj{"row_version": 1, "library_id": lib}, boss)
	h.mutate("PUT", configPath+"/secrets/token", 204, obj{"value": "unique-private-value"}, boss)
	secrets := h.get(configPath+"/secrets", boss)["items"].([]any)
	b, e := json.Marshal(secrets)
	check(t, e)
	if strings.Contains(string(b), "unique-private-value") || len(secrets) != 1 || len(secrets[0].(obj)) != 4 {
		t.Fatal("leaked or missing secret metadata")
	}
	configs := h.get("plugins/configs?library_id="+lib, mgr)
	runtime := configs["runtime"].(obj)
	assertFields(t, runtime, obj{"enabled": true, "available": true})
	if len(configs) != 2 || len(runtime) != 2 || len(configs["items"].([]any)) != 1 {
		t.Fatal("unexpected runnable configs", configs)
	}
	item := configs["items"].([]any)[0].(obj)
	assertFields(t, item, obj{"id": cfgID, "plugin_id": pkg["id"], "plugin_key": pkg["plugin_key"], "library_id": nil, "name": "Title Tagger", "enabled": true, "version": pkg["version"], "description": "", "input_schema": nil, "builtin_differs": false})
	if len(item) != 11 || len(item["types"].([]any)) != 2 {
		t.Fatal("unexpected runnable config fields", item)
	}
	h.call("GET", "/api/v1/plugins/configs?library_id="+lib, 403, nil, reader, "")
	input := obj{"config_id": cfgID, "archive_id": id, "dry_run": true}
	h.post("plugins/runs", 403, input, reader)
	run := h.post("plugins/runs", 201, input, mgr)
	assertFields(t, run, obj{"apply_status": "preview", "status": "succeeded", "dry_run": true})
	before := h.get("archives/"+id, mgr)
	assertFields(t, before, obj{"title": name})
	assertUntagged(t, before)
	runPath := "plugins/runs/" + run["id"].(string)
	h.post(runPath+"/apply", 403, nil, reader)
	applied := h.post(runPath+"/apply", 200, nil, mgr)
	assertFields(t, applied, obj{"apply_status": "applied", "dry_run": false, "applied_by": mgrID})
	if applied["audit_event_id"] == nil {
		t.Fatal("missing audit id")
	}
	after := h.get("archives/"+id, mgr)
	assertFields(t, after, obj{"title": "New Title", "is_untagged": false})
	keys := map[string]bool{}
	for _, label := range after["labels"].([]any) {
		keys[label.(obj)["normalized_key"].(string)] = true
	}
	for _, key := range []string{"artist:artist", "group:group", "language:english"} {
		if !keys[key] {
			t.Fatalf("missing %s in %v", key, keys)
		}
	}
	if keys[":untag"] {
		t.Fatal("system label retained")
	}
	var audit bool
	check(t, app.Pool.QueryRow(t.Context(), `select exists(select from qi.audit_events where action='plugin.apply' and object_id=$1 and actor_user_id=$2)`, id, mgrID).Scan(&audit))
	if !audit {
		t.Fatal("missing audit event")
	}
	h.post(runPath+"/apply", 409, nil, mgr)
	// The first application removed the tagger's input pattern. Restore it
	// so the following decisions exercise actual previews, not no-op runs.
	h.mutate("PATCH", "archives/"+id, 200, obj{"title": name}, mgr)
	stale := h.post("plugins/runs", 201, input, mgr)
	assertFields(t, stale, obj{"apply_status": "preview"})
	h.mutate("PATCH", "archives/"+id, 200, obj{"description": "concurrent edit"}, mgr)
	h.post("plugins/runs/"+stale["id"].(string)+"/apply", 409, nil, mgr)
	h.post("plugins/runs/"+stale["id"].(string)+"/reject", 200, nil, mgr)
	h.mutate("PATCH", "archives/"+other, 200, obj{"title": "[Group (Artist)] Other [English]"}, mgr)
	job := h.post("plugins/batch", 202, obj{"config_id": cfgID, "archive_ids": []string{id, other}, "dry_run": false}, mgr)["job"].(obj)
	h.stream(job["id"].(string), mgr, "")
	assertFields(t, h.get("jobs/"+job["id"].(string), mgr), obj{"status": "succeeded", "kind": "plugin.batch"})
	var n int
	check(t, app.Pool.QueryRow(t.Context(), `select count(*) from qi.plugin_runs where job_id=$1 and apply_status='applied'`, job["id"]).Scan(&n))
	if n != 2 {
		t.Fatal("expected two applied batch runs", n)
	}
	// A manager without a library grant must not see or act on another scope's runs.
	h.post("admin/users", 201, obj{"name": "Outside", "login": "outside", "role": "manager", "password": "secret"}, boss)
	outside := h.login("outside")
	h.call("GET", "/api/v1/plugins/configs", 403, nil, outside, "")
	h.call("GET", "/api/v1/plugins/configs?library_id="+lib, 403, nil, outside, "")
	h.post("plugins/runs", 404, input, outside)
	h.post(runPath+"/apply", 404, nil, outside)
	if len(h.get("plugins/runs?archive_id="+id, outside)["items"].([]any)) != 0 {
		t.Fatal("run leaked outside scope")
	}
	h.mutate("PATCH", "archives/"+id, 200, obj{"title": name}, mgr)
	preview := h.post("plugins/runs", 201, input, mgr)
	assertFields(t, preview, obj{"apply_status": "preview"})
	h.mutate("DELETE", configPath+"/secrets/token", 204, nil, boss)
	h.post("plugins/runs/"+preview["id"].(string)+"/apply", 409, nil, mgr)
	revoked := h.get(configPath+"/secrets", boss)["items"].([]any)[0].(obj)
	if revoked["revoked_at"] == nil || revoked["row_version"] != 2. {
		t.Fatal(revoked)
	}
	changed := h.mutate("PATCH", configPath, 200, obj{"row_version": 1, "grants": obj{}, "name": "Old client"}, boss)
	assertFields(t, changed, obj{"row_version": 2., "grant_version": 2., "credential_version": 3., "name": "Title Tagger"})
	h.mutate("PATCH", configPath, 409, obj{"row_version": 1, "enabled": false}, boss)
	// Exercise package upload, binary RPC results, basename projection and bounded job logs.
	manifest := pkg["manifest"].(obj)
	manifest["id"] = "org.nitold.image-probe"
	grants := obj{"archive.read": []string{"meta", "coverThumb", "imageHash"}, "metadata.write": []string{"description"}}
	manifest["capabilities"] = grants
	src := `export default async ()=>{const m=await nitold.archive.getMeta();if(/[\\/]/.test(m.displayName))throw Error();const t=await nitold.archive.readCoverThumb({maxWidth:120,maxBytes:50000});const h=await nitold.archive.readImageHash(1);if(!(t.bytes instanceof Uint8Array)||!t.bytes.length||t.bytes.length>50000||t.width>120||h.algorithm!=="phash64-v1"||!/^\w{16}$/.test(h.value))throw Error();nitold.log.info("read derivatives",{width:t.width});return {description:h.value}}`
	probe := h.post("admin/plugins", 201, obj{"manifest": manifest, "entry_source": strings.Repeat(" ", 40<<10) + src}, boss)
	probeCfg := h.post("admin/plugin-configs", 201, obj{"plugin_id": probe["id"], "enabled": true, "grants": grants, "name": "Probe"}, boss)
	for _, archive := range []string{id, other} {
		r := h.post("plugins/runs", 201, obj{"archive_id": archive, "config_id": probeCfg["id"]}, mgr)
		check(t, app.Pool.QueryRow(t.Context(), `select count(*) from qi.job_events where job_id=$1 and event_type='plugin.log'`, r["job_id"]).Scan(&n))
		if n != 1 {
			t.Fatal("missing plugin log")
		}
	}
	h.mutate("DELETE", configPath, 204, nil, boss)

	// Only the manual input schema is public. One-shot data reaches the runner
	// without granting the caller a way to override the stored configuration.
	date := h.post("admin/plugins", 201, obj{"builtin_name": "date-added"}, boss)
	dateCfg := h.post("admin/plugin-configs", 201, obj{"plugin_id": date["id"], "enabled": true, "name": "Date", "config": obj{"namespace": "timestamp"}}, boss)
	assertFields(t, dateCfg, obj{"name": "Date Added", "library_id": nil})
	manual := obj{"archive_id": id, "config_id": dateCfg["id"], "dry_run": true}
	for _, bad := range []obj{{"namespace": "date_added"}, {"timestamp": true}} {
		manual["input"] = bad
		h.post("plugins/runs", 400, manual, mgr)
	}
	manual["input"] = obj{"timestamp": "1700000000"}
	result := h.post("plugins/runs", 201, manual, mgr)
	assertFields(t, result, obj{"status": "succeeded", "apply_status": "preview"})
	added := result["patch_diff"].(obj)["patch"].(obj)["addLabels"].([]any)
	assertFields(t, added[0].(obj), obj{"namespace": "timestamp", "value": "1700000000"})
	for _, raw := range h.get("plugins/configs?library_id="+lib, mgr)["items"].([]any) {
		item := raw.(obj)
		if item["id"] == dateCfg["id"] {
			props := item["input_schema"].(obj)["properties"].(obj)
			if len(item) != 11 || len(props) != 1 || props["timestamp"] == nil {
				t.Fatal("unexpected manual configuration fields", item)
			}
			return
		}
	}
	t.Fatal("missing date configuration")
}
