import { useId, useRef } from 'react'
import { useI18n } from '../i18n'
import {
  defaultPriority,
  jumpPage,
  maxCardTags,
  namespaceOrder,
  pageNumbers,
  pageSizes,
  viewModes,
  type ViewMode,
  type DisplaySettings,
} from './display'

export function DisplayControls({
  settings,
  change,
  limit,
  resize,
}: {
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
    <div className="display-controls">
      <label>
        {t('browser.perPage')}
        <select value={limit} onChange={(e) => resize(Number(e.target.value))}>
          {!pageSizes.includes(limit) && <option>{limit}</option>}
          {pageSizes.map((n) => (
            <option key={n}>{n}</option>
          ))}
        </select>
      </label>
      <label>
        {t('gallery.view')}
        <select
          value={settings.viewMode}
          onChange={(e) => change({ viewMode: e.target.value as ViewMode })}
        >
          {viewModes.map((mode) => (
            <option key={mode} value={mode}>
              {t(`gallery.${mode}`)}
            </option>
          ))}
        </select>
      </label>
      <button popoverTarget={id}>{t('browser.settings')}</button>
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
    </div>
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
  return (
    <nav className={`pager pager-${position}`} aria-label={t(`gallery.${position}`)}>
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
