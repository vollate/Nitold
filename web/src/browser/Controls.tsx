import { useId, useRef, type ReactNode } from 'react'
import { useI18n } from '../i18n'
import {
  defaultPriority,
  jumpPage,
  maxCardTags,
  namespaceOrder,
  pageNumbers,
  pageSizes,
  viewModes,
  type DisplaySettings,
} from './display'

const viewIcons = {
  minimal: 'M2 4h12M2 8h12M2 12h12',
  compact: 'M2 3h3v3H2zM7 4.5h7M2 10h3v3H2zM7 11.5h7',
  extended: 'M2 3h5v10H2zM9 4h5M9 8h5M9 12h3',
  thumbnail: 'M2 2h5v5H2zM9 2h5v5H9zM2 9h5v5H2zM9 9h5v5H9z',
}

export function DisplayControls({
  settings,
  change,
  limit,
  resize,
  children,
}: {
  children: ReactNode
  settings: DisplaySettings
  change: (patch: Partial<DisplaySettings>) => void
  limit: number
  resize: (n: number) => void
}) {
  const { t } = useI18n()
  const id = useId()
  const panel = useRef<HTMLDivElement>(null)
  const priority = useRef<HTMLTextAreaElement>(null)
  return (
    <>
      <select
        aria-label={t('browser.perPage')}
        title={t('browser.perPage')}
        value={limit}
        onChange={(e) => resize(Number(e.target.value))}
      >
        {!pageSizes.includes(limit) && <option>{limit}</option>}
        {pageSizes.map((n) => (
          <option key={n}>{n}</option>
        ))}
      </select>
      <div className="view-actions">
        <div className="segmented" role="group" aria-label={t('gallery.view')}>
          {viewModes.map((mode) => (
            <button
              key={mode}
              type="button"
              title={t(`gallery.${mode}`)}
              aria-label={t(`gallery.${mode}`)}
              aria-pressed={settings.viewMode === mode}
              onClick={() => change({ viewMode: mode })}
            >
              <svg
                aria-hidden="true"
                viewBox="0 0 16 16"
                width="16"
                height="16"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.4"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d={viewIcons[mode]} />
              </svg>
              <span>{t(`gallery.${mode}`)}</span>
            </button>
          ))}
        </div>
        {children}
        <button popoverTarget={id}>{t('browser.settings')}</button>
      </div>
      <div ref={panel} popover="auto" id={id} className="display-panel panel">
        <form
          className="stack"
          key={JSON.stringify([settings.priority, settings.maxTags, settings.hideTime])}
          onSubmit={(e) => {
            e.preventDefault()
            const data = new FormData(e.currentTarget)
            change({
              priority: namespaceOrder(String(data.get('priority')).split(/[,，;；\n]+/)),
              maxTags: Number(data.get('maxTags')),
              hideTime: data.has('hideTime'),
            })
            panel.current?.hidePopover()
          }}
        >
          <h2>{t('browser.settings')}</h2>
          <label>
            {t('browser.priority')}
            <textarea
              ref={priority}
              maxLength={4096}
              name="priority"
              rows={3}
              defaultValue={settings.priority.join(', ')}
            />
          </label>
          <label>
            {t('browser.maxTags')}
            <select name="maxTags" defaultValue={settings.maxTags}>
              {Array.from({ length: maxCardTags + 1 }, (_, i) => (
                <option key={i}>{i}</option>
              ))}
            </select>
          </label>
          <label className="check">
            <input type="checkbox" name="hideTime" defaultChecked={settings.hideTime} />
            {t('browser.hideTime')}
          </label>
          <div className="actions">
            <button
              type="button"
              onClick={() => {
                if (priority.current) priority.current.value = defaultPriority.join(', ')
              }}
            >
              {t('browser.resetPriority')}
            </button>
            <button className="primary">{t('common.save')}</button>
          </div>
        </form>
      </div>
    </>
  )
}

export function Pager({
  position,
  input,
  setInput,
  page,
  end,
  go,
}: {
  position: 'top' | 'bottom'
  input: string
  setInput: (value: string) => void
  page: number
  end: number
  go: (n: number) => void
}) {
  const { t } = useI18n()
  if (position === 'top')
    return (
      <nav className="pager pager-top" aria-label={t('gallery.top')}>
        <button
          className="ghost"
          aria-label={t('common.previous')}
          disabled={page <= 1}
          onClick={() => go(page - 1)}
        >
          ←
        </button>
        <span aria-current="page">
          {page} / {end}
        </span>
        <button
          className="ghost"
          aria-label={t('common.next')}
          disabled={page >= end}
          onClick={() => go(page + 1)}
        >
          →
        </button>
      </nav>
    )
  return (
    <nav className="pager pager-bottom" aria-label={t(`gallery.${position}`)}>
      <button disabled={page <= 1} onClick={() => go(page - 1)}>
        ← {t('common.previous')}
      </button>
      {pageNumbers(page, end).map((n, i) =>
        n === '…' ? (
          <span key={'gap-' + i}>{n}</span>
        ) : (
          <button key={n} aria-current={n === page ? 'page' : undefined} onClick={() => go(n)}>
            {n}
          </button>
        ),
      )}
      <button disabled={page >= end} onClick={() => go(page + 1)}>
        {t('common.next')} →
      </button>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          const n = jumpPage(input, end)
          if (n !== null) go(n)
        }}
      >
        <input
          disabled={end <= 1}
          aria-label={t('browser.jumpPage')}
          placeholder={String(page)}
          inputMode="numeric"
          value={input}
          onChange={(e) => setInput(e.target.value)}
        />
        <button disabled={end <= 1 || jumpPage(input, end) === null}>{t('browser.jump')}</button>
      </form>
    </nav>
  )
}
