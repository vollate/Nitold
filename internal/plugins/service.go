package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	"nitold/internal/plugins/builtin"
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

const insertPackage = `insert into qi.js_plugins as p(plugin_key,version,display_name,entry_source,manifest,package_sha256,installed_by) values($1,$2,$3,$4,$5,$6,$7) on conflict(plugin_key,version) do nothing`

func packageHash(raw Document, src string) ([]byte, error) {
	canon, e := canonical(raw)
	if e != nil {
		return nil, e
	}
	hash := sha256.New()
	hash.Write(canon)
	hash.Write([]byte{0})
	hash.Write([]byte(src))
	return hash.Sum(nil), nil
}
func (s *Service) install(ctx context.Context, tx pgx.Tx, actor uuid.UUID, raw Document, src string, dev bool) (out Document, e error) {
	m, e := ValidateManifest(raw, src)
	if e != nil {
		return nil, e
	}
	sum, e := packageHash(raw, src)
	if e != nil {
		return nil, e
	}
	e = tx.QueryRow(ctx, insertPackage+` returning `+pluginDTO, m.ID, m.Version, m.Name, src, raw, sum, actor).Scan(&out)
	if !errors.Is(e, pgx.ErrNoRows) {
		return
	}
	var id uuid.UUID
	var unchanged, sameManifest bool
	var priorRaw Document
	e = tx.QueryRow(ctx, `select id,package_sha256=$3,manifest=$4,manifest->'capabilities',`+pluginDTO+` from qi.js_plugins p where plugin_key=$1 and version=$2 for update`, m.ID, m.Version, sum, raw).Scan(&id, &unchanged, &sameManifest, &priorRaw, &out)
	if e != nil || unchanged {
		return
	}
	if !dev {
		return nil, ErrConflict
	}
	// Source hot reload never changes approved bindings. Only an explicit admin
	// reinstall may replace a manifest in-place.
	e = tx.QueryRow(ctx, `update qi.js_plugins p set display_name=$2,entry_source=$3,manifest=$4,package_sha256=$5,installed_by=$6,installed_at=now() where id=$1 returning `+pluginDTO, id, m.Name, src, raw, sum, actor).Scan(&out)
	if e != nil {
		return nil, e
	}
	var prior Capabilities
	if err := json.Unmarshal(priorRaw, &prior); err != nil {
		return nil, err
	}
	oldLevel, newLevel := AccessLevel(prior), AccessLevel(m.Capabilities)
	escalates := oldLevel == "r" && newLevel == "rw"
	// On a same-level refresh, inherit new defaults without broadening an
	// explicit subset (in particular, a read-only subset of an rw manifest).
	// Runtime always intersects the saved grant with the current declaration.
	_, e = tx.Exec(ctx, `update qi.plugin_configs set row_version=row_version+1,updated_at=now(),enabled=enabled and not $3,
 grants=case when $2 then grants when $3 then '{}'::jsonb
 when $6 and grants not in ('{}'::jsonb,$7::jsonb) then grants else $4::jsonb->'capabilities' end,
 hook_events=case when $5 then '{}'::text[] else hook_events end,
 grant_version=grant_version+case when $2 then 0 else 1 end where plugin_id=$1`, id, sameManifest, escalates, raw, slices.Contains(m.Types, "login"), oldLevel == newLevel, priorRaw)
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
func (s *Service) SeedBuiltins(ctx context.Context) error {
	items, e := builtin.List()
	if e != nil {
		return e
	}
	return pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		for _, b := range items {
			sum, e := packageHash(b.Manifest, b.Source)
			if e != nil {
				return e
			}
			if _, e = tx.Exec(ctx, insertPackage, b.Parsed.ID, b.Parsed.Version, b.Parsed.Name, b.Source, b.Manifest, sum, nil); e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *Service) InstallBuiltin(ctx context.Context, actor uuid.UUID, name string) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		b, e := builtin.Read(name)
		if e != nil {
			return e
		}
		out, e = s.install(ctx, tx, actor, b.Manifest, b.Source, true)
		return e
	})
	return
}
func (s *Service) SyncBuiltins(ctx context.Context, actor uuid.UUID) ([]Document, error) {
	var out []Document
	e := s.admin(ctx, actor, func(tx pgx.Tx) error {
		items, e := builtin.List()
		if e != nil {
			return e
		}
		for _, b := range items {
			doc, e := s.install(ctx, tx, actor, b.Manifest, b.Source, true)
			if e != nil {
				return e
			}
			out = append(out, doc)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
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
	packages, e := builtin.List()
	if e != nil {
		return nil, e
	}
	builtinItems := make([]map[string]any, 0, len(packages))
	for _, b := range packages {
		sum, err := packageHash(b.Manifest, b.Source)
		if err != nil {
			return nil, err
		}
		// Match the bytea hex representation in the installed plugin DTO.
		builtinItems = append(builtinItems, map[string]any{
			"builtin_name": b.Name, "manifest": b.Manifest, "package_sha256": `\x` + hex.EncodeToString(sum),
		})
	}
	mode := "local"
	if s.runner.Endpoint != "" {
		mode = "sidecar"
	}
	return map[string]any{"items": items, "dev_items": dev, "builtin_items": builtinItems, "runtime": map[string]any{"enabled": s.settings.PluginsEnabled, "mode": mode, "dev_dir_configured": s.settings.PluginsDevDir != "", "deno_available": s.runner.Available(ctx)}}, nil
}

type ConfigInput struct {
	PluginID      uuid.UUID  `json:"plugin_id"`
	LoginConfigID *uuid.UUID `json:"login_config_id"`
	LibraryID     *uuid.UUID `json:"library_id"`
	Name          string     `json:"name"`
	Enabled       bool       `json:"enabled"`
	Config        Document   `json:"config"`
	Grants        Document   `json:"grants"`
	HookEvents    []string   `json:"hook_events"`
	RunAs         *uuid.UUID `json:"run_as_user_id"`
}
type ConfigUpdate struct {
	RowVersion    int64    `json:"row_version"`
	LoginConfigID Document `json:"login_config_id"`
	Name          *string  `json:"name"`
	Enabled       *bool    `json:"enabled"`
	Config        Document `json:"config"`
	Grants        Document `json:"grants"`
	HookEvents    []string `json:"hook_events"`
	RunAs         Document `json:"run_as_user_id"`
}

func checkGrants(raw Document) error {
	var g Capabilities
	if strictShape(raw, &g) != nil || !g.Valid() {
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

// Lock both packages and the credential configuration until the binding is committed.
func validateLoginConfig(ctx context.Context, tx pgx.Tx, pluginID uuid.UUID, libraryID, loginID *uuid.UUID) error {
	if loginID == nil {
		return nil
	}
	var ok bool
	e := tx.QueryRow(ctx, `select true from qi.js_plugins j join qi.plugin_configs lc on lc.id=$2 join qi.js_plugins lj on lj.id=lc.plugin_id
 where j.id=$1 and not (j.manifest->'types' ? 'login') and lj.manifest->'types' ? 'login'
 and (coalesce(j.manifest->>'loginFrom','')='' or j.manifest->>'loginFrom'=lj.plugin_key)
 and (lc.library_id is null or lc.library_id=$3) for share of j,lc,lj`, pluginID, loginID, libraryID).Scan(&ok)
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrInvalid
	}
	return e
}
func configManifest(ctx context.Context, tx pgx.Tx, plugin uuid.UUID) (Manifest, Document, error) {
	var raw, caps Document
	var src string
	if err := tx.QueryRow(ctx, `select manifest,entry_source,manifest->'capabilities' from qi.js_plugins where id=$1 for share`, plugin).Scan(&raw, &src, &caps); err != nil {
		return Manifest{}, nil, err
	}
	m, err := ValidateManifest(raw, src)
	return m, caps, err
}

func emptyObject(raw Document) bool {
	var compact bytes.Buffer
	return json.Compact(&compact, raw) == nil && compact.String() == "{}"
}
func (s *Service) CreateConfig(ctx context.Context, actor uuid.UUID, in ConfigInput) (out Document, e error) {
	e = s.admin(ctx, actor, func(tx pgx.Tx) error {
		m, caps, e := configManifest(ctx, tx, in.PluginID)
		if e != nil {
			return e
		}
		if len(in.HookEvents) > 0 {
			if slices.Contains(m.Types, "login") {
				return ErrInvalid
			}
			if in.RunAs == nil {
				in.RunAs = &actor
			}
		}
		if len(in.Grants) == 0 || emptyObject(in.Grants) {
			in.Grants = caps
		}
		if in.Config == nil {
			in.Config = Document(`{}`)
		}
		if e := checkGrants(in.Grants); e != nil {
			return e
		}
		if e := validateLoginConfig(ctx, tx, in.PluginID, in.LibraryID, in.LoginConfigID); e != nil {
			return e
		}
		return tx.QueryRow(ctx, `insert into qi.plugin_configs as c(plugin_id,library_id,name,enabled,config,grants,hook_events,run_as_user_id,created_by,login_config_id) values($1,$2,$3,$4,$5,$6,coalesce($7::text[],'{}'),$8,$9,$10) returning to_jsonb(c)`, in.PluginID, in.LibraryID, in.Name, in.Enabled, in.Config, in.Grants, in.HookEvents, in.RunAs, actor, in.LoginConfigID).Scan(&out)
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
		var plugin uuid.UUID
		var lib, login *uuid.UUID
		var grants Document
		var hooks []string
		var runAs *uuid.UUID
		e := tx.QueryRow(ctx, `select plugin_id,library_id,login_config_id,grants,hook_events,run_as_user_id from qi.plugin_configs where id=$1 and row_version=$2 for update`, id, in.RowVersion).Scan(&plugin, &lib, &login, &grants, &hooks, &runAs)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrConflict
		}
		if e != nil {
			return e
		}
		m, caps, e := configManifest(ctx, tx, plugin)
		if e != nil {
			return e
		}
		if in.Grants == nil && in.Enabled != nil && *in.Enabled && emptyObject(grants) {
			in.Grants = caps
		}
		if in.RunAs != nil && json.Unmarshal(in.RunAs, &runAs) != nil {
			return ErrInvalid
		}
		if in.HookEvents != nil {
			hooks = in.HookEvents
		}
		if len(hooks) > 0 {
			if slices.Contains(m.Types, "login") {
				return ErrInvalid
			}
			if runAs == nil || in.HookEvents != nil && in.RunAs == nil {
				runAs = &actor
			}
		}
		if in.LoginConfigID != nil {
			var text *string
			if json.Unmarshal(in.LoginConfigID, &text) != nil {
				return ErrInvalid
			}
			login = nil
			if text != nil {
				parsed, err := uuid.Parse(*text)
				if err != nil {
					return ErrInvalid
				}
				login = &parsed
			}
		}
		if login != nil && *login == id {
			return ErrInvalid
		}
		if e = validateLoginConfig(ctx, tx, plugin, lib, login); e != nil {
			return e
		}
		e = tx.QueryRow(ctx, `update qi.plugin_configs c set login_config_id=$9,name=coalesce($3,name),enabled=coalesce($4,enabled),config=coalesce($5,config),grants=coalesce($6,grants),grant_version=grant_version+case when grants<>coalesce($6,grants) then 1 else 0 end,hook_events=coalesce($7,hook_events),run_as_user_id=$8,row_version=row_version+1,updated_at=now() where id=$1 and row_version=$2 returning to_jsonb(c)`, id, in.RowVersion, in.Name, in.Enabled, in.Config, in.Grants, in.HookEvents, runAs, login).Scan(&out)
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

// Seeding deliberately leaves installed versions untouched. Supply manual input
// metadata to pre-schema builds only when the entire original package matches,
// without reinstalling code or changing any saved config, grant or binding.
var legacyBuiltinInputs = sync.OnceValues(func() (map[string]map[string]any, error) {
	items, err := builtin.List()
	if err != nil {
		return nil, err
	}
	schemas := make(map[string]map[string]any)
	for _, b := range items {
		if b.Parsed.InputSchema == nil {
			continue
		}
		var fields map[string]Document
		if err := json.Unmarshal(b.Manifest, &fields); err != nil {
			return nil, err
		}
		delete(fields, "inputSchema")
		raw, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		sum, err := packageHash(raw, b.Source)
		if err != nil {
			return nil, err
		}
		schemas[hex.EncodeToString(sum)] = b.Parsed.InputSchema
		if b.Name == "neo-ehentai" {
			// Keep URL input for pre-schema packages before and after uploader decoding.
			schemas["bef95a16da26a45ae2468316c8a88beca1412a35985a64e99b586d88dd69b4a5"] = b.Parsed.InputSchema
			schemas["a4dc6535e90c222d79284f452fa828796ee32300bd5efcc45ebe159890adb7d5"] = b.Parsed.InputSchema
		}
	}
	return schemas, nil
})

type RunnableConfigs struct {
	Runtime struct {
		Enabled   bool `json:"enabled"`
		Available bool `json:"available"`
	} `json:"runtime"`
	Items []Document `json:"items"`
}

func (s *Service) ListRunnableConfigs(ctx context.Context, actor uuid.UUID, lib *uuid.UUID) (out RunnableConfigs, e error) {
	p, e := s.policy(ctx, actor)
	if e != nil {
		return out, e
	}
	ids := managed(p)
	admin := p.Role == authz.RoleAdmin
	if lib != nil && !p.HasLibraryManage(*lib) || !admin && len(ids) == 0 {
		return out, auth.ErrForbidden
	}
	out.Runtime.Enabled = s.settings.PluginsEnabled
	if !out.Runtime.Enabled {
		out.Items = []Document{}
		return out, nil
	}
	legacy, e := legacyBuiltinInputs()
	if e != nil {
		return out, e
	}
	out.Runtime.Available = s.runner.Available(ctx)
	e = pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		out.Items, e = getList(ctx, tx, `select jsonb_build_object(
 'id',c.id,'plugin_id',c.plugin_id,'plugin_key',j.plugin_key,'library_id',c.library_id,'name',c.name,'enabled',c.enabled,
 'version',j.version,'types',j.manifest->'types','description',coalesce(j.manifest->>'description',''),
 'input_schema',coalesce(j.manifest->'inputSchema',$4::jsonb->encode(j.package_sha256,'hex')))
 from qi.plugin_configs c join qi.js_plugins j on j.id=c.plugin_id
 where not (j.manifest->'types' ? 'login') and c.enabled
 and (c.library_id is null or (($1 or c.library_id=any($2)) and ($3::uuid is null or c.library_id=$3)))
 and (c.login_config_id is null or exists (
   select from qi.plugin_configs lc join qi.js_plugins lj on lj.id=lc.plugin_id
   where lc.id=c.login_config_id and lc.enabled and lc.login_config_id is null and lj.manifest->'types' ? 'login'
   and (coalesce(j.manifest->>'loginFrom','')='' or j.manifest->>'loginFrom'=lj.plugin_key)
   and (lc.library_id is null or lc.library_id=c.library_id)))
 order by c.name,c.id`, admin, ids, lib, legacy)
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
