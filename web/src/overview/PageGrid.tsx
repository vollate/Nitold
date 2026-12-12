import { useRef, useState } from 'react'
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
  | { current?: never; choose?: never; back: string; queue?: CatalogQueue | null }
)

export default function PageGrid({ a, update, current, choose, back, queue }: Props) {
  const { t } = useI18n()
  const client = useQueryClient()
  const [slice, setSlice] = useState(() => sliceFor(current ?? 1))
  const [changing, setChanging] = useState(false),
    top = useRef<HTMLDivElement>(null)
  const end = sliceFor(a.page_count)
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
      setChanging(false)
      update(detail)
      return client.invalidateQueries({ queryKey: ['archives'] })
    },
  })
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
        <div className="actions">
          <button
            aria-pressed={changing}
            disabled={cover.isPending}
            onClick={() => {
              cover.reset()
              setChanging(!changing)
            }}
          >
            {t('overview.changeCover')}
          </button>
          {cover.isSuccess && <small role="status">{t('overview.coverSaved')}</small>}
        </div>
      )}
      {pager('top')}
      {cover.error && <ErrorBox error={cover.error} />}
      <div className="page-grid">
        {thumbnailPages(slice, a.page_count).map((n) => {
          const isCover = n === (a.cover_page_no ?? 1)
          const attrs = { className: 'page-thumb', 'aria-label': t('reader.page', { page: n }) }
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
              {choose ? (
                <button
                  {...attrs}
                  aria-current={n === current ? 'page' : undefined}
                  onClick={() => choose(n)}
                >
                  {frame}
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
              {changing && !isCover && a.can_manage && (
                <button
                  className="choose-cover ghost"
                  disabled={cover.isPending}
                  onClick={() => cover.mutate(n)}
                >
                  {t('overview.setCover')}
                </button>
              )}
            </div>
          )
        })}
      </div>
      {pager('bottom')}
    </div>
  )
}
