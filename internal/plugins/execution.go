package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog/readmodel"
	"nitold/internal/media"
	"nitold/internal/storage/pg"
)

type RunInput struct {
	ConfigID  uuid.UUID      `json:"config_id"`
	ArchiveID uuid.UUID      `json:"archive_id"`
	DryRun    *bool          `json:"dry_run"`
	Input     map[string]any `json:"input"`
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
	library, plugin, run, job                                                      uuid.UUID
	configVersion, grantVersion, credentialVersion, metadataVersion, labelsVersion int64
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
	f := authz.BuildArchiveSQL(*p, nil, true, 3)
	e = tx.QueryRow(ctx, `select a.id,a.library_id,a.active_revision_id,a.metadata_version,a.labels_version,a.title,a.description,a.source_url,a.cover_page_no,r.page_count,r.format,
 coalesce((select object_key from qi.archive_locations x where x.archive_id=a.id and x.revision_id=r.id and x.available order by x.is_primary desc,x.id limit 1),a.title),
 (select coalesce(jsonb_agg(jsonb_build_object('namespace',n.name,'value',l.name) order by l.normalized_key),'[]') from qi.archive_labels al join qi.labels l on l.id=al.label_id join qi.namespaces n on n.id=l.namespace_id where al.archive_id=a.id),
 c.plugin_id,c.row_version,c.grant_version,c.credential_version,c.config,c.grants,j.manifest,j.entry_source
 from qi.archives a `+readmodel.RevisionJoin+` join qi.plugin_configs c on c.id=$2 and c.enabled and (c.library_id is null or c.library_id=a.library_id) join qi.js_plugins j on j.id=c.plugin_id where a.id=$1 and `+f.SQL+` for share of c,j`, append([]any{in.ArchiveID, in.ConfigID}, f.Args...)...).Scan(&v.ID, &v.library, &v.Revision, &v.metadataVersion, &v.labelsVersion, &v.Title, &v.Description, &v.SourceURL, &v.cover, &v.Pages, &v.Format, &v.DisplayName, &v.Labels, &v.plugin, &v.configVersion, &v.grantVersion, &v.credentialVersion, &v.config, &v.grants, &v.raw, &v.source)
	if e == nil {
		v.DisplayName = filepath.Base(strings.ReplaceAll(v.DisplayName, `\`, "/"))
		v.manifest, e = ValidateManifest(v.raw, v.source)
	}
	return
}

// Check the authority snapshot again before using credentials or publishing results.
// Lock the config so a vault rotation/disable cannot interleave with cookie CAS.
func (v *snapshot) authorize(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, configID uuid.UUID) error {
	f := authz.BuildArchiveSQL(*p, nil, true, 7)
	var ok bool
	return tx.QueryRow(ctx, `select true from qi.archives a join qi.plugin_configs c on c.id=$2 join qi.jobs j on j.id=$6 where a.id=$1 and c.enabled and c.row_version=$3 and c.credential_version=$4 and a.active_revision_id=$5 and j.status='running' and not j.cancel_requested and j.lease_until>clock_timestamp() and `+f.SQL+` for share of c for no key update of j`, append([]any{v.ID, configID, v.configVersion, v.credentialVersion, v.Revision, v.job}, f.Args...)...).Scan(&ok)
}

func (s *Service) RunArchive(ctx context.Context, actor uuid.UUID, in RunInput) (Document, error) {
	return s.run(ctx, actor, in, uuid.Nil)
}
func (s *Service) run(ctx context.Context, actor uuid.UUID, in RunInput, batch uuid.UUID) (out Document, e error) {
	if !s.settings.PluginsEnabled {
		return nil, auth.ErrForbidden
	}
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	var v snapshot
	dry := in.DryRun == nil || *in.DryRun
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		v, e = s.snapshot(ctx, tx, p, in, false)
		if e != nil {
			return e
		}
		v.job = batch
		if batch != uuid.Nil {
			var ok bool
			if e = tx.QueryRow(ctx, `select true from qi.jobs where id=$1 and status='running' and not cancel_requested and lease_until>clock_timestamp() for share`, batch).Scan(&ok); e != nil {
				return e
			}
		}
		if batch == uuid.Nil {
			e = tx.QueryRow(ctx, `insert into qi.jobs(kind,library_id,archive_id,requested_by,status,lease_owner,lease_until,lease_token,attempt,max_attempts) values('plugin.run',$1,$2,$3,'running',$4,now()+interval '4 minutes',1,1,1) returning id`, v.library, v.ID, actor, uuid.New()).Scan(&v.job)
			if e != nil {
				return e
			}
		}
		return tx.QueryRow(ctx, `insert into qi.plugin_runs(config_id,plugin_id,job_id,archive_id,revision_id,requested_by,idempotency_key,config_version,grant_version,credential_version,metadata_version,labels_version,dry_run) values($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) returning id`, in.ConfigID, v.plugin, v.job, v.ID, v.Revision, actor, random(32), v.configVersion, v.grantVersion, v.credentialVersion, v.metadataVersion, v.labelsVersion, dry).Scan(&v.run)
	})
	if e != nil {
		return nil, e
	}
	defer func() {
		if e == nil {
			return
		}
		op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		status := "failed"
		if errors.Is(e, context.Canceled) {
			status = "cancelled"
		}
		cleanup := pg.WithUserTx(op, s.pool, actor, func(tx pgx.Tx) error {
			var cancelled bool
			if err := tx.QueryRow(op, `select cancel_requested from qi.jobs where id=$1 for share`, v.job).Scan(&cancelled); err != nil {
				return err
			}
			if cancelled {
				status = "cancelled"
			}
			if _, err := tx.Exec(op, `update qi.plugin_runs set status=$2,finished_at=now(),error_code='execution_failed' where id=$1 and status='running'`, v.run, status); err != nil {
				return err
			}
			if batch == uuid.Nil {
				err := finishJob(op, tx, v.job, status)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			return nil
		})
		e = errors.Join(e, cleanup)
	}()
	if in.Input == nil {
		in.Input = map[string]any{}
	}
	invoke := Invocation{Source: s.devSource(v.raw, v.source), Context: map[string]any{"invocationId": v.run, "type": v.manifest.Types[0], "config": v.config, "input": in.Input, "dryRun": dry}, TimeoutMs: v.manifest.Execution.TimeoutMs}
	broker := HTTPBroker{Manifest: v.manifest, Grants: v.grants}
	versions := map[string]int64{}
	broker.Secret = func(ctx context.Context, name string) (value []byte, e error) {
		current, e := s.policy(ctx, actor)
		if e != nil {
			return nil, e
		}
		e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
			if e := v.authorize(ctx, tx, current, in.ConfigID); e != nil {
				return e
			}
			var ver int64
			value, ver, e = s.vault.decryptSecret(ctx, tx, in.ConfigID, name)
			if e != nil {
				return e
			}
			if seen, ok := versions[name]; ok && seen != ver {
				clear(value)
				return ErrConflict
			}
			versions[name] = ver
			return nil
		})
		return
	}
	logs := []Document{}
	patch, e := s.runner.Run(ctx, invoke, func(ctx context.Context, method string, raw Document) (any, error) {
		switch method {
		case "http.fetch":
			var req struct {
				URL     string
				Options FetchOptions
			}
			if json.Unmarshal(raw, &req) != nil {
				return nil, ErrInvalid
			}
			return broker.Fetch(ctx, req.URL, req.Options)
		case "log":
			if len(logs) >= 64 || !validLog(raw) {
				return nil, ErrInvalid
			}
			logs = append(logs, raw)
			return nil, nil
		}
		cap := map[string]string{"archive.getMeta": "meta", "archive.readCoverThumb": "coverThumb", "archive.readImageHash": "imageHash"}[method]
		if cap == "" || !slices.Contains(v.grants.ArchiveRead, cap) || !slices.Contains(v.manifest.Capabilities.ArchiveRead, cap) {
			return nil, errDenied
		}
		if cap == "meta" {
			return v.archiveMeta, nil
		}
		return s.readImage(ctx, actor, v, cap, raw)
	})
	if e != nil {
		return nil, e
	}
	if _, _, e = validatePatch(patch, v.manifest.Capabilities, v.grants, v.Pages); e != nil {
		return nil, e
	}
	var fields map[string]Document
	json.Unmarshal(patch, &fields)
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
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		if err := v.authorize(ctx, tx, p, in.ConfigID); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(broker.jars)) {
			if jar := broker.jars[name]; jar.dirty {
				if err := s.vault.refreshCookie(ctx, tx, in.ConfigID, name, versions[name], jar); err != nil {
					return err
				}
			}
		}
		if err := recordLogs(ctx, tx, v.job, v.run, logs); err != nil {
			return err
		}
		e := tx.QueryRow(ctx, `update qi.plugin_runs r set status='succeeded',finished_at=now(),apply_status='preview',patch_diff=$2,dry_run=true where id=$1 and status='running' returning to_jsonb(r)`, v.run, diff).Scan(&out)
		if e != nil {
			return e
		}
		if !dry {
			out, e = s.decide(ctx, tx, p, v.run, true)
			if e != nil {
				return e
			}
		}
		if batch == uuid.Nil {
			return finishJob(ctx, tx, v.job, "succeeded")
		}
		return nil
	})
	if e == nil && !dry && s.AfterApply != nil {
		s.AfterApply()
	}
	return
}
func finishJob(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) error {
	var ok bool
	return tx.QueryRow(ctx, `update qi.jobs set status=$2::text::qi.job_status,progress=1,finished_at=now(),updated_at=now(),lease_owner=null,lease_until=null where id=$1 and status='running' and (not cancel_requested or $2::text<>'succeeded') returning true`, id, status).Scan(&ok)
}
func (s *Service) decide(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, id uuid.UUID, apply bool) (out Document, e error) {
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
		e = tx.QueryRow(ctx, `update qi.plugin_runs r set apply_status='rejected' from qi.archives a where r.id=$1 and r.apply_status='preview' and a.id=$2 and `+f.SQL+` returning to_jsonb(r)`, append([]any{id, in.ArchiveID}, f.Args...)...).Scan(&out)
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
	if e = s.catalog.PatchArchive(ctx, tx, p.UserID, v.ID, patch, v.Pages, clear, "plugin"); e != nil {
		return nil, e
	}
	var audit int64
	e = tx.QueryRow(ctx, `insert into qi.audit_events(actor_user_id,library_id,action,object_type,object_id,outcome) values($1,$2,'plugin.apply','archive',$3,'allowed') returning id`, p.UserID, v.library, v.ID.String()).Scan(&audit)
	if e != nil {
		return nil, e
	}
	key := sha256.Sum256(append([]byte("plugin.apply:"), id[:]...))
	e = tx.QueryRow(ctx, `update qi.plugin_runs r set dry_run=false,apply_status='applied',applied_at=now(),applied_by=$2,audit_event_id=$3,apply_idempotency_key=$4 where id=$1 returning to_jsonb(r)`, id, p.UserID, audit, key[:]).Scan(&out)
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
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error { var e error; out, e = s.decide(ctx, tx, p, id, apply); return e })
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
	ArchiveID, ConfigID *uuid.UUID
	Limit               int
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
	f := authz.BuildArchiveSQL(*p, nil, true, 4)
	if p.Role == authz.RoleAdmin {
		f.SQL = "true"
	}
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		out, e = getList(ctx, tx, `select to_jsonb(r) from qi.plugin_runs r join qi.archives a on a.id=r.archive_id where ($1::uuid is null or r.archive_id=$1) and ($2::uuid is null or r.config_id=$2) and `+f.SQL+` order by started_at desc,r.id limit $3`, append([]any{q.ArchiveID, q.ConfigID, q.Limit}, f.Args...)...)
		return e
	})
	return
}
