import { useState } from 'react'
import { useMutation, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { PluginCapabilities } from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox } from '../ui'
import { accessLevel } from './pluginSchema'

// A dev sync can invalidate grants and disable configs; deleting a config cascades to runs.
export function refreshPlugins(client: QueryClient) {
  return Promise.all(
    [['admin', 'plugins'], ['admin', 'plugin-configs'], ['plugin-configs'], ['plugin-runs']].map(
      (queryKey) => client.invalidateQueries({ queryKey }),
    ),
  )
}
export function usePluginWrite<T = unknown>(done?: (result: T) => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (fn: () => Promise<T>) => fn(),
    onSuccess: async (result) => {
      await refreshPlugins(client)
      done?.(result)
    },
  })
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
          <div className="actions dialog-actions">
            <button type="button" className="ghost" onClick={close}>
              {t('common.cancel')}
            </button>
            <button className="primary">{t('plugin.install')}</button>
          </div>
        </fieldset>
      </form>
    </Dialog>
  )
}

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
export function Capabilities({ declared }: { declared: PluginCapabilities }) {
  const { t } = useI18n()
  const level = accessLevel(declared)
  return (
    <div className="plugin-capabilities">
      <small>
        {t('plugin.declaredAccess', {
          level: level.toUpperCase(),
          description: t(`plugin.access.${level}`),
        })}
      </small>
      {choices(declared).map(([group, values]) =>
        values?.length ? (
          <div key={group}>
            <small className="mono">{group}</small>
            <div className="pills">
              {values.map((value) => (
                <span className="badge" key={value}>
                  {value || t('gallery.general')}
                </span>
              ))}
            </div>
          </div>
        ) : null,
      )}
    </div>
  )
}
