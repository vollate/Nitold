import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
} from 'react'
import { media } from '../api/client'
import { useI18n } from '../i18n'
import { lookahead } from './pages'
import type { ReaderSettings } from './settings'

export default function PagedStage({
  id,
  rid,
  pages,
  total,
  fit,
  preset,
  preload,
  rtl,
  previous,
  next,
  move,
}: {
  id: string
  rid: string
  pages: number[]
  total: number
  fit: ReaderSettings['fit']
  preset: ReaderSettings['preset']
  preload: number
  rtl: boolean
  previous: boolean
  next: boolean
  move: (forward: boolean) => void
}) {
  const { t } = useI18n()
  const stage = useRef<HTMLDivElement>(null)
  const touch = useRef<{ x: number; y: number } | null>(null),
    lastSwipe = useRef(-Infinity),
    lastWheel = useRef(-Infinity)
  const [broken, setBroken] = useState(''),
    [retry, setRetry] = useState(0)
  const first = pages[0],
    last = pages[pages.length - 1]
  const alignPage = useCallback(() => {
    const s = stage.current
    if (s) s.scrollLeft = fit === 'original' && rtl ? s.scrollWidth - s.clientWidth : 0
  }, [fit, rtl])
  useLayoutEffect(() => {
    if (stage.current) stage.current.scrollTop = 0
    alignPage()
  }, [alignPage, first, last])
  useEffect(() => {
    const imgs = lookahead(first, last, total, preload).map((n) => {
      const img = new Image()
      img.decoding = 'async'
      if ('fetchPriority' in img) img.fetchPriority = 'low'
      img.src = media.page(id, rid, n, preset)
      return img
    })
    return () => imgs.forEach((img) => img.removeAttribute('src'))
  }, [first, last, total, id, rid, preset, preload])
  return (
    <>
      {/* A fresh scroller also stops momentum from a pan on the previous spread. */}
      <div
        key={`${first}:${last}`}
        ref={stage}
        className={'stage fit-' + fit}
        onTouchStart={(e) => {
          const s = e.currentTarget
          touch.current =
            s.scrollWidth <= s.clientWidth && !s.scrollLeft && e.touches.length === 1
              ? { x: e.touches[0].clientX, y: e.touches[0].clientY }
              : null
        }}
        onTouchCancel={() => {
          touch.current = null
        }}
        onTouchEnd={(e) => {
          const start = touch.current
          touch.current = null
          if (!start) return
          const dx = e.changedTouches[0].clientX - start.x,
            dy = e.changedTouches[0].clientY - start.y
          if (Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(dy) * 1.5) {
            lastSwipe.current = performance.now()
            move(rtl ? dx > 0 : dx < 0)
          }
        }}
        onClickCapture={(e) => {
          if (performance.now() - lastSwipe.current < 350) e.stopPropagation()
        }}
        onWheel={(e) => {
          if (fit !== 'height' || e.ctrlKey || !e.deltaY || Math.abs(e.deltaX) > Math.abs(e.deltaY))
            return
          if (performance.now() - lastWheel.current >= 180) {
            lastWheel.current = performance.now()
            move(e.deltaY > 0)
          }
        }}
      >
        <div className="page-zones">
          {(['left', 'right'] as const).map((side) => {
            const forward = (side === 'left') === rtl
            return (
              <button
                key={side}
                className={`zone ${side}${fit === 'height' ? '' : ' scrollable'}`}
                disabled={!(forward ? next : previous)}
                aria-label={t(forward ? 'common.next' : 'common.previous')}
                onClick={() => move(forward)}
              />
            )
          })}
        </div>
        <div className="sheets" style={{ flexDirection: rtl ? 'row-reverse' : 'row' }}>
          {pages.map((n) => {
            const url = media.page(id, rid, n, preset)
            return (
              <img
                key={url + ':' + retry}
                alt={t('reader.page', { page: n })}
                decoding="async"
                src={url}
                style={{ '--share': 100 / pages.length + '%' } as CSSProperties}
                onLoad={fit === 'original' && rtl ? alignPage : undefined}
                onError={() => setBroken(url)}
              />
            )
          })}
        </div>
      </div>
      {pages.some((n) => media.page(id, rid, n, preset) === broken) && (
        <div className="image-error">
          {t('reader.imageError')}{' '}
          <button
            onClick={() => {
              setBroken('')
              setRetry((n) => n + 1)
            }}
          >
            {t('common.retry')}
          </button>
        </div>
      )}
    </>
  )
}
