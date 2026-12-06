import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type {
  AdminLibrary,
  InstalledPlugin,
  PluginCapabilities,
  PluginConfig,
  PluginSecretMeta,
} from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'

// A dev sync can invalidate grants and disable configs; deleting a config cascades to runs.
export function usePluginWrite(done?: () => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: async () => {
      await Promise.all(
        [
          ['admin', 'plugins'],
          ['admin', 'plugin-configs'],
          ['plugin-configs'],
          ['plugin-runs'],
        ].map((queryKey) => client.invalidateQueries({ queryKey })),
      )
      done?.()
    },
  })
}

function objectJSON(text: string) {
  try {
    const obj = JSON.parse(text)
    if (obj && typeof obj === 'object' && !Array.isArray(obj)) return obj as Record<string, unknown>
  } catch {
    /* Keep parsing feedback localized. */
  }
  throw 'plugin.invalidJson'
}

function FormButtons({ action, close }: { action: string; close: () => void }) {
  const { t } = useI18n()
  return (
    <div className="actions">
      <button className="primary" type="submit">
        {action}
      </button>
      <button type="button" onClick={close}>
        {t('common.cancel')}
      </button>
    </div>
  )
}

function SourceField({
  name,
  value,
  change,
  max,
}: {
  name: string
  value: string
  change: (s: string) => void
  max: number
}) {
  const { t } = useI18n(),
    [error, setError] = useState(false)
  return (
    <div className="stack">
      <label>
        {t('plugin.file', { name })}
        <input
          type="file"
          accept={name.slice(name.lastIndexOf('.'))}
          onChange={async (e) => {
            const file = e.target.files?.[0]
            if (!file) return
            try {
              if (file.size > max) throw new Error()
              change(await file.text())
              setError(false)
            } catch {
              change('')
              setError(true)
            }
          }}
        />
      </label>
      {error && (
        <p className="alert" role="alert">
          {t('plugin.fileError')}
        </p>
      )}
      <label>
        {name}
        <textarea
          className="mono"
          spellCheck={false}
          required
          rows={4}
          value={value}
          onChange={(e) => {
            change(e.target.value)
            setError(false)
          }}
        />
      </label>
    </div>
  )
}
export function InstallDialog({ close }: { close: () => void }) {
  const { t } = useI18n(),
    [manifest, setManifest] = useState(''),
    [source, setSource] = useState('')
  const action = usePluginWrite(close)
  return (
    <Dialog title={t('plugin.install')} close={close} busy={action.isPending}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          action.mutate(async () => {
            if (!source.trim()) throw 'plugin.invalidPackage'
            try {
              await admin.installPlugin({ manifestText: manifest, entry_source: source })
            } catch (e) {
              if (e instanceof SyntaxError) throw 'plugin.invalidJson'
              throw e
            }
          })
        }}
      >
        <fieldset className="plugin-form stack" disabled={action.isPending}>
          <p>{t('plugin.installHint')}</p>
          <SourceField name="plugin.json" value={manifest} change={setManifest} max={65536} />
          <SourceField name="index.js" value={source} change={setSource} max={2 << 20} />
          {action.error && <ErrorBox error={action.error} />}
          <FormButtons action={t('plugin.install')} close={close} />
        </fieldset>
      </form>
    </Dialog>
  )
}

// Present only declared capabilities and construct the same strict, case-sensitive shape
// on submit. No domain, method, namespace or write permission is implicitly approved.
function choices(c: PluginCapabilities) {
  const labels = c['labels.write']
  return [
    ['http.domains', c.http?.domains],
    ['http.methods', c.http?.methods],
    ['archive.read', c['archive.read']],
    ['metadata.write', c['metadata.write']],
    [
      'labels.write',
      [labels?.add && 'add', labels?.remove && 'remove'].filter((s): s is string => !!s),
    ],
    ['labels.write.namespaces', labels?.namespaces],
  ] as const
}
export function Capabilities({
  declared,
  grants,
}: {
  declared: PluginCapabilities
  grants?: PluginCapabilities
}) {
  const { t } = useI18n()
  const selected = new Map<string, readonly string[] | undefined>(choices(grants ?? {}))
  return (
    <div className="plugin-capabilities">
      {choices(declared).map(([group, values]) =>
        values?.length ? (
          <div key={group}>
            <small className="mono">{group}</small>
            <div className="pills">
              {values.map((value) =>
                grants ? (
                  <label key={value} className="check">
                    <input
                      type="checkbox"
                      name={group}
                      value={value}
                      defaultChecked={selected.get(group)?.includes(value)}
                    />
                    {value || t('gallery.general')}
                  </label>
                ) : (
                  <span className="badge" key={value}>
                    {value || t('gallery.general')}
                  </span>
                ),
              )}
            </div>
          </div>
        ) : null,
      )}
    </div>
  )
}
function approved(c: PluginCapabilities, data: FormData): PluginCapabilities {
  function get<T extends string>(key: string, options: readonly T[] = []) {
    return options.filter((s) => data.getAll(key).includes(s))
  }
  const grants: PluginCapabilities = {}
  if (c.http)
    grants.http = {
      domains: get('http.domains', c.http.domains),
      methods: get('http.methods', c.http.methods),
    }
  if (c['archive.read']) grants['archive.read'] = get('archive.read', c['archive.read'])
  if (c['metadata.write']) grants['metadata.write'] = get('metadata.write', c['metadata.write'])
  if (c['labels.write'])
    grants['labels.write'] = {
      add: data.getAll('labels.write').includes('add'),
      remove: data.getAll('labels.write').includes('remove'),
      namespaces: get('labels.write.namespaces', c['labels.write'].namespaces),
    }
  return grants
}
export function ConfigDialog({
  config,
  plugins,
  libraries,
  close,
}: {
  config?: PluginConfig
  plugins: InstalledPlugin[]
  libraries: AdminLibrary[]
  close: () => void
}) {
  const { t } = useI18n(),
    [id, setId] = useState(config?.plugin_id ?? plugins[0]?.id)
  const action = usePluginWrite(close),
    plugin = plugins.find((p) => p.id === id)
  const title = t(config ? 'plugin.edit' : 'plugin.new')
  return (
    <Dialog title={title} close={close} busy={action.isPending}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (!plugin) return
          const data = new FormData(e.currentTarget)
          action.mutate(async () => {
            const fields = {
              name: String(data.get('name')).trim(),
              enabled: data.has('enabled'),
              config: objectJSON(String(data.get('config'))),
              grants: approved(plugin.manifest.capabilities, data),
            }
            if (!fields.name) throw 'common.requiredField'
            if (config)
              await admin.updatePluginConfig(config.id, {
                ...fields,
                row_version: config.row_version,
              })
            else
              await admin.createPluginConfig({
                ...fields,
                plugin_id: plugin.id,
                library_id: String(data.get('library') || '') || null,
              })
          })
        }}
      >
        <fieldset className="plugin-form stack" disabled={action.isPending}>
          <label>
            {t('plugin.target')}
            <select value={id} onChange={(e) => setId(e.target.value)} disabled={!!config}>
              {plugins.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.plugin_key}@{p.version}
                </option>
              ))}
            </select>
          </label>
          <label>
            {t('common.name')}
            <input name="name" required maxLength={200} defaultValue={config?.name} />
          </label>
          <label>
            {t('categories.library')}
            <select name="library" defaultValue={config?.library_id ?? ''} disabled={!!config}>
              <option value="">{t('categories.global')}</option>
              {libraries.map((l) => (
                <option key={l.id} value={l.id}>
                  {l.name}
                </option>
              ))}
            </select>
          </label>
          <label className="check">
            <input name="enabled" type="checkbox" defaultChecked={config?.enabled ?? false} />
            {t('categories.enabled')}
          </label>
          <label>
            {t('plugin.configJson')}
            <textarea
              key={id}
              className="mono"
              name="config"
              rows={4}
              required
              spellCheck={false}
              defaultValue={JSON.stringify(config?.config ?? {}, null, 2)}
            />
          </label>
          <strong>{t('plugin.grants')}</strong>
          {plugin && (
            <Capabilities
              key={id}
              declared={plugin.manifest.capabilities}
              grants={config?.grants ?? {}}
            />
          )}
          {action.error && <ErrorBox error={action.error} />}
          <FormButtons action={t('common.save')} close={close} />
        </fieldset>
      </form>
    </Dialog>
  )
}

function SecretRow({ id, name, meta }: { id: string; name: string; meta?: PluginSecretMeta }) {
  const { t, locale } = useI18n(),
    client = useQueryClient()
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(null)
  async function write(value?: string) {
    setBusy(true)
    setError(null)
    try {
      if (value === undefined) await admin.deletePluginSecret(id, name)
      else await admin.putPluginSecret(id, name, value)
      await client.invalidateQueries({ queryKey: ['plugin-secrets', id] })
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form
      className="plugin-item stack"
      onSubmit={(e) => {
        e.preventDefault()
        const input = e.currentTarget.elements.namedItem('value') as HTMLInputElement
        const value = input.value
        input.value = ''
        // Do not retain credentials in React state, query keys or mutation variables.
        void write(value)
      }}
    >
      <label>
        {name}
        <input type="password" autoComplete="new-password" name="value" required disabled={busy} />
      </label>
      {meta && (
        <small>
          v{meta.row_version} ·{' '}
          {t('plugin.rotated', { date: new Date(meta.rotated_at).toLocaleString(locale) })}
          {meta.revoked_at && (
            <>
              {' '}
              · {t('plugin.revoked', { date: new Date(meta.revoked_at).toLocaleString(locale) })}
            </>
          )}
        </small>
      )}
      <div className="actions">
        <button disabled={busy}>{t(meta ? 'plugin.rotate' : 'common.save')}</button>
        {meta && !meta.revoked_at && (
          <button type="button" disabled={busy} onClick={() => void write()}>
            {t('plugin.revoke')}
          </button>
        )}
      </div>
      {error != null && <ErrorBox error={error} />}
    </form>
  )
}
export function SecretsDialog({
  config,
  plugin,
  close,
}: {
  config: PluginConfig
  plugin: InstalledPlugin
  close: () => void
}) {
  const { t } = useI18n(),
    list = useQuery({
      queryKey: ['plugin-secrets', config.id],
      queryFn: () => admin.pluginSecrets(config.id),
    })
  const properties = plugin.manifest.secretsSchema.properties
  const names = new Set([
    ...Object.keys(properties && typeof properties === 'object' ? properties : {}),
    ...plugin.manifest.secretBindings.map((b) => b.secret),
    ...(list.data?.items ?? []).map((s) => s.secret_name),
  ])
  let rows: ReactNode
  if (list.error) rows = <ErrorBox error={list.error} retry={list.refetch} />
  else if (!list.data) rows = <Loading />
  else
    rows = names.size ? (
      [...names].map((name) => (
        <SecretRow
          key={name}
          id={config.id}
          name={name}
          meta={list.data.items.find((s) => s.secret_name === name)}
        />
      ))
    ) : (
      <p>{t('plugin.noSecrets')}</p>
    )
  return (
    <Dialog title={t('plugin.secrets')} close={close}>
      <div className="plugin-form stack">
        <strong>{config.name}</strong>
        <p>{t('plugin.secretHint')}</p>
        {rows}
        <div>
          <button onClick={close}>{t('common.close')}</button>
        </div>
      </div>
    </Dialog>
  )
}
