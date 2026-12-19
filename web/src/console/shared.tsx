import { createPortal } from 'react-dom'
import { createContext, useContext, useState, type FormEvent, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { AdminGroup, AdminUser, Subject, Role } from '../api/types'
import { useI18n, type MessageKey, type Translate } from '../i18n'
import { Dialog, ErrorBox, useRequiredFieldMessages } from '../ui'
import { X } from '../ui/Icons'

export function useDirectory() {
  const users = useQuery({ queryKey: ['admin', 'users'], queryFn: admin.users }),
    groups = useQuery({ queryKey: ['admin', 'groups'], queryFn: admin.groups })
  return { users, groups }
}
export function useLibraries(enabled = true) {
  return useQuery({ queryKey: ['admin', 'libraries'], queryFn: admin.libraries, enabled })
}
const ToastTarget = createContext<HTMLDivElement | null>(null)
export function ToastRegion({ children }: { children: ReactNode }) {
  const [region, setRegion] = useState<HTMLDivElement | null>(null)
  return (
    <ToastTarget.Provider value={region}>
      {children}
      <div className="console-toast" aria-live="polite" ref={setRegion} />
    </ToastTarget.Provider>
  )
}
export function Toast({ children }: { children: ReactNode }) {
  const region = useContext(ToastTarget)
  return region && createPortal(<div className="toast-item">{children}</div>, region)
}

// Resolve only after an explicit choice. Callers retain their normal mutation and form-reset path.
export function useConfirmation() {
  const { t } = useI18n()
  const [pending, setPending] = useState<{
    title: string
    detail: string
    resolve: (yes: boolean) => void
  }>()
  function confirm(title: string, detail: string) {
    return new Promise<boolean>((resolve) => setPending({ title, detail, resolve }))
  }
  function finish(yes: boolean) {
    pending?.resolve(yes)
    setPending(undefined)
  }
  const cancel = () => finish(false)
  return {
    confirm,
    cancel,
    dialog: pending && (
      <Dialog title={pending.title} close={cancel}>
        <p>{pending.detail}</p>
        <div className="actions dialog-actions">
          <button type="button" className="ghost" autoFocus onClick={cancel}>
            {t('common.cancel')}
          </button>
          <button type="button" className="danger" onClick={() => finish(true)}>
            {t('common.confirm')}
          </button>
        </div>
      </Dialog>
    ),
  }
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
    feedback: (busy || !!error || message) && (
      <Toast>
        {busy ? (
          <div className="notice">
            <span className="pulse" />
            {t('console.busy')}
          </div>
        ) : error ? (
          <ErrorBox error={error} />
        ) : message ? (
          <div className="notice">{t(message)}</div>
        ) : null}
        {!busy && (
          <button
            type="button"
            className="icon-btn"
            aria-label={t('common.close')}
            onClick={() => {
              setError(null)
              setMessage(undefined)
            }}
          >
            <X />
          </button>
        )}
      </Toast>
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
