import type { ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { SystemStatus } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  )
}
function Pills({ values }: { values: string[] }) {
  return values.length ? (
    <div className="pills">
      {values.map((v) => (
        <span key={v} className="pill">
          {v}
        </span>
      ))}
    </div>
  ) : (
    <>—</>
  )
}

export default function System() {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const key = ['admin', 'system']
  const system = useQuery({ queryKey: key, queryFn: admin.system })
  const reload = useMutation({
    mutationFn: admin.reloadTLS,
    onSuccess: ({ tls }) =>
      client.setQueryData<SystemStatus>(key, (prev) => prev && { ...prev, tls }),
    // Get the diagnostic and last-known-good dates even when the rotation failed.
    onError: () => client.invalidateQueries({ queryKey: key }),
  })
  const data = system.data
  if (!data)
    return system.error ? <ErrorBox error={system.error} retry={system.refetch} /> : <Loading />
  const tls = data.tls
  const date = (value: string) => (
    <time dateTime={value}>{new Date(value).toLocaleString(locale)}</time>
  )
  return (
    <div className="console-grid">
      <section className="panel stack">
        <div className="section-line">
          <h2>{t('system.certificate')}</h2>
          <span className={'badge ' + (tls.enabled ? 'system-ok' : 'system-warn')}>
            {t(tls.enabled ? 'categories.enabled' : 'system.disabled')}
          </span>
        </div>
        {tls.enabled ? (
          <>
            <dl className="system-fields">
              <Field label={t('system.certPath')}>
                <code>{tls.cert_file}</code>
              </Field>
              <Field label={t('system.keyPath')}>
                <code>{tls.key_file}</code>
              </Field>
              <Field label={t('system.subject')}>{tls.subject || '—'}</Field>
              <Field label={t('system.issuer')}>{tls.issuer || '—'}</Field>
              <Field label="DNS">
                <Pills values={tls.dns_names} />
              </Field>
              <Field label="IP">
                <Pills values={tls.ip_addresses} />
              </Field>
              <Field label={t('system.validFrom')}>{date(tls.not_before)}</Field>
              <Field label={t('system.expires')}>
                <span
                  className={
                    Date.parse(tls.not_after) <= Date.now() + 30 * 86400000
                      ? 'system-warn'
                      : undefined
                  }
                >
                  {date(tls.not_after)}
                </span>
              </Field>
              <Field label={t('system.loaded')}>{date(tls.loaded_at)}</Field>
            </dl>
            {tls.last_error && (
              <p className="system-warn" role="alert">
                <strong>{t('system.lastError')}: </strong>
                {tls.last_error}
              </p>
            )}
            {reload.error && <ErrorBox error={reload.error} />}
            <button className="primary" disabled={reload.isPending} onClick={() => reload.mutate()}>
              {t('system.reload')}
            </button>
          </>
        ) : (
          <p>{t('system.guidance')}</p>
        )}
      </section>
      <section className="panel stack">
        <h2>{t('system.network')}</h2>
        <dl className="system-fields">
          <Field label="HTTP_ADDR">
            <code>{data.http_addr}</code>
          </Field>
          <Field label="PUBLIC_BASE_URL">
            <code>{data.public_base_url || '—'}</code>
          </Field>
          <Field label="ALLOWED_ORIGINS">
            <Pills values={data.allowed_origins} />
          </Field>
          <Field label="COOKIE_SECURE">
            <span className={'badge ' + (data.cookie_secure ? 'system-ok' : 'system-warn')}>
              {String(data.cookie_secure)}
            </span>
          </Field>
        </dl>
      </section>
    </div>
  )
}
