import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { admin, api } from '../api/client'
import type {
  AdminLibrary,
  InstalledPlugin,
  PluginConfig,
  PluginInventory,
  PluginManifest,
  PluginRun,
} from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'
import { Plus } from '../ui/Icons'
import {
  isUnchangedRun,
  PatchPreview,
  PluginLogs,
  RunFailure,
  UnchangedResult,
  useRunDecision,
} from '../plugins/RunPlugin'
import { Capabilities, InstallDialog, usePluginWrite } from './PluginForms'
import { accessLevel } from './pluginSchema'
import { PluginSettings } from './PluginSettings'
import { useLibraries } from './shared'

interface PluginEntry {
  manifest: PluginManifest
  installed?: InstalledPlugin
  builtin?: NonNullable<PluginInventory['builtin_items']>[number]
  dev?: PluginInventory['dev_items'][number]
}

function pluginEntries({ items, builtin_items, dev_items, runtime }: PluginInventory) {
  const rows: PluginEntry[] = items.map((installed) => ({
    installed,
    manifest: installed.manifest,
  }))
  function match(manifest: PluginManifest) {
    const candidates = rows.filter(
      (row) => (row.installed?.plugin_key ?? row.manifest.id) === manifest.id,
    )
    const row = candidates.find((row) => row.manifest.version === manifest.version) ?? candidates[0]
    if (row) return row
    const added: PluginEntry = { manifest }
    rows.push(added)
    return added
  }
  for (const builtin of builtin_items ?? []) match(builtin.manifest).builtin = builtin
  if (runtime.dev_dir_configured) for (const dev of dev_items ?? []) match(dev.manifest).dev = dev
  return rows.sort(
    (a, b) =>
      Number(b.manifest.types.includes('login')) - Number(a.manifest.types.includes('login')) ||
      (a.installed?.display_name ?? a.manifest.name).localeCompare(
        b.installed?.display_name ?? b.manifest.name,
      ),
  )
}

function LoginTest({ id, enabled }: { id: string; enabled: boolean }) {
  const { t } = useI18n()
  const test = useMutation({ mutationFn: () => admin.testPluginLogin(id) })
  return (
    <>
      <button type="button" disabled={!enabled || test.isPending} onClick={() => test.mutate()}>
        {t('plugin.testLogin')}
      </button>
      {test.data && (
        <p role="status" className={test.data.ok ? 'diff-add' : 'diff-remove'}>
          {t(test.data.ok ? 'plugin.loginSuccess' : 'plugin.loginFailure')} {test.data.message}
        </p>
      )}
      <PluginLogs logs={test.data?.logs} />
      {test.error && <ErrorBox error={test.error} />}
    </>
  )
}

function RunCard({ run, name, enabled }: { run: PluginRun; name: string; enabled: boolean }) {
  const { t, locale } = useI18n(),
    decision = useRunDecision()
  const unchanged = isUnchangedRun(run)
  return (
    <article className="plugin-item stack">
      <div className="plugin-head">
        <strong>{name}</strong>
        <div className="pills">
          <span className="badge">{t(`jobs.status.${run.status}`)}</span>
          {!unchanged && run.apply_status !== 'none' && (
            <span className="badge">{t(`plugin.${run.apply_status}`)}</span>
          )}
        </div>
      </div>
      <small>
        {new Date(run.started_at).toLocaleString(locale)} ·{' '}
        <Link className="text-link" to={'/archives/' + encodeURIComponent(run.archive_id)}>
          {run.archive_title || run.archive_id}
        </Link>
      </small>
      {unchanged ? (
        <UnchangedResult run={run} />
      ) : (
        run.patch_diff && <PatchPreview diff={run.patch_diff} />
      )}
      {run.status === 'failed' && <RunFailure run={run} />}
      <PluginLogs logs={run.logs} />
      {!unchanged && run.apply_status === 'preview' && (
        <div className="actions">
          <button
            className="primary"
            disabled={!enabled || decision.isPending}
            onClick={() => decision.mutate({ id: run.id, apply: true })}
          >
            {t('plugin.apply')}
          </button>
          <button
            disabled={decision.isPending}
            onClick={() => decision.mutate({ id: run.id, apply: false })}
          >
            {t('plugin.reject')}
          </button>
        </div>
      )}
      {decision.error && <ErrorBox error={decision.error} />}
    </article>
  )
}
function RecentRuns({ configs, enabled }: { configs: PluginConfig[]; enabled: boolean }) {
  const { t } = useI18n(),
    details = useRef<HTMLDetailsElement>(null),
    [open, setOpen] = useState(false),
    runs = useQuery({
      queryKey: ['plugin-runs'],
      queryFn: () => api.listPluginRuns({ limit: 30 }),
      refetchInterval: (q) =>
        open || q.state.data?.items?.some((r) => r.status === 'running') ? 5000 : false,
    })
  const pending = runs.data?.items.some(
    (r) => (r.apply_status === 'preview' && !isUnchangedRun(r)) || r.status === 'running',
  )
  useEffect(() => {
    if (pending && details.current) details.current.open = true
  }, [pending])
  return (
    <details
      ref={details}
      className="panel plugin-runs-details"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary>
        {t('plugin.recent')} {runs.data && <span className="badge">{runs.data.items.length}</span>}
      </summary>
      <div className="stack">
        {runs.error ? (
          <ErrorBox error={runs.error} retry={runs.refetch} />
        ) : !runs.data ? (
          <Loading />
        ) : !runs.data.items.length ? (
          <p>{t('plugin.noRuns')}</p>
        ) : (
          runs.data.items.map((r) => (
            <RunCard
              key={r.id}
              run={r}
              enabled={enabled}
              name={configs.find((c) => c.id === r.config_id)?.name ?? r.config_id}
            />
          ))
        )}
      </div>
    </details>
  )
}
function DeleteDialog({ config, close }: { config: PluginConfig; close: () => void }) {
  const { t } = useI18n(),
    action = usePluginWrite(close)
  return (
    <Dialog title={t('common.confirmDelete')} close={close} busy={action.isPending}>
      <div className="plugin-form stack">
        <p>{t('plugin.deleteHint', { name: config.name })}</p>
        {action.error && <ErrorBox error={action.error} />}
        <div className="actions dialog-actions">
          <button className="ghost" disabled={action.isPending} onClick={close}>
            {t('common.cancel')}
          </button>
          <button
            className="danger"
            disabled={action.isPending}
            onClick={() => action.mutate(() => admin.deletePluginConfig(config.id))}
          >
            {t('common.delete')}
          </button>
        </div>
      </div>
    </Dialog>
  )
}

type WorkspaceData = {
  plugins: InstalledPlugin[]
  configs: PluginConfig[]
  libraries: AdminLibrary[]
  enabled: boolean
}
function PluginRow({
  entry: { manifest, installed, builtin, dev },
  plugins,
  configs,
  libraries,
  enabled,
}: WorkspaceData & { entry: PluginEntry }) {
  const { t } = useI18n(),
    action = usePluginWrite()
  const [visited, setVisited] = useState(false),
    [selection, select] = useState<string>(),
    [error, reportError] = useState<unknown>(),
    [deleting, setDeleting] = useState<PluginConfig>()
  const own = configs.filter((c) => c.plugin_id === installed?.id),
    active = own.filter((c) => c.enabled).length
  const builtinDiffers =
    builtin?.package_sha256 &&
    installed?.version === builtin.manifest.version &&
    installed.package_sha256 !== builtin.package_sha256
  const level = accessLevel(manifest.capabilities)
  const access = t(`plugin.access.${level}`)
  const scopes = [{ id: '', name: t('categories.global') }, ...libraries]
  const available = scopes.filter((s) => !own.some((c) => (c.library_id ?? '') === s.id))
  const current =
    selection === 'new' && available.length
      ? undefined
      : (own.find((c) => c.id === selection) ?? own[0])
  const scopeName = (c: PluginConfig) =>
    scopes.find((s) => s.id === (c.library_id ?? ''))?.name ?? c.library_id ?? ''
  const tabs = !!own.length && (
    <div className="plugin-config-tabs" role="group" aria-label={t('plugin.configurations')}>
      {own.map((c) => (
        <button
          key={c.id}
          type="button"
          title={c.name}
          aria-pressed={c.id === current?.id}
          onClick={() => {
            reportError(null)
            select(c.id)
          }}
        >
          {scopeName(c)}
          {own.some((other) => other.id !== c.id && other.library_id === c.library_id) &&
            ` · ${c.name}`}
        </button>
      ))}
      {!!available.length && (
        <button
          type="button"
          aria-pressed={!current}
          onClick={() => {
            reportError(null)
            select('new')
          }}
        >
          <Plus size={15} className="inline-block" /> {t('plugin.override')}
        </button>
      )}
    </div>
  )
  const packageInfo = (
    <div className="plugin-head">
      <small>
        <code>{manifest.id}</code> · v{manifest.version}
      </small>
      <div className="actions">
        {builtin && (
          <button
            type="button"
            disabled={action.isPending}
            onClick={() =>
              action.mutate(() => admin.installPlugin({ builtin_name: builtin.builtin_name }))
            }
          >
            {t(installed ? 'plugin.resync' : 'plugin.installBuiltin')}
            {dev && ` · ${t('plugin.builtinBadge')}`}
          </button>
        )}
        {dev && (
          <button
            type="button"
            disabled={action.isPending}
            onClick={() =>
              action.mutate(() => admin.installPlugin({ dev_dir_name: dev.dev_dir_name }))
            }
          >
            {t(installed ? 'plugin.resync' : 'plugin.installBuiltin')}
            {builtin && ` · ${t('plugin.devBadge')}`}
          </button>
        )}
      </div>
    </div>
  )
  return (
    <details
      className="plugin-row"
      onToggle={(e) => {
        if (e.currentTarget.open) setVisited(true)
      }}
    >
      <summary className="plugin-row-summary">
        <span className="plugin-row-title">
          <strong>{manifest.name}</strong>
          <span className="badge" title={access} aria-label={access}>
            {level.toUpperCase()}
          </span>
          {own.some((c) => c.enabled && c.hook_events?.includes('archive.imported')) && (
            <span className="badge">
              {t('plugin.autoBadge')}
              {own.length > 1 &&
                ` · ${own
                  .filter((c) => c.enabled && c.hook_events?.includes('archive.imported'))
                  .map(scopeName)
                  .join(', ')}`}
            </span>
          )}
          {builtin && (
            <span className="badge">
              {t(builtinDiffers ? 'plugin.builtinDiffers' : 'plugin.builtinBadge')}
            </span>
          )}
          {dev && <span className="badge">{t('plugin.devBadge')}</span>}
          {manifest.types.map((type) => (
            <span className="badge" key={type}>
              {type}
            </span>
          ))}
        </span>
        <span className={'badge plugin-status ' + (active ? 'diff-add' : '')}>
          {t(
            !installed && !builtin
              ? 'plugin.notInstalled'
              : !own.length
                ? 'plugin.notConfigured'
                : active
                  ? 'categories.enabled'
                  : 'people.status.disabled',
          )}
          {active > 0 && own.length > 1 && ` · ${active}`}
        </span>
      </summary>
      {visited && (
        <div className="plugin-row-body stack">
          {builtinDiffers && <small>{t('plugin.resyncHint')}</small>}
          {manifest.description && (
            <small className="plugin-description">{manifest.description}</small>
          )}
          {action.error && <ErrorBox error={action.error} />}
          {error != null && <ErrorBox error={error} />}
          {tabs}
          {!installed && !builtin ? (
            <details className="plugin-subpanel">
              <summary>{t('plugin.advanced')}</summary>
              {packageInfo}
              <Capabilities declared={manifest.capabilities} />
            </details>
          ) : (
            <PluginSettings
              key={`${installed?.package_sha256}:${current?.id ?? 'new'}:${current?.row_version ?? available.map((s) => s.id).join(',')}`}
              manifest={manifest}
              installed={installed}
              builtinName={builtin?.builtin_name}
              config={current}
              configs={configs}
              plugins={plugins}
              scopes={available}
              packageInfo={packageInfo}
              saved={select}
              reportError={reportError}
              remove={
                current && (
                  <div>
                    <button type="button" className="danger" onClick={() => setDeleting(current)}>
                      {t('plugin.deleteConfig')}
                    </button>
                  </div>
                )
              }
              testLogin={
                current &&
                manifest.types.includes('login') && <LoginTest id={current.id} enabled={enabled} />
              }
            />
          )}
        </div>
      )}
      {deleting && <DeleteDialog config={deleting} close={() => setDeleting(undefined)} />}
    </details>
  )
}

export default function Plugins() {
  const { t } = useI18n(),
    [install, setInstall] = useState(false),
    action = usePluginWrite()
  const inventory = useQuery({ queryKey: ['admin', 'plugins'], queryFn: admin.plugins }),
    configs = useQuery({ queryKey: ['admin', 'plugin-configs'], queryFn: admin.pluginConfigs }),
    libs = useLibraries()
  for (const q of [inventory, configs, libs])
    if (q.error) return <ErrorBox error={q.error} retry={q.refetch} />
  if (!inventory.data || !configs.data || !libs.data) return <Loading />
  const { runtime, items, builtin_items } = inventory.data,
    rows = pluginEntries(inventory.data)
  return (
    <div className="plugin-console stack">
      <section className="panel plugin-head plugin-runtime">
        <div className="plugin-row-title">
          <h2>{t('plugin.runtime')}</h2>
          <span className={'badge ' + (runtime.enabled ? 'diff-add' : '')}>
            {t(runtime.enabled ? 'categories.enabled' : 'people.status.disabled')}
          </span>
          <span className="badge">
            {t(runtime.mode === 'local' ? 'plugin.local' : 'plugin.sidecar')}
          </span>
          <span className="badge">
            {t(runtime.deno_available ? 'plugin.available' : 'plugin.unavailable')}
          </span>
          {!runtime.enabled && (
            <small>
              {t('plugin.enableHint')} <code>PLUGINS_ENABLED=true</code>
            </small>
          )}
        </div>
        <div className="actions">
          <button onClick={() => setInstall(true)}>
            <Plus size={15} className="inline-block" /> {t('plugin.installCustom')}
          </button>
          {!!builtin_items?.length && (
            <button
              disabled={action.isPending}
              onClick={() => action.mutate(admin.syncBuiltinPlugins)}
            >
              {t('plugin.syncBuiltins')}
            </button>
          )}
        </div>
      </section>
      {action.error && <ErrorBox error={action.error} />}
      <div className="plugin-list">
        {!rows.length && <p>{t('plugin.noPackages')}</p>}
        {rows.map((entry) => (
          <PluginRow
            key={entry.manifest.id + '@' + entry.manifest.version}
            entry={entry}
            plugins={items}
            configs={configs.data.items}
            libraries={libs.data.items}
            enabled={runtime.enabled}
          />
        ))}
      </div>
      <RecentRuns configs={configs.data.items} enabled={runtime.enabled} />
      {install && <InstallDialog close={() => setInstall(false)} />}
    </div>
  )
}
