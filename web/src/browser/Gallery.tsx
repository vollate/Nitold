import { useId, useLayoutEffect, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { Archive, Label } from '../api/types'
import { filterTerms } from '../filters'
import { useI18n } from '../i18n'
import { cardLabels, type DisplaySettings } from './display'
import { useTagStyle } from './preferences'
import { AddToCategory } from './MembershipPicker'
import Favorite from '../Favorite'
import ArchiveEditor, { type MetadataDraft } from '../archive/ArchiveEditor'
import { Dialog, ErrorBox, Loading } from '../ui'
import { Download, Pencil } from '../ui/Icons'
import { isUserLabel, labelTerm } from './tagSearch'

import type { CatalogQueue } from '../reader/nextArchive'

type Filter = (term: string) => void
function TagPill({
  label,
  filter,
  terms,
  nameOnly = false,
}: {
  label: Label
  filter: Filter
  terms: string[]
  nameOnly?: boolean
}) {
  const { t } = useI18n(),
    tagStyle = useTagStyle(),
    key = labelTerm(label)
  return (
    <button
      type="button"
      className="pill tag"
      style={tagStyle(label)}
      aria-pressed={terms.includes(key)}
      aria-description={t('browser.filter', { label: label.normalized_key })}
      title={label.normalized_key}
      onContextMenu={(e) => {
        e.preventDefault()
        filter('-' + key)
      }}
      onClick={(e) => filter((e.altKey ? '-' : '') + key)}
    >
      {label.namespace && !nameOnly ? label.normalized_key : label.name}
    </button>
  )
}
// Mount the detail query and the draft only for the lifetime of the open dialog.
function EditDialog({ a, close }: { a: Archive; close: () => void }) {
  const { t } = useI18n(),
    [params] = useSearchParams(),
    [draft, setDraft] = useState<MetadataDraft>({}),
    client = useQueryClient(),
    key = ['archive', a.id],
    detail = useQuery({ queryKey: key, queryFn: () => api.detail(a.id) })
  return (
    <Dialog title={t('overview.edit')} close={close}>
      {detail.error ? (
        <ErrorBox error={detail.error} retry={detail.refetch} />
      ) : !detail.data ? (
        <Loading />
      ) : (
        <ArchiveEditor
          a={detail.data}
          update={(next) => client.setQueryData(key, next)}
          draft={draft}
          setDraft={setDraft}
          searchLibraryId={params.get('library_id') || a.library_id}
          onTagClick={close}
        />
      )}
    </Dialog>
  )
}
function Tools({ a }: { a: Archive }) {
  const { t } = useI18n(),
    [open, setOpen] = useState(false)
  return (
    <div className="actions card-tools">
      <Favorite iconOnly id={a.id} value={a.is_favorite} />
      {a.can_manage && (
        <button
          type="button"
          title={t('common.edit')}
          aria-label={t('common.edit')}
          aria-haspopup="dialog"
          onClick={() => setOpen(true)}
        >
          <Pencil size={15} />
        </button>
      )}
      <AddToCategory compact archiveId={a.id} libraryId={a.library_id} />
      <a
        className="button icon-btn"
        href={media.download(a.id)}
        download
        title={t('drawer.download')}
        aria-label={t('drawer.download')}
      >
        <Download size={15} />
      </a>
      {a.can_manage && open && <EditDialog a={a} close={() => setOpen(false)} />}
    </div>
  )
}
function CardLabels({
  visible,
  rest,
  filter,
  terms,
  nameOnly,
}: {
  visible: Label[]
  rest: Label[]
  nameOnly?: boolean
  filter: Filter
  terms: string[]
}) {
  const { t } = useI18n(),
    id = useId(),
    row = useRef<HTMLDivElement>(null),
    ref = useRef<HTMLDivElement>(null),
    [open, setOpen] = useState(false),
    [limit, setLimit] = useState(visible.length)

  // Fit two lines including +N. Retry all configured tags when more space is available.
  useLayoutEffect(() => setLimit(visible.length), [visible])
  useLayoutEffect(() => {
    const el = row.current
    if (!el || visible.length < 2) return
    const fit = () => {
      const buttons = el.querySelectorAll<HTMLButtonElement>(':scope > button')
      if (buttons.length < 3) return
      const first = buttons[0]
      if (!first.offsetHeight) return
      const thirdLine = first.offsetTop + 2 * first.offsetHeight
      const overflow = Array.from(buttons).findIndex((b) => b.offsetTop >= thirdLine)
      if (overflow !== -1) setLimit(Math.min(overflow, limit - 1))
    }
    fit()
    let width = el.clientWidth
    const observer = new ResizeObserver(() => {
      const nextWidth = el.clientWidth
      if (nextWidth === width) return
      if (nextWidth > width && limit < visible.length) setLimit(visible.length)
      else fit()
      width = nextWidth
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [visible, rest, limit])

  const more = limit < visible.length ? [...visible.slice(limit), ...rest] : rest
  if (!visible.length && !rest.length) return null
  return (
    <div className="pills card-labels" ref={row}>
      {visible.slice(0, limit).map((l) => (
        <TagPill key={l.id} label={l} filter={filter} terms={terms} nameOnly={nameOnly} />
      ))}
      {more.length > 0 && (
        <>
          <button
            className="more-tags"
            popoverTarget={id}
            aria-label={t('browser.moreTags', { count: more.length })}
          >
            +{more.length}
          </button>
          <div
            popover="auto"
            id={id}
            ref={ref}
            className="display-panel panel"
            onToggle={(e) => setOpen(e.newState === 'open')}
          >
            <strong>{t('browser.moreTags', { count: more.length })}</strong>
            {open && (
              <div className="pills">
                {more.map((l) => (
                  <TagPill
                    key={l.id}
                    label={l}
                    nameOnly={nameOnly}
                    terms={terms}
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
    labels = useMemo(() => (a.labels ?? []).filter(isUserLabel), [a.labels]),
    { visible, rest } = useMemo(() => cardLabels(labels, settings), [labels, settings]),
    [params] = useSearchParams(),
    terms = filterTerms(params.get('q') ?? '')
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
    if (
      !selecting &&
      !thumbnail &&
      !extended &&
      matchMedia('(hover:hover) and (pointer:fine)').matches
    ) {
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
      {preview && !selecting && !thumbnail && !extended && (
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
        if (!selecting || (e.target as Element).closest('.work-check')) return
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
              <span title={pages}>
                {done} / {a.page_count}
              </span>
              <Tools a={a} />
            </div>
            <CardLabels nameOnly visible={visible} rest={rest} filter={filter} terms={terms} />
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
              <Tools a={a} />
            </div>
            {compact && <CardLabels visible={visible} rest={rest} filter={filter} terms={terms} />}
            {extended && (
              <>
                {[...groups].map(([ns, tags]) => (
                  <div className="tag-group" key={ns}>
                    <strong title={ns}>{ns || t('gallery.general')}</strong>
                    <div className="pills">
                      {tags.map((l) => (
                        <TagPill nameOnly key={l.id} label={l} filter={filter} terms={terms} />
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
