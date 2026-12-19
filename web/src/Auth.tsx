import { useState, type FormEvent } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import { safeNext } from './api/links'
import { ThemeSwitcher } from './theme'
import { LocaleSwitcher, useI18n } from './i18n'
import { Brand, ErrorBox, useRequiredFieldMessages } from './ui'

export default function Auth({ register = false }: { register?: boolean }) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(),
    nav = useNavigate(),
    loc = useLocation(),
    client = useQueryClient()
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy) return
    const form = new FormData(e.currentTarget),
      v = (k: string) => String(form.get(k) || '')
    setBusy(true)
    setError(null)
    try {
      if (register) {
        await api.register({
          token: v('token').trim(),
          login: v('login'),
          password: v('password'),
          name: v('name'),
        })
        nav('/login', { replace: true, state: { created: true } })
      } else {
        const u = await api.login({ login: v('login'), password: v('password') })
        client.clear()
        client.setQueryData(['me'], u)
        nav(safeNext(new URLSearchParams(loc.search).get('next')), { replace: true })
      }
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="auth">
      <div className="auth-card">
        <div className="actions justify-between">
          <Brand />
          <div className="actions">
            <ThemeSwitcher />
            <LocaleSwitcher />
          </div>
        </div>
        <div className="eyebrow mt-6">{t('auth.kicker')}</div>
        <h1>{t(register ? 'auth.registerTitle' : 'auth.loginTitle')}</h1>
        <p>{t(register ? 'auth.registerHint' : 'auth.loginHint')}</p>
        {loc.state?.created && <div className="notice">{t('auth.created')}</div>}
        <form onSubmit={submit} className="stack" {...fieldMessages}>
          {register && (
            <>
              <label>
                {t('auth.inviteCode')}
                <input
                  name="token"
                  required
                  autoComplete="off"
                  defaultValue={new URLSearchParams(loc.search).get('token') || ''}
                />
              </label>
              <label>
                {t('auth.displayName')}
                <input name="name" required autoComplete="nickname" />
              </label>
            </>
          )}
          <label>
            {t('auth.login')}
            <input name="login" required autoComplete="username" autoCapitalize="none" />
          </label>
          <label>
            {t('auth.password')}
            <input
              name="password"
              required
              type="password"
              autoComplete={register ? 'new-password' : 'current-password'}
            />
          </label>
          {error ? <ErrorBox error={error} /> : null}
          <button className="primary" disabled={busy} aria-busy={busy}>
            {t(register ? 'auth.register' : 'auth.signIn')}
          </button>
          {busy && <small role="status">{t('auth.busy')}</small>}
        </form>
        <div className="auth-foot">
          {t(register ? 'auth.haveAccount' : 'auth.haveInvite')}{' '}
          <Link className="text-link" to={register ? '/login' : '/register'}>
            {t(register ? 'auth.back' : 'auth.redeem')}
          </Link>
        </div>
      </div>
    </main>
  )
}
