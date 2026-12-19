import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { useQueryClient, useMutation } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { ArchiveDetail } from '../api/types'
import { pageNumbers } from '../browser/display'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { ChevronLeft, ChevronRight } from '../ui/Icons'
import { sliceFor, sliceRange, thumbnailPages } from './pages'

import type { CatalogQueue } from '../reader/nextArchive'

type Props = { a: ArchiveDetail; update: (a: ArchiveDetail) => void } & (
  | { current: number; choose: (n: number) => void; back?: never; queue?: never }
  | {
      current?: never
      choose?: never
      back: string
      queue?: CatalogQueue | null
      slice: number
      onSliceChange: (slice: number) => void
    }
)

export default function PageGrid(props: Props) {
  const { a, update, current, choose, back, queue } = props
  const { t } = useI18n()
  const client = useQueryClient()
  const [dialogSlice, setDialogSlice] = useState(() => sliceFor(current ?? 1))
  const end = Math.max(1, sliceFor(a.page_count))
  const slice = Math.min('slice' in props ? props.slice : dialogSlice, end)
  const setSlice = 'onSliceChange' in props ? props.onSliceChange : setDialogSlice
  const [picking, setPicking] = useState(false)
  const changing = a.can_manage && picking
  const top = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!changing) return
    function cancel(e: KeyboardEvent) {
      if (e.key !== 'Escape' || e.defaultPrevented || e.isComposing) return
      const dialog = e.target instanceof Element && e.target.closest('dialog')
      if (dialog && !dialog.contains(top.current)) return
      // Consume the first Escape before the native overview dialog closes.
      e.preventDefault()
      setPicking(false)
    }
    window.addEventListener('keydown', cancel)
    return () => window.removeEventListener('keydown', cancel)
  }, [changing])
  function go(n: number) {
    setSlice(n)
    const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth'
    const dialog = top.current?.closest('dialog')
    if (dialog) dialog.scrollTo({ top: 0, behavior })
    else top.current?.scrollIntoView({ block: 'start', behavior })
  }
  const cover = useMutation({
    mutationFn: (n: number) => api.patch(a.id, { cover_page_no: n }),
    onSuccess: (detail) => {
      setPicking(false)
      update(detail)
      return client.invalidateQueries({ queryKey: ['archives'] })
    },
  })
  const selectPage = changing ? cover.mutate : choose
  const pager = (position: 'top' | 'bottom') =>
    end > 1 && (
      <nav className="pager overview-pager" aria-label={t(`gallery.${position}`)}>
        <button
          className="icon-btn"
          disabled={slice <= 1}
          aria-label={t('common.previous')}
          onClick={() => go(slice - 1)}
        >
          <ChevronLeft />
        </button>
        {pageNumbers(slice, end).map((n, i) =>
          n === '…' ? (
            <span key={'gap' + i}>{n}</span>
          ) : (
            <button key={n} aria-current={n === slice ? 'page' : undefined} onClick={() => go(n)}>
              {sliceRange(n, a.page_count).join('–')}
            </button>
          ),
        )}
        <button
          className="icon-btn"
          disabled={slice >= end}
          aria-label={t('common.next')}
          onClick={() => go(slice + 1)}
        >
          <ChevronRight />
        </button>
      </nav>
    )
  return (
    <div ref={top} className="thumbnail-browser">
      {a.can_manage && (
        <div className="actions ps-0!">
          <button
            type="button"
            className="btn-compact"
            disabled={cover.isPending}
            onClick={() => {
              cover.reset()
              setPicking(!changing)
            }}
          >
            <span className="action-label">
              <span aria-hidden={changing}>{t('overview.changeCover')}</span>
              <span aria-hidden={!changing}>{t('common.cancel')}</span>
            </span>
          </button>
          {changing && (
            <small role="status" className="max-w-fit flex-1">
              {t('overview.pickCoverHint')}
            </small>
          )}
          {cover.isSuccess && <small role="status">{t('overview.coverSaved')}</small>}
        </div>
      )}
      {pager('top')}
      {changing && cover.error && <ErrorBox error={cover.error} />}
      <div className="page-grid" data-picking-cover={changing ? 'true' : undefined}>
        {thumbnailPages(slice, a.page_count).map((n) => {
          const isCover = n === (a.cover_page_no ?? 1)
          const attrs = {
            className: changing ? 'page-thumb group' : 'page-thumb',
            'aria-label': t('reader.page', { page: n }),
          }
          const frame = (
            <>
              {!a.pages[n - 1]?.original_only && (
                <img
                  src={media.page(a.id, a.active_revision_id, n, 'thumb')}
                  alt=""
                  loading="lazy"
                  decoding="async"
                />
              )}
              <span className="page-number">#{n}</span>
              {isCover && <span className="cover-badge">{t('overview.cover')}</span>}
            </>
          )
          return (
            <div className="page-tile" key={n}>
              {selectPage ? (
                <button
                  {...attrs}
                  type="button"
                  aria-current={n === current ? 'page' : undefined}
                  title={changing ? t(isCover ? 'overview.cover' : 'overview.setCover') : undefined}
                  disabled={changing && (isCover || cover.isPending)}
                  onClick={() => selectPage(n)}
                >
                  {frame}
                  {changing && !isCover && (
                    <span
                      aria-hidden="true"
                      className="cover-hint pointer-events-none absolute inset-x-0 top-0 bg-black/70 py-1 text-xs text-white opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                    >
                      {t('overview.setCover')}
                    </span>
                  )}
                </button>
              ) : (
                <Link
                  {...attrs}
                  to={`/read/${encodeURIComponent(a.id)}?page=${n}`}
                  state={{ back, queue, from: '/archives/' + encodeURIComponent(a.id) }}
                >
                  {frame}
                </Link>
              )}
            </div>
          )
        })}
      </div>
      {pager('bottom')}
    </div>
  )
}
