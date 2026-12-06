package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/config"
	"nitold/internal/jobs"
	"nitold/internal/media"
	"nitold/internal/storage/pg"
)

type Service struct {
	pool       *pgxpool.Pool
	loader     *authz.Loader
	catalog    *catalog.Service
	settings   config.Config
	runner     *Runner
	vault      Vault
	jobs       *jobs.Store
	Sources    media.SourceOpener
	Renderer   media.Renderer
	AfterApply func()
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader, cat *catalog.Service, c config.Config, queue *jobs.Store) *Service {
	return &Service{pool: pool, loader: loader, catalog: cat, settings: c, runner: NewRunner(c.DenoBin, c.PluginEndpoint), vault: Vault{c.VaultKEK}, jobs: queue}
}

type Document = json.RawMessage

func (s *Service) admin(ctx context.Context, actor uuid.UUID, fn func(pgx.Tx) error) error {
	return pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		var ok bool
		e := tx.QueryRow(ctx, `select true from qi.users where id=$1 and status='active' and role='admin' for share`, actor).Scan(&ok)
		if errors.Is(e, pgx.ErrNoRows) {
			return authz.ErrNotAdmin
		}
		if e != nil {
			return e
		}
		return fn(tx)
	})
}
func getList(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]Document, error) {
	rows, e := tx.Query(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowTo[Document])
}
func canonical(raw []byte) ([]byte, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		return nil, e
	}
	return json.Marshal(v)
}

const pluginDTO = `(to_jsonb(p)-'entry_source')`

func (s *Service) install(ctx context.Context, tx pgx.Tx, actor uuid.UUID, raw Document, src string, dev bool) (out Document, e error) {
	m, e := ValidateManifest(raw, src)
	if e != nil {
		return nil, e
	}
	canon, e := canonical(raw)
	if e != nil {
		return nil, e
	}
	hash := sha256.New()
	hash.Write(canon)
	hash.Write([]byte{0})
	hash.Write([]byte(src))
	sum := hash.Sum(nil)
	e = tx.QueryRow(ctx, `insert into qi.js_plugins as p(plugin_key,version,display_name,entry_source,manifest,package_sha256,installed_by) values($1,$2,$3,$4,$5,$6,$7) on conflict(plugin_key,version) do nothing returning `+pluginDTO, m.ID, m.Version, m.Name, src, raw, sum, actor).Scan(&out)
	if !errors.Is(e, pgx.ErrNoRows) {
		return
	}
	var id uuid.UUID
	var unchanged, sameManifest bool
	e = tx.QueryRow(ctx, `select id,package_sha256=$3,manifest=$4,`+pluginDTO+` from qi.js_plugins p where plugin_key=$1 and version=$2 for update`, m.ID, m.Version, sum, raw).Scan(&id, &unchanged, &sameManifest, &out)
	if e != nil || unchanged {
		return
	}
	if !dev {
		return nil, ErrConflict
	}
	// Source hot reload never changes approved bindings. Only an explicit admin
	// reinstall may replace a manifest in-place, and it requires fresh grants.
	e = tx.QueryRow(ctx, `update qi.js_plugins p set display_name=$2,entry_source=$3,manifest=$4,package_sha256=$5,installed_by=$6,installed_at=now() where id=$1 returning `+pluginDTO, id, m.Name, src, raw, sum, actor).Scan(&out)
	if e != nil {
		return nil, e
	}
	_, e = tx.Exec(ctx, `update qi.plugin_configs set row_version=row_version+1,updated_at=now(),enabled=enabled and $2,grants=case when $2 then grants else '{}'::jsonb end,grant_version=grant_version+case when $2 then 0 else 1 end where plugin_id=$1`, id, sameManifest)
	return
}
func (s *Service) Install(ctx context.Context, actor uuid.UUID, raw Document, src string) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		var err error
		out, err = s.install(ctx, tx, actor, raw, src, false)
		return err
	})
	return
}
func readDev(dir, name string) (Document, string, error) {
	if dir == "" || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, "", ErrInvalid
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, "", e
	}
	defer root.Close()
	sub, e := root.OpenRoot(name)
	if e != nil {
		return nil, "", e
	}
	defer sub.Close()
	read := func(file string, n int) ([]byte, error) {
		f, e := sub.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Size() > int64(n) {
			return nil, ErrInvalid
		}
		b, e := io.ReadAll(io.LimitReader(f, int64(n+1)))
		if len(b) > n {
			return nil, ErrInvalid
		}
		return b, e
	}
	m, e := read("plugin.json", maxManifest)
	if e != nil {
		return nil, "", e
	}
	src, e := read("index.js", maxSource)
	return m, string(src), e
}
func (s *Service) InstallFromDev(ctx context.Context, actor uuid.UUID, name string) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		m, src, e := readDev(s.settings.PluginsDevDir, name)
		if e != nil {
			return e
		}
		out, e = s.install(ctx, tx, actor, m, src, true)
		return e
	})
	return
}
func (s *Service) ListPlugins(ctx context.Context, actor uuid.UUID) (any, error) {
	var items []Document
	e := s.admin(ctx, actor, func(tx pgx.Tx) error {
		var e error
		items, e = getList(ctx, tx, `select `+pluginDTO+` from qi.js_plugins p order by plugin_key,version`)
		return e
	})
	if e != nil {
		return nil, e
	}
	dev := []map[string]any{}
	if dir := s.settings.PluginsDevDir; dir != "" {
		entries, e := os.ReadDir(dir)
		if e != nil {
			return nil, e
		}
		for _, d := range entries {
			if !d.IsDir() {
				continue
			}
			raw, src, e := readDev(dir, d.Name())
			if e != nil {
				continue
			}
			if _, e = ValidateManifest(raw, src); e == nil {
				dev = append(dev, map[string]any{"dev_dir_name": d.Name(), "manifest": raw})
			}
		}
	}
	mode := "local"
	if s.runner.Endpoint != "" {
		mode = "sidecar"
	}
	return map[string]any{"items": items, "dev_items": dev, "runtime": map[string]any{"enabled": s.settings.PluginsEnabled, "mode": mode, "dev_dir_configured": s.settings.PluginsDevDir != "", "deno_available": s.runner.Available(ctx)}}, nil
}

type ConfigInput struct {
	PluginID   uuid.UUID  `json:"plugin_id"`
	LibraryID  *uuid.UUID `json:"library_id"`
	Name       string     `json:"name"`
	Enabled    bool       `json:"enabled"`
	Config     Document   `json:"config"`
	Grants     Document   `json:"grants"`
	HookEvents []string   `json:"hook_events"`
	RunAs      *uuid.UUID `json:"run_as_user_id"`
}
type ConfigUpdate struct {
	RowVersion int64    `json:"row_version"`
	Name       *string  `json:"name"`
	Enabled    *bool    `json:"enabled"`
	Config     Document `json:"config"`
	Grants     Document `json:"grants"`
	HookEvents []string `json:"hook_events"`
	RunAs      Document `json:"run_as_user_id"`
}

func checkGrants(raw Document) error {
	var g Capabilities
	if strictShape(raw, &g) != nil || !g.valid() {
		return ErrInvalid
	}
	return nil
}
func (s *Service) ListConfigs(ctx context.Context, actor uuid.UUID) (out []Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		var e error
		out, e = getList(ctx, tx, `select to_jsonb(c) from qi.plugin_configs c order by name,id`)
		return e
	})
	return
}
func (s *Service) CreateConfig(ctx context.Context, actor uuid.UUID, in ConfigInput) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		if in.Grants == nil {
			in.Grants = Document(`{}`)
		}
		if in.Config == nil {
			in.Config = Document(`{}`)
		}
		if e := checkGrants(in.Grants); e != nil {
			return e
		}
		return tx.QueryRow(ctx, `insert into qi.plugin_configs as c(plugin_id,library_id,name,enabled,config,grants,hook_events,run_as_user_id,created_by) values($1,$2,$3,$4,$5,$6,coalesce($7::text[],'{}'),$8,$9) returning to_jsonb(c)`, in.PluginID, in.LibraryID, in.Name, in.Enabled, in.Config, in.Grants, in.HookEvents, in.RunAs, actor).Scan(&out)
	})
	return
}
func (s *Service) UpdateConfig(ctx context.Context, actor, id uuid.UUID, in ConfigUpdate) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		if in.Grants != nil {
			if e := checkGrants(in.Grants); e != nil {
				return e
			}
		}
		e := tx.QueryRow(ctx, `update qi.plugin_configs c set name=coalesce($3,name),enabled=coalesce($4,enabled),config=coalesce($5,config),grants=coalesce($6,grants),grant_version=grant_version+case when grants<>coalesce($6,grants) then 1 else 0 end,hook_events=coalesce($7,hook_events),run_as_user_id=case when $8::jsonb is null then run_as_user_id else ($8::jsonb#>>'{}')::uuid end,row_version=row_version+1,updated_at=now() where id=$1 and row_version=$2 returning to_jsonb(c)`, id, in.RowVersion, in.Name, in.Enabled, in.Config, in.Grants, in.HookEvents, in.RunAs).Scan(&out)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrConflict
		}
		return e
	})
	return
}
func (s *Service) DeleteConfig(ctx context.Context, actor, id uuid.UUID) error {
	return s.admin(ctx, actor, func(tx pgx.Tx) error {
		var ok bool
		return tx.QueryRow(ctx, `delete from qi.plugin_configs where id=$1 returning true`, id).Scan(&ok)
	})
}
func (s *Service) ListSecrets(ctx context.Context, actor, id uuid.UUID) (out []SecretMeta, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		var e error
		out, e = s.vault.ListSecretMeta(ctx, tx, id)
		return e
	})
	return
}
func (s *Service) rotate(ctx context.Context, actor, id uuid.UUID, name string, value *string) error {
	return s.admin(ctx, actor, func(tx pgx.Tx) error {
		var ok bool
		if e := tx.QueryRow(ctx, `update qi.plugin_configs set credential_version=credential_version+1,updated_at=now() where id=$1 returning true`, id).Scan(&ok); e != nil {
			return e
		}
		if value != nil {
			return s.vault.PutSecret(ctx, tx, id, name, *value)
		}
		return s.vault.RevokeSecret(ctx, tx, id, name)
	})
}
func (s *Service) PutSecret(ctx context.Context, actor, id uuid.UUID, name, value string) error {
	return s.rotate(ctx, actor, id, name, &value)
}
func (s *Service) RevokeSecret(ctx context.Context, actor, id uuid.UUID, name string) error {
	return s.rotate(ctx, actor, id, name, nil)
}
func (s *Service) policy(ctx context.Context, actor uuid.UUID) (*authz.UserPolicy, error) {
	p, e := s.loader.Load(ctx, actor)
	if e == nil && p.Role != authz.RoleAdmin && p.Role != authz.RoleManager {
		return nil, auth.ErrForbidden
	}
	return p, e
}
func managed(p *authz.UserPolicy) []uuid.UUID {
	ids := []uuid.UUID{}
	for id := range p.Libraries {
		if p.HasLibraryManage(id) {
			ids = append(ids, id)
		}
	}
	return ids
}
func (s *Service) ListRunnableConfigs(ctx context.Context, actor uuid.UUID, lib *uuid.UUID) (out []Document, e error) {
	p, e := s.policy(ctx, actor)
	if e != nil {
		return nil, e
	}
	ids := managed(p)
	admin := p.Role == authz.RoleAdmin
	if lib != nil && !p.HasLibraryManage(*lib) || !admin && len(ids) == 0 {
		return nil, auth.ErrForbidden
	}
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		out, e = getList(ctx, tx, `select jsonb_build_object('id',id,'plugin_id',plugin_id,'library_id',library_id,'name',name,'enabled',enabled) from qi.plugin_configs where enabled and (library_id is null or (($1 or library_id=any($2)) and ($3::uuid is null or library_id=$3))) order by name`, admin, ids, lib)
		return e
	})
	return
}

// Source-only changes in an explicitly mounted development package take effect on
// the next invocation. Never substitute a changed manifest for approved bindings.
func (s *Service) devSource(raw Document, installed string) string {
	dir := s.settings.PluginsDevDir
	if dir == "" {
		return installed
	}
	dirs, _ := os.ReadDir(dir)
	expected, _ := canonical(raw)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		doc, src, e := readDev(dir, d.Name())
		if e != nil {
			continue
		}
		canon, e := canonical(doc)
		if e == nil && bytes.Equal(expected, canon) && strings.TrimSpace(src) != "" {
			return src
		}
	}
	return installed
}
