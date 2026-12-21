import { useId, useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { AdminLibrary, InstalledPlugin, PluginConfig, PluginManifest } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { Capabilities, refreshPlugins } from './PluginForms'
import { SchemaEditor } from './SchemaEditor'
import { SecretFields, SecretPanel, takeSecrets } from './PluginSecrets'
import {
  allDeclaredGrants,
  configDefaults,
  objectJSON,
  preferredLogin,
  schemaProperties,
} from './pluginSchema'

interface Props {
  manifest: PluginManifest
  installed?: InstalledPlugin
  builtinName?: string
  config?: PluginConfig
  configs: PluginConfig[]
  plugins: InstalledPlugin[]
  scopes: Pick<AdminLibrary, 'id' | 'name'>[]
  packageInfo: ReactNode
  remove: ReactNode
  testLogin: ReactNode
  saved: (id: string) => void
  reportError: (error: unknown) => void
}
export function PluginSettings({
  manifest,
  installed,
  builtinName,
  config,
  configs,
  plugins,
  scopes,
  packageInfo,
  remove,
  testLogin,
  saved,
  reportError,
}: Props) {
  const { t } = useI18n(),
    client = useQueryClient(),
    formId = useId()
  const declared = manifest.capabilities,
    properties = schemaProperties(manifest.secretsSchema),
    defaults = allDeclaredGrants(declared),
    customGrants =
      config && JSON.stringify(allDeclaredGrants(config.grants)) !== JSON.stringify(defaults)
  const [library, setLibrary] = useState(
      config ? (config.library_id ?? '') : (scopes[0]?.id ?? ''),
    ),
    [text, setText] = useState(() =>
      JSON.stringify(config?.config ?? configDefaults(manifest.configSchema), null, 2),
    ),
    [raw, setRaw] = useState(false),
    [busy, setBusy] = useState(false),
    [enabled, setEnabled] = useState(config?.enabled ?? !!builtinName),
    [autoRun, setAutoRun] = useState(config?.hook_events?.includes('archive.imported') ?? false),
    [chosenLogin, chooseLogin] = useState<string | undefined>(
      config ? (config.login_config_id ?? '') : undefined,
    )
  const canLink =
    !manifest.types.includes('login') && (manifest.loginFrom || !!manifest.secretBindings?.length)
  const providers = canLink
    ? plugins.filter(
        (p) =>
          p.manifest.types.includes('login') &&
          (!manifest.loginFrom || manifest.loginFrom === p.plugin_key),
      )
    : []
  const compatible = configs.filter(
    (c) =>
      providers.some((p) => p.id === c.plugin_id) &&
      (c.library_id === null || c.library_id === library),
  )
  const loginId = chosenLogin ?? (manifest.loginFrom ? preferredLogin(compatible, library) : '')
  const linked = compatible.find((c) => c.id === loginId)
  const secrets = useQuery({
    queryKey: ['plugin-secrets', config?.id],
    enabled: !!config,
    queryFn: () => admin.pluginSecrets(config!.id),
  })
  let valid = true
  try {
    objectJSON(text)
  } catch {
    valid = false
  }

  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    setBusy(true)
    reportError(null)
    let written: PluginConfig | undefined,
      didInstall = false
    try {
      const form = e.currentTarget,
        secrets = takeSecrets(form, properties)
      const data = new FormData(form)
      const hooks: PluginConfig['hook_events'] =
        config?.hook_events?.filter((event) => event !== 'archive.imported') ?? []
      if (autoRun) hooks.push('archive.imported')
      const fields = {
        name: String(data.get('name') ?? '').trim(),
        config: objectJSON(text),
        grants: customGrants && !data.has('resetGrants') ? config.grants : defaults,
        hook_events: hooks,
        enabled,
        ...(!manifest.types.includes('login') && { login_config_id: linked?.id ?? null }),
      }
      if (!fields.name) throw 'common.requiredField'
      if (config)
        written = await admin.updatePluginConfig(config.id, {
          ...fields,
          row_version: config.row_version,
        })
      else {
        const pkg = installed ?? (await admin.installPlugin({ builtin_name: builtinName! }))
        didInstall = !installed
        written = await admin.createPluginConfig({
          ...fields,
          plugin_id: pkg.id,
          library_id: library || null,
        })
      }
      for (const [name, value] of secrets) await admin.putPluginSecret(written.id, name, value)
    } catch (err) {
      reportError(err)
    } finally {
      // A secret write can fail after creation. Keep the new config selected so retry updates it.
      if (written) {
        saved(written.id)
        await client.invalidateQueries({ queryKey: ['plugin-secrets', written.id] })
      }
      if (written || didInstall) await refreshPlugins(client)
      setBusy(false)
    }
  }
  return (
    <fieldset className="plugin-form stack" disabled={busy}>
      <form className="stack" id={formId} aria-label={t('plugin.configuration')} onSubmit={save}>
        {!config && (
          <label>
            {t('plugin.scope')}
            <select
              value={library}
              onChange={(e) => {
                setLibrary(e.target.value)
                chooseLogin(undefined)
              }}
            >
              {scopes.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </label>
        )}
        {Object.entries(properties).map(([name, property]) => (
          <SecretFields
            key={name}
            name={name}
            property={property}
            id={config?.id}
            meta={secrets.data?.items.find((s) => s.secret_name === name)}
          />
        ))}
        {!raw && <SchemaEditor schema={manifest.configSchema} text={text} change={setText} />}
        {linked ? (
          <small>
            {t('plugin.linkedLogin', { name: linked.name })}
            {!linked.enabled && (
              <span className="diff-remove"> · {t('errors.login_unavailable')}</span>
            )}
          </small>
        ) : (
          manifest.loginFrom &&
          !compatible.some((c) => c.enabled) && (
            <small>
              {t('plugin.loginMissing', {
                name: providers[0]?.manifest.name ?? manifest.loginFrom,
              })}
            </small>
          )
        )}
        {customGrants && (
          <label className="check">
            <input type="checkbox" name="resetGrants" />
            {t('plugin.resetGrants')}
          </label>
        )}
        {autoRun && !enabled && <small>{t('plugin.autoPaused')}</small>}
        <div className="actions plugin-primary-actions">
          <label className="check">
            <input
              name="enabled"
              type="checkbox"
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            {t('categories.enabled')}
          </label>
          {!manifest.types.includes('login') && (
            <label className="check">
              <input
                type="checkbox"
                name="autoRun"
                checked={autoRun}
                onChange={(e) => {
                  setAutoRun(e.target.checked)
                  if (e.target.checked) setEnabled(true)
                }}
              />
              {t('plugin.autoRun')}
            </label>
          )}
          <button className="primary" disabled={!valid} aria-busy={busy}>
            {t('common.save')}
          </button>
          {testLogin}
          {busy && <small role="status">{t('reader.saving')}</small>}
        </div>
      </form>
      {secrets.error && <ErrorBox error={secrets.error} retry={secrets.refetch} />}
      <details className="plugin-subpanel">
        <summary>{t('plugin.advanced')}</summary>
        <div className="stack">
          {packageInfo}
          <div className="plugin-config-head">
            <label>
              {t('common.name')}
              <input
                form={formId}
                name="name"
                required
                maxLength={200}
                defaultValue={config?.name ?? manifest.name}
              />
            </label>
          </div>
          {canLink && (
            <label>
              {t('plugin.loginConfig')}
              <select value={linked?.id ?? ''} onChange={(e) => chooseLogin(e.target.value)}>
                <option value="">{t('plugin.ownSecrets')}</option>
                {compatible.map((c) => (
                  <option key={c.id} value={c.id} disabled={!c.enabled}>
                    {c.name}
                    {!c.enabled && ` · ${t('people.status.disabled')}`}
                  </option>
                ))}
              </select>
            </label>
          )}
          <Capabilities declared={declared} />
          <label className="check">
            <input
              type="checkbox"
              checked={raw}
              disabled={!valid}
              onChange={(e) => setRaw(e.target.checked)}
            />
            {t('plugin.rawJson')}
          </label>
          {raw && (
            <label>
              {t('plugin.configJson')}
              <textarea
                className="mono"
                rows={6}
                spellCheck={false}
                aria-invalid={!valid}
                value={text}
                onChange={(e) => setText(e.target.value)}
              />
              {!valid && <small role="alert">{t('plugin.invalidJson')}</small>}
            </label>
          )}
          {config && secrets.data && (
            <SecretPanel
              id={config.id}
              declared={properties}
              bindings={(manifest.secretBindings ?? []).map((b) => b.secret)}
              items={secrets.data.items}
            />
          )}
          {remove}
        </div>
      </details>
    </fieldset>
  )
}
