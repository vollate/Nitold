import { useEffect, useRef, useState } from 'react'
import { api } from './api/client'
import type { Label } from './api/types'
import { useI18n } from './i18n'
import { ErrorBox } from './ui'

export function labelTerm(l: Label) {
  if (l.normalized_key === ':untag') return 'untag'
  const [ns, ...parts] = l.normalized_key.split(':'),
    name = parts.join(':')
  return ns + ':' + (/[\s()"\\]/.test(name) ? JSON.stringify(name) : name)
}

type Result = {
  prefix: string
  libraryId?: string
  items: (Label & { archive_count: number })[]
  error?: unknown
}
export default function LabelSearch({
  q,
  libraryId,
  update,
}: {
  q: string
  libraryId?: string
  update: (text: string, replace?: boolean) => void
}) {
  const { t } = useI18n()
  const input = useRef<HTMLInputElement>(null),
    [caret, setCaret] = useState(q.length),
    [open, setOpen] = useState(false),
    [selected, setSelected] = useState(-1),
    [result, setResult] = useState<Result>()
  const before = q.slice(0, caret),
    token = before.match(/[^\s()]*$/)?.[0] ?? '',
    prefix = token.replace(/^-/, '')
  useEffect(() => {
    setResult(undefined)
    setSelected(-1)
    if (!open) return
    const controller = new AbortController()
    const timer = window.setTimeout(async () => {
      try {
        const { items } = await api.searchLabels(prefix, libraryId, controller.signal)
        if (!controller.signal.aborted) setResult({ prefix, libraryId, items })
      } catch (error) {
        if (!controller.signal.aborted) setResult({ prefix, libraryId, items: [], error })
      }
    }, 150)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [open, prefix, libraryId])
  const current = result?.prefix === prefix && result?.libraryId === libraryId ? result : undefined,
    items = current?.items ?? []
  function insert(l: Label) {
    const left =
        before.slice(0, before.length - token.length) +
        (token.startsWith('-') ? '-' : '') +
        labelTerm(l) +
        ' ',
      right = q
        .slice(caret)
        .replace(/^[^\s()]*/, '')
        .trimStart()
    update(left + right)
    setSelected(-1)
    input.current?.focus()
    setOpen(false)
    requestAnimationFrame(() => {
      input.current?.setSelectionRange(left.length, left.length)
      setCaret(left.length)
    })
  }
  return (
    <div
      className="search-wrap"
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) setOpen(false)
      }}
    >
      <input
        ref={input}
        id="search"
        type="search"
        value={q}
        placeholder={t('search.placeholder')}
        aria-autocomplete="list"
        aria-controls={open ? 'label-matches' : undefined}
        aria-activedescendant={
          open && items[selected] ? `suggestion-${items[selected].id}` : undefined
        }
        onFocus={() => setOpen(true)}
        onClick={() => setOpen(true)}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart ?? q.length)}
        onChange={(e) => {
          setCaret(e.target.selectionStart ?? e.target.value.length)
          setOpen(true)
          update(e.target.value, true)
        }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            setOpen(true)
            if (!items.length) return
            e.preventDefault()
            setSelected((i) =>
              e.key === 'ArrowDown' ? (i + 1) % items.length : i <= 0 ? items.length - 1 : i - 1,
            )
          } else if (e.key === 'Enter' && open && items[selected]) {
            e.preventDefault()
            insert(items[selected])
          } else if (e.key === 'Escape' || e.key === 'Enter') {
            e.preventDefault()
            setOpen(false)
          }
        }}
      />
      {open && (
        <div className="suggest" id="label-matches" role="listbox" aria-label={t('search.visible')}>
          <strong>{t('search.visible')}</strong>
          {current?.error ? (
            <ErrorBox error={current.error} />
          ) : !current ? (
            <span>{t('search.loading')}</span>
          ) : items.length ? (
            items.map((l, i) => (
              <button
                type="button"
                role="option"
                aria-selected={i === selected}
                key={l.id}
                id={'suggestion-' + l.id}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => insert(l)}
              >
                {l.normalized_key} <small>{l.archive_count}</small>
              </button>
            ))
          ) : (
            <span>{t('search.empty')}</span>
          )}
        </div>
      )}
    </div>
  )
}
