package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/jobs"
	"nitold/internal/media"
	"nitold/internal/plugins/manifest"
	"nitold/internal/storage/pg"
)

// A run's archive ACL is checked by the caller. Its logs are additionally
// private to the requester and to administrators of the instance.
func pluginRunDTO(logScope string) string {
	return `(to_jsonb(r) - 'idempotency_key' - 'apply_idempotency_key') || jsonb_build_object('logs', coalesce(case when ` + logScope + ` then (
 select jsonb_agg(e.payload->'log' order by e.seq) from qi.job_events e
 where e.job_id=r.job_id and e.event_type='plugin.log' and e.payload->>'run_id'=r.id::text
) end, '[]'::jsonb))`
}

type RunInput struct {
	ConfigID  uuid.UUID      `json:"config_id"`
	ArchiveID uuid.UUID      `json:"archive_id"`
	DryRun    *bool          `json:"dry_run"`
	Input     map[string]any `json:"input"`
	imported  bool
}
type archiveMeta struct {
	ID          uuid.UUID    `json:"id"`
	Revision    uuid.UUID    `json:"revisionId"`
	DisplayName string       `json:"displayName"`
	Format      media.Format `json:"format"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	SourceURL   *string      `json:"sourceUrl"`
	Labels      []Label      `json:"labels"`
	Pages       int          `json:"pageCount"`
}
type snapshot struct {
	archiveMeta
	loginConfigID                                                                  *uuid.UUID
	loginConfigVersion, loginCredentialVersion                                     int64
	loginManifest                                                                  Manifest
	loginGrants                                                                    Capabilities
	library, plugin, run, job                                                      uuid.UUID
	configVersion, grantVersion, credentialVersion, metadataVersion, labelsVersion int64
	leaseToken                                                                     int64
	cover                                                                          *int
	config                                                                         Document
	manifest                                                                       Manifest
	raw                                                                            Document
	source                                                                         string
	grants                                                                         Capabilities
}

func (s *Service) snapshot(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, in RunInput, exclusive bool) (v snapshot, e error) {
	if e = readmodel.LockVisible(ctx, tx, p, in.ArchiveID, exclusive); e != nil {
		return
	}
	f := authz.BuildArchiveSQL(*p, nil, true, 5)
	var packageKey string
	var enabled bool
	e = tx.QueryRow(ctx, `select a.id,a.library_id,a.active_revision_id,a.metadata_version,a.labels_version,a.title,a.description,a.source_url,a.cover_page_no,r.page_count,r.format,
 coalesce((select object_key from qi.archive_locations x where x.archive_id=a.id and x.revision_id=r.id and x.available order by x.is_primary desc,x.id limit 1),a.title),
 (select coalesce(jsonb_agg(jsonb_build_object('namespace',n.name,'value',l.name) order by l.normalized_key),'[]') from qi.archive_labels al join qi.labels l on l.id=al.label_id join qi.namespaces n on n.id=l.namespace_id where al.archive_id=a.id),
 c.enabled and (not $3::boolean or ('archive.imported'=any(c.hook_events) and c.run_as_user_id=$4)),c.login_config_id,c.plugin_id,c.row_version,c.grant_version,c.credential_version,c.config,c.grants,j.manifest,j.entry_source,encode(j.package_sha256,'hex')
 from qi.archives a `+readmodel.RevisionJoin+` join qi.plugin_configs c on c.id=$2 and (c.library_id is null or c.library_id=a.library_id) join qi.js_plugins j on j.id=c.plugin_id where a.id=$1 and `+f.SQL+` for share of c,j`, append([]any{in.ArchiveID, in.ConfigID, in.imported, p.UserID}, f.Args...)...).Scan(&v.ID, &v.library, &v.Revision, &v.metadataVersion, &v.labelsVersion, &v.Title, &v.Description, &v.SourceURL, &v.cover, &v.Pages, &v.Format, &v.DisplayName, &v.Labels, &enabled, &v.loginConfigID, &v.plugin, &v.configVersion, &v.grantVersion, &v.credentialVersion, &v.config, &v.grants, &v.raw, &v.source, &packageKey)
	if e == nil && !enabled {
		return v, errConfigUnavailable
	}
	if e == nil {
		v.DisplayName = filepath.Base(strings.ReplaceAll(v.DisplayName, `\`, "/"))
		v.manifest, e = ValidateManifest(v.raw, v.source)
	}
	if e == nil && v.manifest.InputSchema == nil {
		legacy, err := legacyBuiltinInputs()
		if err != nil {
			return v, err
		}
		v.manifest.InputSchema = legacy[packageKey]
	}
	if e == nil && slices.Contains(v.manifest.Types, "login") {
		return v, errDenied
	}
	if e == nil && v.loginConfigID != nil {
		e = tx.QueryRow(ctx, `select lc.row_version,lc.credential_version,lj.manifest,lc.grants from qi.plugin_configs lc join qi.js_plugins lj on lj.id=lc.plugin_id join qi.plugin_configs c on c.id=$2
 where lc.id=$1 and lc.enabled and lc.login_config_id is null and lj.manifest->'types' ? 'login' and ($3='' or lj.plugin_key=$3) and (lc.library_id is null or lc.library_id=c.library_id) for share of lc,lj`, v.loginConfigID, in.ConfigID, v.manifest.LoginFrom).Scan(&v.loginConfigVersion, &v.loginCredentialVersion, &v.loginManifest, &v.loginGrants)
		if errors.Is(e, pgx.ErrNoRows) {
			e = errLoginUnavailable
		}
	}
	return
}

// Check the authority snapshot again before using credentials or publishing results.
// Lock the config so a vault rotation/disable cannot interleave with cookie CAS.
func (v *snapshot) authorize(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, configID uuid.UUID) error {
	f := authz.BuildArchiveSQL(*p, nil, true, 8)
	var ok bool
	if v.loginConfigID != nil {
		if e := tx.QueryRow(ctx, `select true from qi.plugin_configs lc where id=$1 and enabled and row_version=$2 and credential_version=$3 for share of lc`, v.loginConfigID, v.loginConfigVersion, v.loginCredentialVersion).Scan(&ok); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return errDenied
			}
			return e
		}
	}
	return tx.QueryRow(ctx, `select true from qi.archives a join qi.plugin_configs c on c.id=$2 join qi.jobs j on j.id=$6 where a.id=$1 and c.enabled and c.row_version=$3 and c.credential_version=$4 and a.active_revision_id=$5 and j.status='running' and j.lease_token=$7 and not j.cancel_requested and j.lease_until>clock_timestamp() and `+f.SQL+` for share of c for no key update of j`, append([]any{v.ID, configID, v.configVersion, v.credentialVersion, v.Revision, v.job, v.leaseToken}, f.Args...)...).Scan(&ok)
}

// Check manual input against the validated manifest without rewriting the plugin payload.
func validateRunInput(m Manifest, input map[string]any) error {
	if m.InputSchema == nil {
		return nil
	}
	props := m.InputSchema["properties"].(map[string]any)
	present := make(map[string]bool, len(input))
	for name, value := range input {
		if m.ID == "org.nitold.neo-ehentai" && name == "galleryUrl" && props[name] == nil {
			name = "url"
		}
		prop, ok := props[name].(map[string]any)
		if !ok {
			return ErrInvalid
		}
		kind := prop["type"].(string)
		if m.ID == "org.nitold.date-added" && name == "timestamp" && kind == "string" {
			if n, ok := manifest.InputScalar("number", value).(float64); ok {
				value = strconv.FormatFloat(n, 'f', -1, 64)
			}
		}
		v := manifest.InputScalar(kind, value)
		enum, _ := prop["enum"].([]any)
		if v == nil || len(enum) != 0 && !slices.ContainsFunc(enum, func(item any) bool {
			return manifest.InputScalar(kind, item) == v
		}) {
			return ErrInvalid
		}
		present[name] = true
	}
	required, _ := m.InputSchema["required"].([]any)
	for _, key := range required {
		if !present[key.(string)] {
			return ErrInvalid
		}
	}
	return nil
}

func (s *Service) RunArchive(ctx context.Context, actor uuid.UUID, in RunInput) (Document, error) {
	return s.run(ctx, actor, in, nil)
}
func (s *Service) run(ctx context.Context, actor uuid.UUID, in RunInput, batch *jobs.Job) (out Document, e error) {
	if !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	var v snapshot
	dry := in.DryRun == nil || *in.DryRun
	var preflight error
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		v, preflight = s.snapshot(ctx, tx, p, in, false)
		if preflight == nil && batch == nil {
			preflight = validateRunInput(v.manifest, in.Input)
		}
		if preflight != nil && (batch == nil || v.ID == uuid.Nil || v.plugin == uuid.Nil) {
			// The archive or config may no longer be available; no authorized
			// foreign-key target exists for the failure row in that case.
			return preflight
		}
		if batch != nil {
			v.job, v.leaseToken = batch.ID, batch.LeaseToken
			var ok bool
			err := tx.QueryRow(ctx, `select true from qi.jobs where id=$1 and status='running' and lease_token=$2 and not cancel_requested and lease_until>clock_timestamp() for share`, v.job, v.leaseToken).Scan(&ok)
			if errors.Is(err, pgx.ErrNoRows) {
				return jobs.ErrLeaseLost
			}
			if err != nil {
				return err
			}
		} else {
			err := tx.QueryRow(ctx, `insert into qi.jobs(kind,library_id,archive_id,requested_by,status,lease_owner,lease_until,lease_token,attempt,max_attempts,result) values($1,$2,$3,$4,'running',$5,now()+interval '4 minutes',1,1,1,$6) returning id,lease_token`, jobs.KindPluginRun, v.library, v.ID, actor, uuid.New(), (jobs.PluginCounts{Total: 1}).Result()).Scan(&v.job, &v.leaseToken)
			if err != nil {
				return err
			}
		}
		var code *string
		if preflight != nil {
			c := runErrorCode(preflight)
			code = &c
		}
		// Require the outcome column before invoking the plugin, not after remote requests.
		return tx.QueryRow(ctx, `insert into qi.plugin_runs(config_id,plugin_id,job_id,archive_id,revision_id,requested_by,idempotency_key,config_version,grant_version,credential_version,metadata_version,labels_version,dry_run,status,error_code,finished_at,changed)
 values($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,case when $14::text is null then 'running' else 'failed' end::qi.plugin_run_status,$14,case when $14 is not null then now() end,null)
 returning id`, in.ConfigID, v.plugin, v.job, v.ID, v.Revision, actor, random(32), v.configVersion, v.grantVersion, v.credentialVersion, v.metadataVersion, v.labelsVersion, dry, code).Scan(&v.run)
	})
	if e != nil || preflight != nil {
		return nil, errors.Join(e, preflight)
	}
	b := s.invocationBroker(&v, in.ConfigID, func(ctx context.Context, fn func(pgx.Tx) error) error {
		current, e := s.policy(ctx, actor)
		if e != nil {
			return e
		}
		return pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
			if e := v.authorize(ctx, tx, current, in.ConfigID); e != nil {
				return e
			}
			return fn(tx)
		})
	})
	defer func() {
		if e == nil {
			return
		}
		op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		status, code := "failed", runErrorCode(e)
		logs := b.safeLogs()
		cleanup := pg.WithUserTx(op, s.pool, actor, func(tx pgx.Tx) error {
			var cancelled bool
			err := tx.QueryRow(op, `select cancel_requested from qi.jobs where id=$1 and status='running' and lease_token=$2 for no key update`, v.job, v.leaseToken).Scan(&cancelled)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // the queue reaper already finalized this lease
			}
			if err != nil {
				return err
			}
			counts := jobs.PluginCounts{Total: 1}
			if cancelled || code == "cancelled" {
				status, code = "cancelled", "cancelled"
			} else {
				countStep(&counts, false, true)
			}
			tag, err := tx.Exec(op, `update qi.plugin_runs set status=$2,finished_at=now(),error_code=$3 where id=$1 and status='running'`, v.run, status, code)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			if err := recordLogs(op, tx, v.job, v.run, logs); err != nil {
				return err
			}
			if batch == nil {
				return finishJob(op, tx, v.job, status, &code, counts)
			}
			return nil
		})
		if status == "cancelled" {
			e = errors.Join(e, context.Canceled)
		}
		e = errors.Join(e, cleanup)
		if batch == nil {
			e = &RunError{JobID: v.job, cause: e}
		}
	}()
	if in.Input == nil {
		in.Input = map[string]any{}
	}
	invoke := Invocation{
		Source: s.devSource(v.raw, v.source), TimeoutMs: v.manifest.Execution.TimeoutMs,
		Context: map[string]any{
			"invocationId": v.run, "type": v.manifest.Types[0], "config": v.config,
			"input": in.Input, "dryRun": dry, "loginLinked": v.loginConfigID != nil,
		},
	}
	patch, e := s.runner.Run(ctx, invoke, func(ctx context.Context, method string, raw Document) (any, error) {
		if method == "http.fetch" || method == "log" {
			return b.handle(ctx, method, raw)
		}
		cap := map[string]string{
			"archive.getMeta": "meta", "archive.readCoverThumb": "coverThumb",
			"archive.readImageHash": "imageHash", "archive.readCoverSha1": "coverSha1",
		}[method]
		if cap == "" || !slices.Contains(v.grants.ArchiveRead, cap) || !slices.Contains(v.manifest.Capabilities.ArchiveRead, cap) {
			return nil, errDenied
		}
		if cap == "meta" {
			return v.archiveMeta, nil
		}
		return s.readImage(ctx, actor, v, cap, raw)
	})
	if e != nil {
		if runErrorCode(e) == "execution_failed" && b.httpFailure != "" {
			return nil, b.httpFailure
		}
		return nil, e
	}
	parsed, clearCover, err := validatePatch(patch, v.manifest.Capabilities, v.grants, v.Pages)
	if err != nil {
		return nil, err
	}
	var fields map[string]Document
	json.Unmarshal(patch, &fields)
	if len(fields) == 0 && b.httpFailure != "" {
		return nil, b.httpFailure
	}
	before := map[string]any{}
	for k := range fields {
		switch k {
		case "title":
			before[k] = v.Title
		case "description":
			before[k] = v.Description
		case "sourceUrl":
			before[k] = v.SourceURL
		case "coverPageNo":
			before[k] = v.cover
		default:
			before["labels"] = v.Labels
		}
	}
	diff := Diff{before, patch}
	p, e = s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	logs := b.safeLogs()
	applied := false
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		if err := readmodel.LockVisible(ctx, tx, p, v.ID, !dry); err != nil {
			return err
		}
		if err := v.authorize(ctx, tx, p, in.ConfigID); err != nil {
			return err
		}
		var metadataVersion, labelsVersion int64
		if err := tx.QueryRow(ctx, `select metadata_version,labels_version from qi.archives where id=$1`, v.ID).Scan(&metadataVersion, &labelsVersion); err != nil {
			return err
		}
		if metadataVersion != v.metadataVersion || labelsVersion != v.labelsVersion {
			return ErrConflict
		}
		changed, err := hasChanges(ctx, tx, v, parsed, clearCover)
		if err != nil {
			return err
		}
		if err := b.refresh(ctx, tx, s.vault.refreshCookie); err != nil {
			return err
		}
		if err := recordLogs(ctx, tx, v.job, v.run, logs); err != nil {
			return err
		}
		projection := pluginRunDTO("true")
		if batch != nil {
			projection = `jsonb_build_object('changed',r.changed)`
		}
		if !changed {
			// A miss and an already up-to-date archive both finish normally,
			// but neither offers a preview to apply nor writes an apply audit.
			out, err = finishUnchanged(ctx, tx, v.run, dry, projection)
		} else {
			// For immediate apply, stage the validated preview and apply it
			// using the same locked snapshot without rereading the config.
			update := `update qi.plugin_runs r set status='succeeded',finished_at=now(),apply_status='preview',patch_diff=$2,dry_run=true,changed=true where id=$1 and status='running'`
			if dry {
				err = tx.QueryRow(ctx, update+` returning `+projection, v.run, diff).Scan(&out)
			} else if tag, err := tx.Exec(ctx, update, v.run, diff); err != nil {
				return err
			} else if tag.RowsAffected() != 1 {
				return ErrConflict
			} else {
				out, err = s.applyPatch(ctx, tx, p, v.run, v, parsed, clearCover, projection)
				if err != nil {
					return err
				}
				applied = true
			}
		}
		if err != nil {
			return err
		}
		if batch == nil {
			counts := jobs.PluginCounts{Total: 1}
			countStep(&counts, changed, false)
			return finishJob(ctx, tx, v.job, "succeeded", nil, counts)
		}
		return nil
	})
	if e == nil && applied && s.AfterApply != nil {
		s.AfterApply()
	}
	return
}

type LoginTestResult struct {
	OK      bool       `json:"ok"`
	Message string     `json:"message,omitempty"`
	Logs    []Document `json:"logs"`
}

func validateLoginResult(raw Document) (LoginTestResult, error) {
	var wire struct {
		OK      bool   `json:"ok"`
		Message string `json:"message,omitempty"`
	}
	if strictShape(raw, &wire) != nil || !length(wire.Message, 0, 500) {
		return LoginTestResult{}, ErrInvalid
	}
	return LoginTestResult{OK: wire.OK, Message: wire.Message}, nil
}

func (s *Service) RunLogin(ctx context.Context, actor, configID uuid.UUID, input map[string]any) (LoginTestResult, error) {
	var result LoginTestResult
	if !s.settings.PluginsEnabled {
		return result, auth.ErrForbidden
	}
	var v snapshot
	e := s.admin(ctx, actor, func(tx pgx.Tx) error {
		if e := tx.QueryRow(ctx, `select c.row_version,c.credential_version,c.config,c.grants,j.manifest,j.entry_source from qi.plugin_configs c join qi.js_plugins j on j.id=c.plugin_id where c.id=$1 and c.login_config_id is null for share of c,j`, configID).Scan(&v.configVersion, &v.credentialVersion, &v.config, &v.grants, &v.raw, &v.source); e != nil {
			return e
		}
		var e error
		v.manifest, e = ValidateManifest(v.raw, v.source)
		if e != nil {
			return e
		}
		if !slices.Contains(v.manifest.Types, "login") {
			return ErrInvalid
		}
		if v.manifest.Capabilities.HTTP != nil && (v.grants.HTTP == nil || len(v.grants.HTTP.Domains) == 0 || len(v.grants.HTTP.Methods) == 0) {
			return errDenied
		}
		return nil
	})
	if e != nil {
		return result, e
	}
	// Do not hold database locks across network I/O. Each secret read and the final
	// CAS get a fresh active-admin check and lock the originally tested version.
	authorized := func(ctx context.Context, fn func(pgx.Tx) error) error {
		return s.admin(ctx, actor, func(tx pgx.Tx) error {
			var ok bool
			e := tx.QueryRow(ctx, `select true from qi.plugin_configs where id=$1 and row_version=$2 and credential_version=$3 for share`, configID, v.configVersion, v.credentialVersion).Scan(&ok)
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrConflict
			}
			if e != nil {
				return e
			}
			return fn(tx)
		})
	}
	b := s.invocationBroker(&v, configID, authorized)
	if input == nil {
		input = map[string]any{}
	}
	raw, e := s.runner.Run(ctx, Invocation{Source: s.devSource(v.raw, v.source), TimeoutMs: v.manifest.Execution.TimeoutMs, Context: map[string]any{"invocationId": uuid.New(), "type": "login", "dryRun": false, "config": v.config, "input": input}}, b.handle)
	if e != nil {
		return result, e
	}
	result, e = validateLoginResult(raw)
	if e != nil {
		return result, e
	}
	e = authorized(ctx, func(tx pgx.Tx) error {
		// The login plugin can catch a broker rejection and return {ok:false}.
		// Never persist cookies from a failed verification or its redirects.
		if !result.OK {
			return nil
		}
		return b.refresh(ctx, tx, s.vault.refreshCookie)
	})
	if e != nil {
		return LoginTestResult{}, e
	}
	result.Logs = b.safeLogs()
	return result, nil
}

func finishJob(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string, code *string, counts jobs.PluginCounts) error {
	var ok bool
	return tx.QueryRow(ctx, `update qi.jobs set status=$2::text::qi.job_status,progress=$3,result=$4,error_code=$5,finished_at=now(),updated_at=now(),lease_owner=null,lease_until=null where id=$1 and status='running' and (not cancel_requested or $2::text<>'succeeded') returning true`, id, status, float64(counts.Done), counts.Result(), code).Scan(&ok)
}
func (s *Service) decide(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, id uuid.UUID, apply bool, projection string) (out Document, e error) {
	var in RunInput
	var rev uuid.UUID
	var cfg, grant, cred, meta, labels int64
	var diff *Diff
	var state string
	scope := authz.BuildArchiveSQL(*p, nil, true, 2)
	e = tx.QueryRow(ctx, `select r.config_id,r.archive_id,r.revision_id,r.config_version,r.grant_version,r.credential_version,r.metadata_version,r.labels_version,r.patch_diff,r.apply_status from qi.plugin_runs r join qi.archives a on a.id=r.archive_id where r.id=$1 and `+scope.SQL+` for update of r`, append([]any{id}, scope.Args...)...).Scan(&in.ConfigID, &in.ArchiveID, &rev, &cfg, &grant, &cred, &meta, &labels, &diff, &state)
	if e != nil {
		return
	}
	if state != "preview" || diff == nil {
		return nil, ErrConflict
	}
	if !apply {
		f := authz.BuildArchiveSQL(*p, nil, true, 3)
		e = tx.QueryRow(ctx, `update qi.plugin_runs r set apply_status='rejected' from qi.archives a where r.id=$1 and r.apply_status='preview' and a.id=$2 and `+f.SQL+` returning `+projection, append([]any{id, in.ArchiveID}, f.Args...)...).Scan(&out)
		return
	}
	v, e := s.snapshot(ctx, tx, p, in, true)
	if e != nil {
		return nil, e
	}
	if rev != v.Revision || cfg != v.configVersion || grant != v.grantVersion || cred != v.credentialVersion || meta != v.metadataVersion || labels != v.labelsVersion {
		return nil, ErrConflict
	}
	patch, clear, e := validatePatch(diff.Patch, v.manifest.Capabilities, v.grants, v.Pages)
	if e != nil {
		return nil, e
	}
	changed, e := hasChanges(ctx, tx, v, patch, clear)
	if e != nil {
		return nil, e
	}
	if !changed { // Older releases could store no-op previews.
		return finishUnchanged(ctx, tx, id, false, projection)
	}
	return s.applyPatch(ctx, tx, p, id, v, patch, clear, projection)
}

func finishUnchanged(ctx context.Context, tx pgx.Tx, id uuid.UUID, dry bool, projection string) (out Document, e error) {
	e = tx.QueryRow(ctx, `update qi.plugin_runs r set status='succeeded',finished_at=coalesce(finished_at,now()),apply_status='none',patch_diff=null,dry_run=$2,changed=false where id=$1 and (status='running' or apply_status='preview') returning `+projection, id, dry).Scan(&out)
	return
}

func (s *Service) applyPatch(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, id uuid.UUID, v snapshot, patch catalog.UpdateArchiveInput, clear bool, projection string) (out Document, e error) {
	if e = s.catalog.PatchArchive(ctx, tx, p.UserID, v.ID, patch, v.Pages, clear, "plugin"); e != nil {
		return nil, e
	}
	var audit int64
	e = tx.QueryRow(ctx, `insert into qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome) values($1,$2,'plugin.apply','archive',$3,'allowed') returning id`, p.UserID, v.library, v.ID.String()).Scan(&audit)
	if e != nil {
		return nil, e
	}
	key := sha256.Sum256(append([]byte("plugin.apply:"), id[:]...))
	e = tx.QueryRow(ctx, `update qi.plugin_runs r set dry_run=false,apply_status='applied',applied_at=now(),applied_by=$2,audit_event_id=$3,apply_idempotency_key=$4,changed=true where id=$1 returning `+projection, id, p.UserID, audit, key[:]).Scan(&out)
	return
}
func (s *Service) decision(ctx context.Context, actor, id uuid.UUID, apply bool) (out Document, e error) {
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	if apply && !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	logScope := "true"
	if p.Role != authz.RoleAdmin {
		// The UUID is a typed principal, not user-supplied SQL. Use the
		// transaction-local identity shared by all write endpoints.
		logScope = "r.requested_by=qi.current_user_id()"
	}
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		var e error
		out, e = s.decide(ctx, tx, p, id, apply, pluginRunDTO(logScope))
		return e
	})
	if e == nil && apply && s.AfterApply != nil {
		s.AfterApply()
	}
	return
}
func (s *Service) ApplyRun(ctx context.Context, actor, id uuid.UUID) (Document, error) {
	return s.decision(ctx, actor, id, true)
}
func (s *Service) RejectRun(ctx context.Context, actor, id uuid.UUID) (Document, error) {
	return s.decision(ctx, actor, id, false)
}

type RunFilter struct {
	ArchiveID, ConfigID, JobID *uuid.UUID
	Limit                      int
}

func (s *Service) ListRuns(ctx context.Context, actor uuid.UUID, q RunFilter) (out []Document, e error) {
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 200 {
		return nil, ErrInvalid
	}
	if q.JobID != nil && *q.JobID == uuid.Nil {
		return nil, ErrInvalid
	}
	f := authz.BuildArchiveSQL(*p, nil, true, 5)
	logScope := "r.requested_by=qi.current_user_id()"
	if p.Role == authz.RoleAdmin {
		f.SQL = "true" // keep historical runs for non-ready archives for admins
		logScope = "true"
	}
	jobScope := "$3::uuid is null"
	if q.JobID != nil {
		jobScope = "r.job_id=$3" // keep the job index usable with a generic query plan
	}
	e = pg.WithUserReadTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		out, e = getList(ctx, tx, `select `+pluginRunDTO(logScope)+` || jsonb_build_object('archive_title', a.title)
 from qi.plugin_runs r join qi.archives a on a.id=r.archive_id
 where ($1::uuid is null or r.archive_id=$1) and ($2::uuid is null or r.config_id=$2) and `+jobScope+` and `+f.SQL+`
 order by r.started_at desc,r.id limit $4`, append([]any{q.ArchiveID, q.ConfigID, q.JobID, q.Limit}, f.Args...)...)
		return e
	})
	if e == nil && out == nil {
		out = []Document{}
	}
	return
}
