import { useRef, useState, type ReactNode } from 'react'
import { useI18n } from '../i18n'
import { ChevronLeft, ChevronRight } from '../ui/Icons'
import {
  columnOptions,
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

const panelId = 'display-settings'

export function DisplayControls({
  settings,
  change,
  children,
}: {
  children: ReactNode
  settings: DisplaySettings
  change: (patch: Partial<DisplaySettings>) => void
}) {
  const { t } = useI18n()
  return (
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
      <button popoverTarget={panelId}>{t('browser.settings')}</button>
    </div>
  )
}

type DisplayProps = {
  settings: DisplaySettings
  change: (patch: Partial<DisplaySettings>) => void
}

export function GalleryDefaults({ settings, change }: DisplayProps) {
  const { t } = useI18n()
  return (
    <section className="panel stack">
      <h2>{t('settings.tab.display')}</h2>
      <p>{t('settings.displayHint')}</p>
      <label>
        {t('gallery.view')}
        <select
          value={settings.viewMode}
          onChange={(e) => change({ viewMode: e.target.value as DisplaySettings['viewMode'] })}
        >
          {viewModes.map((mode) => (
            <option value={mode} key={mode}>
              {t(`gallery.${mode}`)}
            </option>
          ))}
        </select>
      </label>
      <DisplayFields settings={settings} change={change} />
    </section>
  )
}

function DisplayFields({ settings, change }: DisplayProps) {
  const { t } = useI18n()
  const [priorityText, setPriorityText] = useState<string | null>(null)
  const columns = [...new Set([...columnOptions, settings.columns])].sort((a, b) => a - b)
  return (
    <>
      <label>
        {t('browser.perPage')}
        <select
          name="perPage"
          value={settings.perPage}
          onChange={(e) => change({ perPage: Number(e.target.value) })}
        >
          {!pageSizes.includes(settings.perPage) && <option>{settings.perPage}</option>}
          {pageSizes.map((n) => (
            <option key={n}>{n}</option>
          ))}
        </select>
      </label>
      <label>
        {t('browser.columns')}
        <select
          name="columns"
          value={settings.columns}
          onChange={(e) => change({ columns: Number(e.target.value) })}
        >
          {columns.map((n) => (
            <option key={n} value={n}>
              {n === 0 ? t('browser.columnsAuto') : t('browser.columnsCount', { count: n })}
            </option>
          ))}
        </select>
      </label>
      <label>
        {t('browser.priority')}
        <textarea
          maxLength={4096}
          name="priority"
          rows={3}
          value={priorityText ?? settings.priority.join(', ')}
          onChange={(e) => {
            setPriorityText(e.target.value)
            change({ priority: namespaceOrder(e.target.value.split(/[,，;；\n]+/)) })
          }}
          onBlur={() => setPriorityText(null)}
        />
      </label>
      <label>
        {t('browser.maxTags')}
        <select
          name="maxTags"
          value={settings.maxTags}
          onChange={(e) => change({ maxTags: Number(e.target.value) })}
        >
          {Array.from({ length: maxCardTags + 1 }, (_, i) => (
            <option key={i}>{i}</option>
          ))}
        </select>
      </label>
      <label className="check">
        <input
          type="checkbox"
          name="hideTime"
          checked={settings.hideTime}
          onChange={(e) => change({ hideTime: e.target.checked })}
        />
        {t('browser.hideTime')}
      </label>
      <div className="actions">
        <button
          type="button"
          onClick={() => {
            setPriorityText(null)
            change({ priority: defaultPriority })
          }}
        >
          {t('browser.resetPriority')}
        </button>
      </div>
    </>
  )
}

// The catalog popover stages a single patch until Save; Settings uses the same fields live.
function DisplayForm({
  settings,
  submit,
}: {
  settings: DisplaySettings
  submit: DisplayProps['change']
}) {
  const { t } = useI18n()
  const [patch, setPatch] = useState<Partial<DisplaySettings>>({})
  return (
    <form
      className="stack"
      onSubmit={(e) => {
        e.preventDefault()
        submit({ perPage: settings.perPage, ...patch })
      }}
    >
      <h2>{t('browser.settings')}</h2>
      <DisplayFields
        settings={{ ...settings, ...patch }}
        change={(values) => setPatch((prev) => ({ ...prev, ...values }))}
      />
      <button className="primary">{t('common.save')}</button>
    </form>
  )
}

export function DisplayPanel({
  settings,
  change,
  limit,
  resize,
}: DisplayProps & { limit: number; resize: (n: number) => void }) {
  const panel = useRef<HTMLDivElement>(null)
  const [draftId, setDraftId] = useState(0)
  return (
    <div
      ref={panel}
      popover="auto"
      id={panelId}
      className="display-panel panel"
      onToggle={(e) => {
        if (e.newState === 'closed') setDraftId((id) => id + 1)
      }}
    >
      <DisplayForm
        key={JSON.stringify([settings, limit, draftId])}
        settings={{ ...settings, perPage: limit }}
        submit={(patch) => {
          if (patch.perPage !== undefined && patch.perPage !== limit) resize(patch.perPage)
          change(patch)
          panel.current?.hidePopover()
        }}
      />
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
  if (position === 'top')
    return (
      <nav className="pager pager-top" aria-label={t('gallery.top')}>
        <button
          className="ghost"
          aria-label={t('common.previous')}
          disabled={page <= 1}
          onClick={() => go(page - 1)}
        >
          <ChevronLeft size={16} />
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
          <ChevronRight size={16} />
        </button>
      </nav>
    )
  return (
    <nav className="pager pager-bottom" aria-label={t(`gallery.${position}`)}>
      <button
        className="inline-flex items-center gap-1"
        aria-label={t('common.previous')}
        disabled={page <= 1}
        onClick={() => go(page - 1)}
      >
        <ChevronLeft size={16} /> <span className="max-sm:sr-only">{t('common.previous')}</span>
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
      <button
        className="inline-flex items-center gap-1"
        aria-label={t('common.next')}
        disabled={page >= end}
        onClick={() => go(page + 1)}
      >
        <span className="max-sm:sr-only">{t('common.next')}</span> <ChevronRight size={16} />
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
