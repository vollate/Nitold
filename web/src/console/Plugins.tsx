import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { admin, api } from '../api/client'
import type { PluginConfig, PluginRun } from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'
import { PatchPreview, useRunDecision } from '../plugins/RunPlugin'
import {
  Capabilities,
  ConfigDialog,
  InstallDialog,
  SecretsDialog,
  usePluginWrite,
} from './PluginForms'
import { useLibraries } from './shared'

function EnabledBadge({ enabled }: { enabled: boolean }) {
  const { t } = useI18n()
  return (
    <span className={'badge ' + (enabled ? 'diff-add' : '')}>
      {t(enabled ? 'categories.enabled' : 'people.status.disabled')}
    </span>
  )
}
function RunCard({ run, name, enabled }: { run: PluginRun; name: string; enabled: boolean }) {
  const { t, locale } = useI18n(),
    decision = useRunDecision()
  return (
    <article className="plugin-item stack">
      <div className="plugin-head">
        <strong>{name}</strong>
        <div className="pills">
          <span className="badge">{t(`jobs.status.${run.status}`)}</span>
          {run.apply_status !== 'none' && (
            <span className="badge">{t(`plugin.${run.apply_status}`)}</span>
          )}
        </div>
      </div>
      <small>
        {new Date(run.started_at).toLocaleString(locale)} ·{' '}
        <Link className="text-link" to={'/archives/' + encodeURIComponent(run.archive_id)}>
          {run.archive_id} ↗
        </Link>
      </small>
      {run.patch_diff && <PatchPreview diff={run.patch_diff} />}
      {run.error_code && <ErrorBox error={{ code: run.error_code }} />}
      {run.apply_status === 'preview' && (
        <div className="actions">
          <button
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
    runs = useQuery({
      queryKey: ['plugin-runs'],
      queryFn: () => api.listPluginRuns({ limit: 30 }),
      refetchInterval: (q) =>
        q.state.data?.items?.some((r) => r.status === 'running') ? 5000 : false,
    })
  return (
    <section className="panel stack">
      <h2>{t('plugin.recent')}</h2>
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
    </section>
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
        <div className="actions">
          <button
            disabled={action.isPending}
            onClick={() => action.mutate(() => admin.deletePluginConfig(config.id))}
          >
            {t('common.delete')}
          </button>
          <button disabled={action.isPending} onClick={close}>
            {t('common.cancel')}
          </button>
        </div>
      </div>
    </Dialog>
  )
}
type Modal =
  { kind: 'install' | 'new' } | { kind: 'edit' | 'secrets' | 'delete'; config: PluginConfig }
export default function Plugins() {
  const { t } = useI18n(),
    [modal, setModal] = useState<Modal>(),
    close = () => setModal(undefined)
  const inventory = useQuery({ queryKey: ['admin', 'plugins'], queryFn: admin.plugins }),
    configs = useQuery({ queryKey: ['admin', 'plugin-configs'], queryFn: admin.pluginConfigs }),
    libs = useLibraries()
  const action = usePluginWrite()
  for (const q of [inventory, configs, libs])
    if (q.error) return <ErrorBox error={q.error} retry={q.refetch} />
  if (!inventory.data || !configs.data || !libs.data) return <Loading />
  const { items, dev_items, runtime } = inventory.data,
    libraries = libs.data.items
  const find = (id: string) => items.find((p) => p.id === id)
  return (
    <div className="plugin-console stack">
      <section className="panel stack">
        <div className="plugin-head">
          <h2>{t('plugin.runtime')}</h2>
          <EnabledBadge enabled={runtime.enabled} />
        </div>
        <div className="pills">
          <span className="badge">
            {t(runtime.mode === 'local' ? 'plugin.local' : 'plugin.sidecar')}
          </span>
          <span className="badge">
            {t(runtime.deno_available ? 'plugin.available' : 'plugin.unavailable')}
          </span>
          <span className="badge">
            {t(runtime.dev_dir_configured ? 'plugin.devOn' : 'plugin.devOff')}
          </span>
        </div>
        {!runtime.enabled && (
          <p>
            {t('plugin.enableHint')} <code>PLUGINS_ENABLED=true</code> · {t('plugin.optional')}{' '}
            <code>NITOLD_PLUGINS_DEV_DIR=sdk/plugin/examples</code>
          </p>
        )}
      </section>
      {action.error && <ErrorBox error={action.error} />}
      <section className="panel stack">
        <div className="plugin-head">
          <h2>{t('plugin.installed')}</h2>
          <button onClick={() => setModal({ kind: 'install' })}>+ {t('plugin.install')}</button>
        </div>
        {!items.length && <p>{t('plugin.noPackages')}</p>}
        <div className="plugin-grid">
          {items.map((p) => (
            <article className="plugin-item stack" key={p.id}>
              <div className="plugin-head">
                <h3>{p.display_name}</h3>
                <span className="badge">{p.version}</span>
              </div>
              <small className="mono">{p.plugin_key}</small>
              {p.manifest.description && <p>{p.manifest.description}</p>}
              <div className="pills">
                {p.manifest.types.map((type) => (
                  <span className="badge" key={type}>
                    {type}
                  </span>
                ))}
              </div>
              <Capabilities declared={p.manifest.capabilities} />
            </article>
          ))}
        </div>
        {dev_items.length > 0 && (
          <>
            <h3>{t('plugin.dev')}</h3>
            {dev_items.map((d) => (
              <div className="plugin-head plugin-item" key={d.dev_dir_name}>
                <div>
                  <strong>{d.manifest.name}</strong>{' '}
                  <span className="badge">{d.manifest.version}</span>
                  <div>
                    <small className="mono">{d.dev_dir_name}</small>
                  </div>
                </div>
                <button
                  disabled={action.isPending}
                  onClick={() =>
                    action.mutate(() => admin.installPlugin({ dev_dir_name: d.dev_dir_name }))
                  }
                >
                  {t('plugin.sync')}
                </button>
              </div>
            ))}
          </>
        )}
      </section>
      <section className="panel stack">
        <div className="plugin-head">
          <h2>{t('plugin.configurations')}</h2>
          <button disabled={!items.length} onClick={() => setModal({ kind: 'new' })}>
            + {t('plugin.new')}
          </button>
        </div>
        {!configs.data.items.length && <p>{t('plugin.noConfigs')}</p>}
        <div className="plugin-grid">
          {configs.data.items.map((c) => {
            const p = find(c.plugin_id)
            return (
              <article key={c.id} className="plugin-item stack">
                <div className="plugin-head">
                  <h3>{c.name}</h3>
                  <EnabledBadge enabled={c.enabled} />
                </div>
                <small className="mono">{p ? `${p.plugin_key}@${p.version}` : c.plugin_id}</small>
                <strong>
                  {c.library_id
                    ? (libraries.find((l) => l.id === c.library_id)?.name ?? c.library_id)
                    : t('categories.global')}
                </strong>
                <div className="actions">
                  <button
                    disabled={action.isPending}
                    onClick={() =>
                      action.mutate(() =>
                        admin.updatePluginConfig(c.id, {
                          row_version: c.row_version,
                          enabled: !c.enabled,
                        }),
                      )
                    }
                  >
                    {t(c.enabled ? 'plugin.disable' : 'plugin.enable')}
                  </button>
                  <button disabled={!p} onClick={() => setModal({ kind: 'edit', config: c })}>
                    {t('common.edit')}
                  </button>
                  <button disabled={!p} onClick={() => setModal({ kind: 'secrets', config: c })}>
                    {t('plugin.secrets')}
                  </button>
                  <button onClick={() => setModal({ kind: 'delete', config: c })}>
                    {t('common.delete')}
                  </button>
                </div>
              </article>
            )
          })}
        </div>
      </section>
      <RecentRuns configs={configs.data.items} enabled={runtime.enabled} />
      {modal?.kind === 'install' && <InstallDialog close={close} />}
      {(modal?.kind === 'new' || modal?.kind === 'edit') && (
        <ConfigDialog
          plugins={items}
          libraries={libraries}
          config={modal.kind === 'edit' ? modal.config : undefined}
          close={close}
        />
      )}
      {modal?.kind === 'secrets' && (
        <SecretsDialog config={modal.config} plugin={find(modal.config.plugin_id)!} close={close} />
      )}
      {modal?.kind === 'delete' && <DeleteDialog config={modal.config} close={close} />}
    </div>
  )
}
