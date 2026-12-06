import { useId, useRef, useState, type SyntheticEvent } from 'react'
import { Link } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { Archive, Label } from '../api/types'
import { useI18n } from '../i18n'
import { cardLabels, type DisplaySettings } from './display'
import { AddToCategory } from './MembershipPicker'
import Favorite from '../Favorite'
import Rename from '../Rename'
import { labelTerm } from '../LabelSearch'

import type { CatalogQueue } from '../reader/nextArchive'

type CatalogState = { back: string; queue?: CatalogQueue }
type Filter = (term: string) => void
function TagPill({
  label,
  filter,
  nameOnly = false,
}: {
  label: Label
  filter: Filter
  nameOnly?: boolean
}) {
  const { t } = useI18n(),
    key = labelTerm(label),
    exclude = t('browser.exclude', { label: label.normalized_key })
  return (
    <span className="pill">
      <button
        title={t('browser.filter', { label: label.normalized_key })}
        onContextMenu={(e) => {
          e.preventDefault()
          filter('-' + key)
        }}
        onClick={(e) => filter((e.altKey ? '-' : '') + key)}
      >
        {label.namespace && !nameOnly ? label.normalized_key : label.name}
      </button>
      <button aria-label={exclude} title={exclude} onClick={() => filter('-' + key)}>
        −
      </button>
    </span>
  )
}
function Tools({ a, state, quickRead }: { a: Archive; state: CatalogState; quickRead?: boolean }) {
  const { t } = useI18n()
  const client = useQueryClient()
  return (
    <div className="actions card-tools">
      {quickRead && (
        <Link
          className="button ghost"
          aria-label={t('browser.read', { title: a.title })}
          title={t('browser.read', { title: a.title })}
          to={'/read/' + encodeURIComponent(a.id)}
          state={state}
        >
          ▶
        </Link>
      )}
      <Link
        className="button ghost"
        aria-label={t('browser.overview')}
        title={t('browser.overview')}
        to={'/archives/' + encodeURIComponent(a.id)}
        state={state}
      >
        ⊞
      </Link>
      <Favorite compact id={a.id} value={a.is_favorite} />
      {a.can_manage && (
        <Rename
          compact
          value={a.title}
          label="common.title"
          save={async (title) => {
            await api.patch(a.id, { title })
            await client.invalidateQueries({ queryKey: ['archives'] })
          }}
        />
      )}
      <AddToCategory compact archiveId={a.id} libraryId={a.library_id} />
    </div>
  )
}
function CardLabels({
  visible,
  rest,
  filter,
}: {
  visible: Label[]
  rest: Label[]
  filter: Filter
}) {
  const { t } = useI18n(),
    id = useId(),
    ref = useRef<HTMLDivElement>(null),
    [open, setOpen] = useState(false)
  return (
    <div className="pills card-labels">
      {visible.map((l) => (
        <TagPill key={l.id} label={l} filter={filter} />
      ))}
      {rest.length > 0 && (
        <>
          <button
            className="more-tags"
            popoverTarget={id}
            aria-label={t('browser.moreTags', { count: rest.length })}
          >
            +{rest.length}
          </button>
          <div
            popover="auto"
            id={id}
            ref={ref}
            className="display-panel panel"
            onToggle={(e) => setOpen(e.newState === 'open')}
          >
            <strong>{t('browser.moreTags', { count: rest.length })}</strong>
            {open && (
              <div className="pills">
                {rest.map((l) => (
                  <TagPill
                    key={l.id}
                    label={l}
                    filter={(s) => {
                      ref.current?.hidePopover()
                      filter(s)
                    }}
                  />
                ))}
              </div>
            )}
          </div>
        </>
      )}
    </div>
  )
}
export function Gallery({
  a,
  back,
  queue,
  settings,
  filter,
  selected,
  selecting,
  pick,
}: {
  a: Archive
  queue?: CatalogQueue
  back: string
  settings: DisplaySettings
  filter: Filter
  selected: boolean
  selecting: boolean
  pick: (range: boolean) => void
}) {
  const { t, locale } = useI18n(),
    [preview, setPreview] = useState<'up' | 'down' | null>(null)
  const mode = settings.viewMode,
    thumbnail = mode === 'thumbnail',
    extended = mode === 'extended',
    compact = mode === 'compact',
    labels = a.labels ?? [],
    { visible, rest } = cardLabels(labels, settings)
  const to = '/read/' + encodeURIComponent(a.id),
    state = { back, queue },
    done = Math.min(a.current_page ?? 0, a.page_count),
    date = new Date(a.created_at)
  const check = (
    <input
      type="checkbox"
      className="work-check"
      aria-label={t('gallery.select', { title: a.title })}
      checked={selected}
      onChange={(e) => pick((e.nativeEvent as MouseEvent).shiftKey)}
    />
  )
  const flags = (
    <span className="flags">
      {a.is_new && <b className="flag new">{t('browser.flag.new')}</b>}
      {labels.some((l) => l.normalized_key === ':untag') && (
        <b className="flag">{t('browser.flag.untag')}</b>
      )}
      {labels.some((l) => l.normalized_key === 'rating:r18') && (
        <b className="flag rating">{t('browser.flag.r18')}</b>
      )}
    </span>
  )
  const format = (
    <span className="badge">
      {a.format === 'folder' || a.format === 'seven_zip'
        ? t(`browser.format.${a.format}`)
        : a.format?.toUpperCase()}
    </span>
  )
  const pages = t('browser.pages', { done, total: a.page_count }),
    progress = done > 0 && (
      <progress aria-label={t('browser.progress')} value={done} max={a.page_count || 1} />
    )
  const cover = (
    <Link
      className="cover"
      to={to}
      state={state}
      aria-label={t('browser.read', { title: a.title })}
    >
      <img
        loading="lazy"
        decoding="async"
        alt={a.title}
        src={media.cover(a.id, a.cover_page_no ?? 1)}
      />
      {thumbnail && flags}
      {progress}
    </Link>
  )
  const startPreview = (e: SyntheticEvent<HTMLSpanElement>) => {
    if (!thumbnail && !extended && matchMedia('(hover:hover) and (pointer:fine)').matches) {
      // The 7rem-wide cover has a 3:4 aspect ratio.
      const height = (parseFloat(getComputedStyle(document.documentElement).fontSize) * 7 * 4) / 3
      setPreview(
        window.innerHeight - e.currentTarget.getBoundingClientRect().bottom < height
          ? 'up'
          : 'down',
      )
    }
  }
  const title = (
    <span
      className="work-title"
      onMouseEnter={startPreview}
      onMouseLeave={() => setPreview(null)}
      onFocus={startPreview}
      onBlur={() => setPreview(null)}
    >
      <Link
        className="book-title"
        title={a.title}
        to={'/archives/' + encodeURIComponent(a.id)}
        state={state}
      >
        {a.title}
      </Link>
      {preview && !thumbnail && !extended && (
        <img
          className={preview === 'up' ? 'hover-cover hover-cover-up' : 'hover-cover'}
          alt=""
          src={media.cover(a.id, a.cover_page_no ?? 1)}
        />
      )}
    </span>
  )
  const groups = new Map<string, Label[]>()
  if (extended)
    for (const l of [...visible, ...rest]) {
      const ns = l.normalized_key.split(':')[0]
      if (!groups.has(ns)) groups.set(ns, [])
      groups.get(ns)!.push(l)
    }
  return (
    <article
      data-id={a.id}
      data-selected={selected}
      className={(thumbnail ? 'book' : 'gallery-row ' + mode) + (selecting ? ' multi' : '')}
      onClickCapture={(e) => {
        const target = e.target as HTMLElement
        if (
          !selecting ||
          target.closest('button,input,select,textarea,form,dialog,[popover],label')
        )
          return
        e.preventDefault()
        e.stopPropagation()
        pick(e.shiftKey)
      }}
    >
      {thumbnail ? (
        <>
          <div className="cover-frame">
            {cover}
            {check}
          </div>
          <div className="book-body">
            {title}
            <div className="book-meta">
              {format}
              <span title={pages}>{pages}</span>
              <Tools a={a} state={state} />
            </div>
            <CardLabels visible={visible} rest={rest} filter={filter} />
          </div>
        </>
      ) : (
        <>
          {check}
          {extended && cover}
          <div className="row-content">
            <div className="row-main">
              <span className="row-flags">
                {format}
                {flags}
              </span>
              {title}
              <span className="row-pages">
                {pages}
                {compact && progress}
              </span>
              <time title={t('browser.sort.created_at')} dateTime={a.created_at}>
                {Number.isNaN(date.getTime()) ? '—' : date.toLocaleDateString(locale)}
              </time>
              <Tools a={a} state={state} quickRead={!extended} />
            </div>
            {compact && <CardLabels visible={visible} rest={rest} filter={filter} />}
            {extended && (
              <>
                {[...groups].map(([ns, tags]) => (
                  <div className="tag-group" key={ns}>
                    <strong>{ns || t('gallery.general')}</strong>
                    <div className="pills">
                      {tags.map((l) => (
                        <TagPill nameOnly key={l.id} label={l} filter={filter} />
                      ))}
                    </div>
                  </div>
                ))}
                {a.description && <p className="summary">{a.description}</p>}
              </>
            )}
          </div>
        </>
      )}
    </article>
  )
}
