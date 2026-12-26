import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { InstalledPlugin, PluginConfig, PluginManifest } from '../api/types'
import { useI18n } from '../i18n'
import { PluginLogs } from '../plugins/RunPlugin'
import { ErrorBox, Loading } from '../ui'
import { Capabilities, refreshPlugins } from './PluginForms'
import { SecretFields, SecretPanel, SecretStatus, takeSecrets } from './PluginSecrets'
import { SchemaEditor } from './SchemaEditor'
import {
  allDeclaredGrants,
  configDefaults,
  objectJSON,
  loginProviders,
  schemaProperties,
} from './pluginSchema'

interface Props {
  manifest: PluginManifest
  installed?: InstalledPlugin
  builtinName?: string
  config?: PluginConfig
  configs: PluginConfig[]
  plugins: InstalledPlugin[]
  packageInfo: ReactNode
  remove: ReactNode
  runtimeEnabled: boolean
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

type SaveIssue = { error: unknown; partial: boolean }

// Keep the result across the first installation and configuration refetch.
export function PluginSettings(props: Props) {
  const [issue, report] = useState<SaveIssue>()
  const root = useRef<HTMLDivElement>(null)
  function restoreFocus() {
    requestAnimationFrame(() => {
      if (document.activeElement === document.body) {
        root.current
          ?.querySelector<HTMLButtonElement>(
            '.plugin-primary-actions button, .plugin-login-actions button:enabled',
          )
          ?.focus({ preventScroll: true })
      }
    })
  }
  return (
    <div ref={root}>
      <Editor
        key={[
          props.installed?.package_sha256,
          props.config?.id,
          props.config?.row_version,
          props.config?.login_config_id,
        ].join(':')}
        {...props}
        issue={issue}
        report={report}
        restoreFocus={restoreFocus}
      />
    </div>
  )
}

function Editor({
  manifest,
  installed,
  builtinName,
  config,
  configs,
  plugins,
  packageInfo,
  remove,
  runtimeEnabled,
  issue,
  report,
  restoreFocus,
}: Props & { issue?: SaveIssue; report: (issue?: SaveIssue) => void; restoreFocus: () => void }) {
  const { t } = useI18n(),
    client = useQueryClient(),
    formId = useId()
  const declared = manifest.capabilities,
    properties = schemaProperties(manifest.secretsSchema),
    defaults = allDeclaredGrants(declared),
    customGrants =
      config && JSON.stringify(allDeclaredGrants(config.grants)) !== JSON.stringify(defaults)
  const [text, setText] = useState(() =>
      JSON.stringify(config?.config ?? configDefaults(manifest.configSchema), null, 2),
    ),
    [raw, setRaw] = useState(false),
    [busy, setBusy] = useState(false),
    [enabled, setEnabled] = useState(config?.enabled ?? !!builtinName),
    [autoRun, setAutoRun] = useState(config?.hook_events?.includes('archive.imported') ?? false),
    [loginId, chooseLogin] = useState(config?.login_config_id ?? ''),
    // A failed credential write can follow a successful, version-changing PATCH.
    [replacing, replace] = useState(issue?.partial ?? false),
    [changed, change] = useState(false),
    [editingSecret, setEditingSecret] = useState(false)
  const advanced = useRef<HTMLDetailsElement>(null)
  const jsonInput = useRef<HTMLTextAreaElement>(null)
  const login = manifest.types.includes('login')
  const compatible = loginProviders(manifest, plugins, configs)
  const linked = compatible.find((c) => c.id === loginId)
  const missingLink = !!loginId && !linked
  const provider = compatible.length === 1 && !missingLink ? compatible[0] : undefined
  const loginName = (key: string, name: string) =>
    key === 'org.nitold.eh-login' ? t('plugin.ehLogin') : name
  const secrets = useQuery({
    queryKey: ['plugin-secrets', config?.id],
    enabled: !!config,
    queryFn: () => admin.pluginSecrets(config!.id),
  })
  const entries = Object.entries(properties)
  const singleLogin = login && entries.length === 1
  const credential = singleLogin
    ? secrets.data?.items.find((s) => s.secret_name === entries[0][0])
    : undefined
  const savedLogin = credential && !credential.revoked_at
  const compact = savedLogin && !replacing
  const dirty = changed || editingSecret
  const loading = singleLogin && !!config && secrets.isPending
  const saveError = useRef<HTMLDivElement>(null)
  // On first save this editor may still be waiting for the new config's secret metadata.
  useEffect(() => {
    if (!issue || busy || loading) return
    saveError.current?.focus({ preventScroll: true })
    saveError.current?.scrollIntoView({ block: 'nearest' })
  }, [issue, busy, loading])
  if (loading) return <Loading />
  let valid = true
  try {
    objectJSON(text)
  } catch {
    valid = false
  }

  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!valid) {
      if (advanced.current) advanced.current.open = true
      jsonInput.current?.focus()
      return
    }
    setBusy(true)
    report()
    let written: PluginConfig | undefined,
      didInstall = false
    try {
      const form = e.currentTarget,
        secrets = takeSecrets(form, properties)
      const hooks: PluginConfig['hook_events'] =
        config?.hook_events?.filter((event) => event !== 'archive.imported') ?? []
      if (autoRun && !login) hooks.push('archive.imported')
      const fields = {
        config: objectJSON(text),
        grants: customGrants && !new FormData(form).has('resetGrants') ? config.grants : defaults,
        hook_events: hooks,
        enabled,
        ...(!login && { login_config_id: loginId || null }),
      }
      if (config)
        written = await admin.updatePluginConfig(config.id, {
          ...fields,
          row_version: config.row_version,
        })
      else {
        const pkg = installed ?? (await admin.installPlugin({ builtin_name: builtinName! }))
        didInstall = !installed
        written = await admin.createPluginConfig({ ...fields, plugin_id: pkg.id })
      }
      for (const [name, value] of secrets) await admin.putPluginSecret(written.id, name, value)
    } catch (error) {
      report({ error, partial: !!written })
    } finally {
      if (written) await client.invalidateQueries({ queryKey: ['plugin-secrets', written.id] })
      if (written || didInstall) await refreshPlugins(client)
      setBusy(false)
      restoreFocus()
    }
  }

  const toggle = (
    <label className="check">
      <input
        name="enabled"
        type="checkbox"
        checked={enabled}
        onChange={(e) => setEnabled(e.target.checked)}
      />
      {t('plugin.enablePlugin')}
    </label>
  )
  const fields = !raw && (
    <SchemaEditor
      pluginKey={manifest.id}
      schema={manifest.configSchema}
      text={text}
      change={setText}
    />
  )
  const test = login && config && !dirty && !replacing && (
    <LoginTest key={credential?.row_version} id={config.id} enabled={runtimeEnabled && enabled} />
  )

  return (
    <fieldset className="plugin-form stack" disabled={busy}>
      <form
        className="stack"
        id={formId}
        aria-label={t('plugin.configuration')}
        onSubmit={save}
        onChange={(event) => {
          if ((event.target as HTMLElement).closest('[role="group"]')) setEditingSecret(true)
          else change(true)
        }}
      >
        {compact && (
          <div className="plugin-head plugin-login-actions">
            {!config?.enabled && toggle}
            <small>{t('plugin.credentialSaved')}</small>
            <div className="actions">
              {test}
              <button type="button" onClick={() => replace(true)}>
                {t('plugin.replaceCredential')}
              </button>
            </div>
          </div>
        )}
        {!compact && (
          <div className="actions plugin-primary-controls">
            {toggle}
            {provider ? (
              <label className="check">
                <input
                  type="checkbox"
                  checked={!!linked}
                  disabled={!provider.enabled && !linked}
                  onChange={(e) => chooseLogin(e.target.checked ? provider.id : '')}
                />
                {t('plugin.useLogin', { name: loginName(provider.key, provider.name) })}
              </label>
            ) : (
              (missingLink || compatible.length > 1) && (
                <label>
                  {t('plugin.loginConfig')}
                  <select value={loginId} onChange={(e) => chooseLogin(e.target.value)}>
                    <option value="">{t('plugin.ownSecrets')}</option>
                    {missingLink && (
                      <option disabled value={loginId}>
                        {t('plugin.missingLink')}
                      </option>
                    )}
                    {compatible.map((c) => (
                      <option key={c.id} value={c.id} disabled={!c.enabled}>
                        {c.name} · v{c.version}
                      </option>
                    ))}
                  </select>
                </label>
              )
            )}
            {!singleLogin && test}
          </div>
        )}
        {loginId && !linked?.enabled ? (
          <small role="alert">{t('errors.login_unavailable')}</small>
        ) : (
          manifest.loginFrom &&
          !compatible.some((c) => c.enabled) && (
            <small>
              {t('plugin.loginMissing', {
                name: loginName(
                  manifest.loginFrom,
                  plugins.find((p) => p.plugin_key === manifest.loginFrom)?.manifest.name ??
                    manifest.loginFrom,
                ),
              })}
            </small>
          )
        )}
        {!login && (
          <div>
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
            <small>{t(autoRun && !enabled ? 'plugin.autoPaused' : 'plugin.autoHint')}</small>
          </div>
        )}
        {customGrants && (
          <label className="check">
            <input type="checkbox" name="resetGrants" />
            {t('plugin.resetGrants')}
          </label>
        )}
        {!compact &&
          (!config || !secrets.isPending) &&
          entries.map(([name, property]) => (
            <SecretFields
              key={name}
              name={name}
              property={property}
              id={config?.id}
              meta={
                singleLogin ? undefined : secrets.data?.items.find((s) => s.secret_name === name)
              }
            />
          ))}
        {replacing && savedLogin && (
          <div>
            <button
              type="button"
              onClick={() => {
                replace(false)
                setEditingSecret(false)
                report()
                restoreFocus()
              }}
            >
              {t('common.cancel')}
            </button>
          </div>
        )}
        {!singleLogin && fields}
      </form>
      {secrets.error && <ErrorBox error={secrets.error} retry={secrets.refetch} />}
      <details ref={advanced} className="plugin-subpanel">
        <summary>
          <span>{t('plugin.advanced')}</span>
          <small className={!valid ? 'diff-remove' : ''}>
            {t(
              !valid
                ? 'plugin.invalidJson'
                : singleLogin && savedLogin
                  ? 'plugin.loginDetails'
                  : 'plugin.advancedDetails',
            )}
          </small>
        </summary>
        <div className="stack">
          {singleLogin && (
            <div className="stack" onChange={() => change(true)}>
              {compact && config?.enabled && toggle}
              {fields}
              {config && credential && <SecretStatus id={config.id} meta={credential} />}
            </div>
          )}
          {packageInfo}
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
                ref={jsonInput}
                className="mono"
                rows={6}
                spellCheck={false}
                aria-invalid={!valid}
                value={text}
                onChange={(e) => {
                  change(true)
                  setText(e.target.value)
                }}
              />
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
      {!valid && (
        <small className="diff-remove" role="alert">
          {t('plugin.invalidJson')}
        </small>
      )}
      {issue && (
        <div ref={saveError} className="plugin-save-error" tabIndex={-1}>
          {issue.partial && <p>{t('plugin.partialSave')}</p>}
          <ErrorBox error={issue.error} />
        </div>
      )}
      {(!compact || changed || busy || issue) && (
        <div className="actions plugin-primary-actions">
          <small role="status">
            {busy
              ? t('reader.saving')
              : dirty
                ? t('plugin.unsaved')
                : config && !issue
                  ? t('plugin.saved')
                  : null}
          </small>
          <button form={formId} className="primary" aria-busy={busy}>
            {t('common.save')}
          </button>
        </div>
      )}
    </fieldset>
  )
}
