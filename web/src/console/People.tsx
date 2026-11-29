import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import Rename from '../Rename'
import { admin } from '../api/client'
import type { Role } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { Form, RoleOptions, role, useActions, useDirectory, val } from './shared'

export default function People() {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const list = new Intl.ListFormat(locale)
  const { users, groups } = useDirectory(),
    { run, busy, feedback } = useActions(),
    [token, setToken] = useState(''),
    [copy, setCopy] = useState<'people.copy' | 'people.copied' | 'people.copyManually'>(
      'people.copy',
    )
  if (users.error || groups.error)
    return (
      <ErrorBox
        error={users.error || groups.error}
        retry={() => {
          void users.refetch()
          void groups.refetch()
        }}
      />
    )
  if (!users.data || !groups.data) return <Loading />
  const us = users.data.items,
    gs = groups.data.items
  return (
    <>
      {feedback}
      <fieldset disabled={busy} className="stack">
        <div className="console-grid">
          <Form
            title={t('people.newUser')}
            action={t('people.createUser')}
            submit={(d) =>
              run(() =>
                admin.createUser({
                  login: val(d, 'login'),
                  name: val(d, 'name'),
                  password: String(d.get('password')),
                  role: role(d),
                }),
              )
            }
          >
            <label>
              {t('auth.login')}
              <input name="login" required autoComplete="off" />
            </label>
            <label>
              {t('auth.displayName')}
              <input name="name" required />
            </label>
            <label>
              {t('auth.password')}
              <input type="password" name="password" autoComplete="new-password" required />
            </label>
            <label>
              {t('people.role')}
              <select name="role">
                <RoleOptions />
              </select>
            </label>
          </Form>
          <div className="stack">
            <Form
              title={t('people.invite')}
              action={t('people.invite7d')}
              submit={(d) =>
                run(async () => {
                  const i = await admin.invite({
                    role: val(d, 'role') as 'user' | 'manager',
                    expires_at: new Date(Date.now() + 7 * 864e5).toISOString(),
                    group_id: val(d, 'group') || undefined,
                    email_key: val(d, 'email') || undefined,
                  })
                  setToken(i.token)
                  setCopy('people.copy')
                })
              }
            >
              <label>
                {t('people.inviteRole')}
                <select name="role">
                  <RoleOptions invitation />
                </select>
              </label>
              <label>
                {t('people.restrictLogin')}
                <input name="email" />
              </label>
              <label>
                {t('people.joinGroup')}
                <select name="group">
                  <option value="">{t('people.unspecified')}</option>
                  {gs.map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.display_name}
                    </option>
                  ))}
                </select>
              </label>
            </Form>
            {token && (
              <div className="panel stack">
                <label>
                  {t('people.oneTimeCode')}
                  <input readOnly value={token} onFocus={(e) => e.target.select()} />
                </label>
                <button
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(token)
                      setCopy('people.copied')
                    } catch {
                      setCopy('people.copyManually')
                    }
                  }}
                >
                  {t(copy)}
                </button>
              </div>
            )}
          </div>
        </div>
        <section className="panel">
          <h2>{t('people.userDirectory')}</h2>
          <ul className="rows">
            {us.map((u) => (
              <li key={u.id}>
                <div>
                  <b>{u.name}</b>
                  <p>
                    {u.login} ·{' '}
                    {u.status === 'active' || u.status === 'disabled'
                      ? t(`people.status.${u.status}`)
                      : u.status}{' '}
                    ·{' '}
                    {list.format((u.groups || []).map((g) => g.display_name)) ||
                      t('people.noGroups')}
                  </p>
                </div>
                <div className="actions">
                  <Rename
                    value={u.name}
                    label="auth.displayName"
                    save={async (name) => {
                      await admin.updateUser(u.id, name)
                      await Promise.all([
                        client.invalidateQueries({ queryKey: ['admin'] }),
                        client.invalidateQueries({ queryKey: ['me'] }),
                      ])
                    }}
                  />
                  <select
                    aria-label={t('people.userRole', { login: u.login })}
                    value={u.role}
                    onChange={(e) => {
                      const r = e.target.value as Role
                      void run(() => admin.role(u.id, r))
                    }}
                  >
                    <RoleOptions />
                  </select>
                  <button
                    className="danger"
                    disabled={u.status !== 'active'}
                    onClick={() => {
                      if (window.confirm(t('people.disableConfirm', { login: u.login })))
                        void run(() => admin.disable(u.id))
                    }}
                  >
                    {t('people.disable')}
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </section>
        <div className="console-grid">
          <Form title={t('people.newGroup')} submit={(d) => run(() => admin.group(val(d, 'name')))}>
            <label>
              {t('people.groupName')}
              <input name="name" required />
            </label>
          </Form>
          <Form
            title={t('people.addMember')}
            action={t('people.joinGroup')}
            submit={(d) => run(() => admin.member(val(d, 'group'), val(d, 'user')))}
          >
            <label>
              {t('people.group')}
              <select name="group" required>
                {gs.map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.display_name}
                  </option>
                ))}
              </select>
            </label>
            <label>
              {t('people.user')}
              <select name="user" required>
                {us.map((u) => (
                  <option key={u.id} value={u.id}>
                    {u.login}
                  </option>
                ))}
              </select>
            </label>
          </Form>
        </div>
        <section className="panel">
          <h2>{t('people.groupDirectory')}</h2>
          <ul className="rows">
            {gs.map((g) => (
              <li key={g.id}>
                <b>{g.display_name}</b>
                <span>
                  {list.format(
                    (g.member_ids || []).map((id) => us.find((u) => u.id === id)?.login || id),
                  ) || t('people.noMembers')}
                </span>
                <Rename
                  value={g.display_name}
                  label="people.groupName"
                  save={async (name) => {
                    await admin.updateGroup(g.id, name)
                    await client.invalidateQueries({ queryKey: ['admin'] })
                  }}
                />
              </li>
            ))}
          </ul>
        </section>
      </fieldset>
    </>
  )
}
