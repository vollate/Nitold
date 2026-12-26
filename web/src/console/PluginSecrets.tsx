import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { PluginSecretMeta } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { cookieDraft, secretFieldSpec } from './pluginSchema'
import { useConfirmation } from './shared'

// Consume every password before validating any of them or starting a request.
// Inputs are uncontrolled. Only the current submit handler receives these values.
export function takeSecrets(form: HTMLFormElement, properties: Record<string, unknown>) {
  const groups = new Map<string, [string, string][]>()
  const values = new Map<string, string>()
  for (const input of form.querySelectorAll<HTMLInputElement>('input[data-secret]')) {
    const name = input.dataset.secret!,
      field = input.dataset.cookie,
      value = input.value
    input.value = ''
    if (field !== undefined) {
      const group = groups.get(name) ?? []
      group.push([field, value])
      groups.set(name, group)
    } else if (value) values.set(name, value)
  }
  for (const [name, fields] of groups) {
    const value = cookieDraft(fields, secretFieldSpec(properties[name]).requiredFields)
    if (value) values.set(name, value)
  }
  return values
}

export function SecretStatus({ id, meta }: { id: string; meta: PluginSecretMeta }) {
  const { t, locale } = useI18n(),
    client = useQueryClient()
  const { confirm, dialog } = useConfirmation()
  const revoke = useMutation({
    mutationFn: () => admin.deletePluginSecret(id, meta.secret_name),
    onSuccess: () => client.invalidateQueries({ queryKey: ['plugin-secrets', id] }),
  })
  return (
    <div className="actions">
      <span className="badge">
        {meta.revoked_at
          ? t('plugin.revoked', { date: new Date(meta.revoked_at).toLocaleString(locale) })
          : t('plugin.savedSecret', { version: meta.row_version })}
      </span>
      {!meta.revoked_at && (
        <button
          type="button"
          className="danger"
          disabled={revoke.isPending}
          onClick={async () => {
            if (
              await confirm(
                t('plugin.revoke'),
                t('plugin.confirmRevoke', { name: meta.secret_name }),
              )
            )
              revoke.mutate()
          }}
        >
          {t('plugin.revoke')}
        </button>
      )}
      {revoke.error && <ErrorBox error={revoke.error} />}
      {dialog}
    </div>
  )
}

export function SecretFields({
  name,
  property,
  id,
  meta,
}: {
  name: string
  property: unknown
  id?: string
  meta?: PluginSecretMeta
}) {
  const { t } = useI18n(),
    [raw, setRaw] = useState(false)
  const { cookieFields, description } = secretFieldSpec(property)
  return (
    <div className="stack" role="group" aria-label={name}>
      {cookieFields && !raw ? (
        <div className="plugin-schema-grid">
          {cookieFields.map((field) => (
            <label key={field}>
              {field}
              <input
                data-secret={name}
                data-cookie={field}
                type="password"
                autoComplete="new-password"
              />
            </label>
          ))}
        </div>
      ) : (
        <label>
          {name}
          <input
            type="password"
            autoComplete="new-password"
            data-secret={name}
            title={description}
          />
        </label>
      )}
      <div className="actions">
        {cookieFields && (
          <label className="check">
            <input type="checkbox" checked={raw} onChange={(e) => setRaw(e.target.checked)} />
            {t('plugin.rawCookie')}
          </label>
        )}
        {id && meta && <SecretStatus id={id} meta={meta} />}
      </div>
    </div>
  )
}

function ExtraSecret({ id, name, meta }: { id: string; name: string; meta?: PluginSecretMeta }) {
  const { t } = useI18n(),
    client = useQueryClient()
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>()
  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault()
        const input = e.currentTarget.elements.namedItem('value') as HTMLInputElement
        const value = input.value
        input.value = ''
        setBusy(true)
        setError(undefined)
        try {
          await admin.putPluginSecret(id, name, value)
          await client.invalidateQueries({ queryKey: ['plugin-secrets', id] })
        } catch (err) {
          setError(err)
        } finally {
          setBusy(false)
        }
      }}
    >
      <label>
        {name}
        <input type="password" autoComplete="new-password" required name="value" disabled={busy} />
      </label>
      <div className="actions">
        <button disabled={busy}>
          {t(meta && !meta.revoked_at ? 'plugin.rotate' : 'plugin.saveSecret')}
        </button>
        {meta && <SecretStatus id={id} meta={meta} />}
      </div>
      {error != null && <ErrorBox error={error} />}
    </form>
  )
}

export function SecretPanel({
  id,
  declared,
  bindings,
  items,
}: {
  id: string
  declared: Record<string, unknown>
  bindings: string[]
  items: PluginSecretMeta[]
}) {
  const { t } = useI18n(),
    [custom, setCustom] = useState<string[]>([])
  const names = [...new Set([...bindings, ...items.map((s) => s.secret_name), ...custom])].filter(
    (n) => !Object.hasOwn(declared, n),
  )
  return (
    <section className="stack" aria-label={t('plugin.secrets')}>
      <strong>{t('plugin.secrets')}</strong>
      {names.map((name) => (
        <ExtraSecret
          key={name}
          id={id}
          name={name}
          meta={items.find((s) => s.secret_name === name)}
        />
      ))}
      <form
        className="actions"
        onSubmit={(e) => {
          e.preventDefault()
          const name = String(new FormData(e.currentTarget).get('secretName') ?? '').trim()
          if (name && !Object.hasOwn(declared, name) && !names.includes(name))
            setCustom([...custom, name])
          e.currentTarget.reset()
        }}
      >
        <input
          name="secretName"
          aria-label={t('plugin.secretName')}
          placeholder={t('plugin.secretName')}
          maxLength={200}
          required
        />
        <button>{t('plugin.addSecret')}</button>
      </form>
    </section>
  )
}
