import { useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { AdminGroup, AdminUser, Subject, Role } from '../api/types'
import { useI18n, type MessageKey, type Translate } from '../i18n'
import { ErrorBox, useRequiredFieldMessages } from '../ui'

export function useDirectory() {
  const users = useQuery({ queryKey: ['admin', 'users'], queryFn: admin.users }),
    groups = useQuery({ queryKey: ['admin', 'groups'], queryFn: admin.groups })
  return { users, groups }
}
export function useLibraries() {
  return useQuery({ queryKey: ['admin', 'libraries'], queryFn: admin.libraries })
}
export function useActions() {
  const { t } = useI18n()
  const client = useQueryClient(),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(),
    [message, setMessage] = useState<MessageKey>()
  async function run(fn: () => Promise<unknown>, done: MessageKey = 'console.saved') {
    if (busy) return false
    setBusy(true)
    setError(null)
    setMessage(undefined)
    try {
      await fn()
      await Promise.all(
        [['admin'], ['libraries'], ['me']].map((queryKey) =>
          client.invalidateQueries({ queryKey }),
        ),
      )
      setMessage(done)
      return true
    } catch (e) {
      setError(e)
      return false
    } finally {
      setBusy(false)
    }
  }
  return {
    run,
    busy,
    feedback: (
      <div aria-live="polite">
        {busy ? (
          <div className="notice">{t('console.busy')}</div>
        ) : error ? (
          <ErrorBox error={error} />
        ) : message ? (
          <div className="notice">{t(message)}</div>
        ) : null}
      </div>
    ),
  }
}
export type Run = ReturnType<typeof useActions>['run']
export const val = (d: FormData, key: string) => String(d.get(key) ?? '').trim()
export function Form({
  title,
  children,
  submit,
  action,
}: {
  title: string
  children: ReactNode
  submit: (d: FormData) => Promise<boolean>
  action?: string
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  async function send(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = e.currentTarget
    if (await submit(new FormData(form))) form.reset()
  }
  return (
    <form {...fieldMessages} className="panel stack" onSubmit={send}>
      <h3>{title}</h3>
      {children}
      <button className="primary">{action ?? t('common.save')}</button>
    </form>
  )
}
export function RoleOptions({ invitation = false }: { invitation?: boolean }) {
  const { t } = useI18n()
  return (
    <>
      <option value="user">{t('shell.role.user')}</option>
      <option value="manager">{t('shell.role.manager')}</option>
      {!invitation && <option value="admin">{t('shell.role.admin')}</option>}
    </>
  )
}
export const role = (d: FormData) => val(d, 'role') as Role
export function SubjectSelect({ users, groups }: { users: AdminUser[]; groups: AdminGroup[] }) {
  const { t } = useI18n()
  return (
    <label>
      {t('console.subject')}
      <select required name="subject" defaultValue="">
        <option value="" disabled>
          {t('console.selectSubject')}
        </option>
        <optgroup label={t('console.users')}>
          {users.map((u) => (
            <option key={u.id} value={'u:' + u.id}>
              {u.name} · {u.login}
            </option>
          ))}
        </optgroup>
        <optgroup label={t('console.groups')}>
          {groups.map((g) => (
            <option key={g.id} value={'g:' + g.id}>
              {g.display_name}
            </option>
          ))}
        </optgroup>
      </select>
    </label>
  )
}
export function subject(d: FormData): Subject {
  const [t, id] = val(d, 'subject').split(':')
  return t === 'u' ? { user_id: id } : { group_id: id }
}
export function who(s: Subject, users: AdminUser[], groups: AdminGroup[], t: Translate) {
  return typeof s.user_id === 'string'
    ? t('console.whoUser', { name: users.find((u) => u.id === s.user_id)?.login ?? s.user_id })
    : t('console.whoGroup', {
        name: groups.find((g) => g.id === s.group_id)?.display_name ?? s.group_id,
      })
}
