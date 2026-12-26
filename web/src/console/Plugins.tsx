import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { admin, api } from '../api/client'
import type {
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
import { PluginSettings } from './PluginSettings'
import { useConfirmation } from './shared'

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
  const failed = runs.data?.items.filter((r) => r.status === 'failed').length ?? 0
  const pending =
    runs.data?.items.filter(
      (r) => (r.apply_status === 'preview' && !isUnchangedRun(r)) || r.status === 'running',
    ).length ?? 0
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
        {t('plugin.recent')}
        {runs.error ? (
          <span className="diff-remove">{t('plugin.loadFailed')}</span>
        ) : (
          <span className="plugin-run-stats">
            {!!pending && <span>{t('plugin.pendingRuns', { count: pending })}</span>}
            {!!failed && (
              <span className="diff-remove">{t('plugin.failedRuns', { count: failed })}</span>
            )}
            {runs.data && !pending && !failed && <small>{runs.data.items.length}</small>}
          </span>
        )}
      </summary>
      <div className="stack">
        {runs.error ? (
          <ErrorBox error={runs.error} retry={runs.refetch} />
        ) : !runs.data ? (
          <Loading />
        ) : !runs.data.items.length ? (
          <p>{t('plugin.noRuns')}</p>
        ) : (
          runs.data.items.map((r) => {
            const config = configs.find((c) => c.id === r.config_id)
            return (
              <RunCard
                key={r.id}
                run={r}
                enabled={enabled && !!config?.enabled}
                name={config?.name ?? t('plugin.archived')}
              />
            )
          })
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
  enabled: boolean
}

function useSyncPlugins() {
  const { t } = useI18n()
  const action = usePluginWrite()
  const { confirm, dialog } = useConfirmation()
  async function sync(affected: string[], write: () => Promise<unknown>) {
    if (
      affected.length &&
      !(await confirm(
        t('plugin.confirmSync'),
        t('plugin.syncHint', { names: affected.join(', ') }),
      ))
    )
      return
    action.mutate(write)
  }
  return { sync, dialog, action }
}

function PluginRow({
  entry: { manifest, installed, builtin, dev },
  plugins,
  configs,
  enabled,
}: WorkspaceData & { entry: PluginEntry }) {
  const { t } = useI18n()
  const { sync, dialog, action } = useSyncPlugins()
  const [visited, setVisited] = useState(false),
    [deleting, setDeleting] = useState(false)
  const current = configs.find((c) => c.plugin_id === installed?.id)
  const builtinDiffers =
    builtin?.package_sha256 &&
    installed?.version === builtin.manifest.version &&
    installed.package_sha256 !== builtin.package_sha256
  const status =
    !installed && !builtin
      ? 'plugin.notInstalled'
      : !current
        ? 'plugin.notConfigured'
        : !current.enabled
          ? 'people.status.disabled'
          : !enabled
            ? 'plugin.configEnabled'
            : 'plugin.enabled'
  const packageInfo = (
    <>
      {manifest.description && <small className="plugin-description">{manifest.description}</small>}
      <div className="plugin-head">
        <small>
          <code>{manifest.id}</code> · v{manifest.version} · {manifest.types.join(', ')}
        </small>
        <div className="actions">
          {builtin && (
            <button
              type="button"
              disabled={action.isPending}
              onClick={() =>
                sync(installed?.version === builtin.manifest.version ? [manifest.name] : [], () =>
                  admin.installPlugin({ builtin_name: builtin.builtin_name }),
                )
              }
            >
              {t(installed ? 'plugin.resync' : 'plugin.installBuiltin')}
              {dev && ' · ' + t('plugin.builtinBadge')}
            </button>
          )}
          {dev && (
            <button
              type="button"
              disabled={action.isPending}
              onClick={() =>
                sync(installed?.version === dev.manifest.version ? [manifest.name] : [], () =>
                  admin.installPlugin({ dev_dir_name: dev.dev_dir_name }),
                )
              }
            >
              {t(installed ? 'plugin.resync' : 'plugin.installBuiltin')}
              {builtin && ' · ' + t('plugin.devBadge')}
            </button>
          )}
        </div>
      </div>
      {action.error && <ErrorBox error={action.error} />}
    </>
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
          {current?.enabled && current.hook_events?.includes('archive.imported') && (
            <small>{t('plugin.autoBadge')}</small>
          )}
          {builtinDiffers && <small className="diff-remove">{t('plugin.builtinDiffers')}</small>}
          {dev && <small>{t('plugin.devBadge')}</small>}
          {!builtin && !dev && <small>{t('plugin.custom')}</small>}
        </span>
        <span className={'plugin-status ' + (enabled && current?.enabled ? 'diff-add' : '')}>
          {t(status)}
        </span>
      </summary>
      {visited && (
        <div className="plugin-row-body stack">
          {builtinDiffers && <small>{t('plugin.resyncHint')}</small>}
          {!installed && !builtin ? (
            <div className="stack">
              {packageInfo}
              <Capabilities declared={manifest.capabilities} />
            </div>
          ) : (
            <PluginSettings
              manifest={manifest}
              installed={installed}
              builtinName={builtin?.builtin_name}
              config={current}
              configs={configs}
              plugins={plugins}
              packageInfo={packageInfo}
              runtimeEnabled={enabled}
              remove={
                current && (
                  <div>
                    <button type="button" className="danger" onClick={() => setDeleting(true)}>
                      {t('plugin.deleteConfig')}
                    </button>
                  </div>
                )
              }
            />
          )}
        </div>
      )}
      {deleting && current && <DeleteDialog config={current} close={() => setDeleting(false)} />}
      {dialog}
    </details>
  )
}

export default function Plugins() {
  const { t } = useI18n(),
    [install, setInstall] = useState(false)
  const { sync, dialog, action } = useSyncPlugins()
  const inventory = useQuery({ queryKey: ['admin', 'plugins'], queryFn: admin.plugins }),
    configs = useQuery({ queryKey: ['admin', 'plugin-configs'], queryFn: admin.pluginConfigs })
  for (const q of [inventory, configs])
    if (q.error) return <ErrorBox error={q.error} retry={q.refetch} />
  if (!inventory.data || !configs.data) return <Loading />
  const { runtime, items, builtin_items } = inventory.data,
    rows = pluginEntries(inventory.data)
  const activeConfigs = configs.data.items.filter((c) => c.library_id == null)
  const installedBuiltins = rows
    .filter(({ builtin, installed }) => builtin && installed?.version === builtin.manifest.version)
    .map((r) => r.manifest.name)
  return (
    <div className="plugin-console stack">
      <div className="plugin-head plugin-runtime">
        <details open={!runtime.enabled || !runtime.deno_available}>
          <summary>
            {t('plugin.runtime')}
            <small className={runtime.enabled && runtime.deno_available ? 'diff-add' : ''}>
              {t(
                !runtime.enabled
                  ? 'people.status.disabled'
                  : runtime.deno_available
                    ? 'plugin.enabled'
                    : 'plugin.unavailable',
              )}
            </small>
          </summary>
          <small>
            <span>{t(runtime.mode === 'local' ? 'plugin.local' : 'plugin.sidecar')}</span> ·{' '}
            {t(runtime.deno_available ? 'plugin.available' : 'plugin.unavailable')}
          </small>
        </details>
        <div className="actions">
          <button onClick={() => setInstall(true)}>
            <Plus size={15} className="inline-block" /> {t('plugin.installCustom')}
          </button>
          {!!builtin_items?.length && (
            <button
              disabled={action.isPending}
              onClick={() => sync(installedBuiltins, admin.syncBuiltinPlugins)}
            >
              {t('plugin.syncBuiltins')}
            </button>
          )}
        </div>
      </div>
      {!runtime.enabled && (
        <small>
          {t('plugin.enableHint')} <code>PLUGINS_ENABLED=true</code>
        </small>
      )}
      {action.error && <ErrorBox error={action.error} />}
      <div className="plugin-list">
        {!rows.length && <p>{t('plugin.noPackages')}</p>}
        {rows.map((entry) => (
          <PluginRow
            key={entry.manifest.id + '@' + entry.manifest.version}
            entry={entry}
            plugins={items}
            configs={activeConfigs}
            enabled={runtime.enabled && runtime.deno_available}
          />
        ))}
      </div>
      <RecentRuns configs={activeConfigs} enabled={runtime.enabled && runtime.deno_available} />
      {dialog}
      {install && <InstallDialog close={() => setInstall(false)} />}
    </div>
  )
}
