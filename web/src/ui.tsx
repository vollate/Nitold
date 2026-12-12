import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { backdropClick } from './backdrop'
import { Link } from 'react-router-dom'
import { formatApiError, useI18n } from './i18n'
import { X } from './ui/Icons'

export function Dialog({
  title,
  close,
  busy,
  children,
}: {
  title: string
  close: () => void
  busy?: boolean
  children: ReactNode
}) {
  const { t } = useI18n()
  const heading = useId()
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = dialog.current!
    d.showModal()
    // Keep keyboard entry in the form rather than on the new header button.
    if (document.activeElement?.matches('.dialog-close'))
      d.querySelector<HTMLElement>(
        ':scope > form :is(input:not([type="hidden"]), select, textarea):enabled',
      )?.focus()
    return () => d.close()
  }, [])
  return (
    <dialog
      ref={dialog}
      className="form-dialog panel"
      aria-labelledby={heading}
      onClick={(e) => {
        if (!busy && backdropClick(e)) close()
      }}
      onCancel={(e) => {
        if (busy) e.preventDefault()
        else close()
      }}
    >
      <div className="dialog-header flex min-w-0 items-center justify-between gap-2 wrap-anywhere">
        <h2 id={heading}>{title}</h2>
        <button
          type="button"
          className="icon-btn dialog-close"
          title={t('common.close')}
          aria-label={t('common.close')}
          disabled={busy}
          onClick={close}
        >
          <X />
        </button>
      </div>
      {children}
    </dialog>
  )
}
export function Brand() {
  const { t } = useI18n()
  return (
    <Link className="brand" to="/" aria-label={t('shell.home')}>
      <span className="brand-mark" aria-hidden>
        N
      </span>{' '}
      Nitold
    </Link>
  )
}
export function ErrorBox({ error, retry }: { error: unknown; retry?: () => void }) {
  const { t } = useI18n()
  return (
    <div className="alert" role="alert">
      {formatApiError(error, t)} {retry && <button onClick={retry}>{t('common.retry')}</button>}
    </div>
  )
}
export function Loading({ children }: { children?: ReactNode }) {
  const { t } = useI18n()
  return (
    <div className="notice" role="status">
      <span className="pulse" />
      {children ?? t('common.loading')}
    </div>
  )
}
// Keep native constraint validation and focus behavior while using the selected UI language.
export function useRequiredFieldMessages() {
  const { t } = useI18n()
  return {
    onInvalidCapture({ target }: FormEvent<HTMLFormElement>) {
      if (
        (target instanceof HTMLInputElement || target instanceof HTMLSelectElement) &&
        target.validity.valueMissing
      )
        target.setCustomValidity(t('common.requiredField'))
    },
    onInput({ target }: FormEvent<HTMLFormElement>) {
      if (target instanceof HTMLInputElement || target instanceof HTMLSelectElement)
        target.setCustomValidity('')
    },
  }
}
export function Heading({
  kicker,
  title,
  children,
}: {
  kicker: string
  title: string
  children?: ReactNode
}) {
  return (
    <div className="heading">
      <div className="eyebrow">{kicker}</div>
      <h1>{title}</h1>
      {children && <p>{children}</p>}
    </div>
  )
}
export function useDebounce<T>(value: T, delay: number) {
  const [v, set] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => set(value), delay)
    return () => clearTimeout(t)
  }, [value, delay])
  return v
}
