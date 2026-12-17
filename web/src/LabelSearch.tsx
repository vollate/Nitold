import { type SyntheticEvent, useEffect, useId, useRef, useState } from 'react'
import { api } from './api/client'
import type { Label } from './api/types'
import { isUserLabel, labelTerm } from './browser/tagSearch'
import { useI18n } from './i18n'
import { editingTerm } from './filters'
import { ErrorBox } from './ui'
import { X } from './ui/Icons'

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
  submit,
  clear,
  acceptLabel,
  id = 'search',
}: {
  id?: string
  submit?: () => void
  clear?: () => void
  acceptLabel?: (label: Label, enter: boolean) => void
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
  const listId = useId()
  const { start, end, negative, prefix } = acceptLabel
    ? { start: 0, end: q.length, negative: false, prefix: q }
    : editingTerm(q, caret)
  useEffect(() => {
    setResult(undefined)
    setSelected(-1)
    if (!open) return
    const controller = new AbortController()
    const timer = window.setTimeout(async () => {
      try {
        const { items } = await api.searchLabels(prefix, libraryId, controller.signal)
        if (!controller.signal.aborted)
          setResult({ prefix, libraryId, items: items.filter(isUserLabel) })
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
  const highlighted = open && items[selected] ? `${listId}-${items[selected].id}` : undefined
  useEffect(() => {
    if (highlighted) document.getElementById(highlighted)?.scrollIntoView({ block: 'nearest' })
  }, [highlighted])
  function openAtCaret(e: SyntheticEvent<HTMLInputElement>) {
    const { selectionStart, value } = e.currentTarget
    setCaret(selectionStart ?? value.length)
    setOpen(!!value.trim())
  }
  function insert(l: Label, enter = false) {
    if (acceptLabel) {
      acceptLabel(l, enter)
      setOpen(false)
      return
    }
    const right = q.slice(end).trimStart(),
      left =
        q.slice(0, start) +
        (negative ? '-' : '') +
        labelTerm(l) +
        (right.startsWith(',') ? '' : ' ')
    update(left + right)
    setSelected(-1)
    input.current?.focus()
    setOpen(false)
    requestAnimationFrame(() => {
      const el = input.current
      // A newer edit or native selection must win over the deferred caret restore.
      if (
        !el ||
        el !== document.activeElement ||
        el.value !== left + right ||
        el.selectionStart !== el.selectionEnd
      )
        return
      el.setSelectionRange(left.length, left.length)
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
        id={id}
        type="search"
        className={clear ? 'pe-10!' : undefined}
        value={q}
        placeholder={t(acceptLabel ? 'drawer.tagPlaceholder' : 'search.placeholder')}
        aria-autocomplete="list"
        aria-controls={open ? listId : undefined}
        role="combobox"
        aria-expanded={open}
        aria-activedescendant={highlighted}
        onFocus={openAtCaret}
        onClick={openAtCaret}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart ?? e.currentTarget.value.length)}
        onChange={(e) => {
          openAtCaret(e)
          update(e.currentTarget.value, true)
        }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            if (!open && e.key === 'ArrowUp') return
            e.preventDefault()
            setOpen(true)
            if (!items.length) return
            setSelected((i) =>
              e.key === 'ArrowDown' ? (i + 1) % items.length : i <= 0 ? items.length - 1 : i - 1,
            )
          } else if (((e.key === 'Tab' && !e.shiftKey) || e.key === 'Enter') && highlighted) {
            e.preventDefault()
            e.stopPropagation()
            insert(items[selected], e.key === 'Enter')
          } else if ((e.key === 'Escape' && open) || e.key === 'Enter') {
            e.preventDefault()
            e.stopPropagation()
            setOpen(false)
            if (e.key === 'Enter') submit?.()
          }
        }}
      />
      {clear && q && (
        <button
          type="button"
          className="search-clear ghost icon-btn absolute end-1 top-1/2 -translate-y-1/2 [--compact-size:28px]"
          aria-label={t('gallery.clearQuery')}
          title={t('gallery.clearQuery')}
          onFocus={() => setOpen(false)}
          onClick={() => {
            input.current?.focus()
            setOpen(false)
            clear()
          }}
        >
          <X size={14} />
        </button>
      )}
      {open && (
        <div className="suggest" id={listId} role="listbox" aria-label={t('search.visible')}>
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
                tabIndex={-1}
                aria-selected={i === selected}
                key={l.id}
                id={`${listId}-${l.id}`}
                aria-label={`${l.normalized_key} ${l.archive_count}`}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => insert(l)}
              >
                <span>
                  {l.namespace && <small className="badge">{l.namespace}</small>} {l.name}
                </span>{' '}
                <small>{l.archive_count}</small>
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
