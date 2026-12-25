import {
  useCallback,
  useLayoutEffect,
  useReducer,
  useRef,
  useState,
  type CSSProperties,
} from 'react'
import { media } from '../api/client'
import { useI18n } from '../i18n'
import { Refresh } from '../ui/Icons'
import type { ArchiveDetail } from '../api/types'
import { lookahead, readerPreset } from './pages'
import type { ReaderSettings } from './settings'

type CachedPage = {
  img: HTMLImageElement
  ready: Promise<void>
  decoded: boolean
  failed: boolean
  onLoaded?: (img: HTMLImageElement) => void
}

function loadPage(url: string, priority: 'high' | 'low'): CachedPage {
  const img = new Image()
  img.decoding = 'async'
  img.fetchPriority = priority
  // Listen before assigning src: decode() can reject after load/error has fired.
  const loaded = new Promise<boolean>((resolve) => {
    img.onload = () => resolve(true)
    img.onerror = () => resolve(false)
  })
  img.src = url
  const entry: CachedPage = { img, decoded: false, failed: false, ready: prepare() }
  async function prepare() {
    let ok: boolean, fallback: number | undefined
    try {
      // Allow slow downloads, but don't pin the old spread if decode() never
      // settles after load. The visible images also use synchronous decoding.
      ok = await Promise.race([
        img.decode().then(() => true),
        loaded.then(
          (success) =>
            success &&
            new Promise<boolean>((resolve) => {
              fallback = window.setTimeout(() => resolve(true), 1500)
            }),
        ),
      ])
    } catch {
      // Includes older browsers without decode().
      ok = await loaded
    }
    window.clearTimeout(fallback)
    img.onload = img.onerror = null
    entry.decoded = ok
    entry.failed = !ok
    if (!ok) throw new Error(url)
    entry.onLoaded?.(img)
  }
  // Lookahead failures may not have an active waiter yet.
  void entry.ready.catch(() => {})
  return entry
}

export default function PagedStage({
  id,
  rid,
  pages,
  total,
  manifest,
  onMeasure,
  fit,
  preset,
  preload,
  rtl,
  settingsOpen,
  previous,
  next,
  move,
}: {
  id: string
  rid: string
  pages: number[]
  total: number
  manifest: ArchiveDetail['pages']
  onMeasure?: (page: number, width: number, height: number) => void
  fit: ReaderSettings['fit']
  preset: ReaderSettings['preset']
  preload: number
  rtl: boolean
  settingsOpen: boolean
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
  const cache = useRef(new Map<string, CachedPage>())
  const [decodeVersion, recheck] = useReducer((n: number) => n + 1, 0)
  const pageURL = useCallback(
    (n: number) => media.page(id, rid, n, readerPreset(preset, manifest[n - 1])),
    [id, rid, preset, manifest],
  )
  // Even the first pair may split after decoding (unknown dimensions or EXIF).
  const [displayed, setDisplayed] = useState(() => ({
    pages: pages.length === 2 ? [] : pages,
    retry,
  }))
  useLayoutEffect(() => {
    const entries = cache.current
    return () => entries.clear()
  }, [])
  useLayoutEffect(() => {
    const keep = new Set(displayed.pages.map(pageURL))
    function ensure(n: number, priority: 'high' | 'low') {
      const key = pageURL(n)
      keep.add(key)
      let entry = cache.current.get(key)
      if (!entry) {
        entry = loadPage(key, priority)
        cache.current.set(key, entry)
      } else if (priority === 'high' && !entry.decoded && !entry.failed) {
        entry.img.fetchPriority = 'high'
      }
      if (onMeasure && !entry.onLoaded) {
        entry.onLoaded = (img) => {
          if (cache.current.get(key)?.img === img) onMeasure(n, img.naturalWidth, img.naturalHeight)
        }
        // Switching from single to double can reuse an already decoded page.
        if (entry.decoded) entry.onLoaded(entry.img)
      }
      return entry
    }
    const active = pages.map((n) => ensure(n, 'high'))
    for (const n of lookahead(first, last, total, preload)) {
      if (!manifest[n - 1]?.original_only) ensure(n, 'low')
    }
    for (const key of cache.current.keys()) if (!keep.has(key)) cache.current.delete(key)

    const failed = active.findIndex((entry) => entry.failed)
    if (failed === -1 && !active.every((entry) => entry.decoded)) {
      // Measurements and readiness may be batched by React. Recheck the latest
      // plan in layout rather than committing a stale pair from this promise.
      let cancelled = false
      const ready = () => {
        if (!cancelled) recheck()
      }
      void Promise.all(active.map((entry) => entry.ready)).then(ready, ready)
      return () => {
        cancelled = true
      }
    }
    if (failed !== -1) setBroken(pageURL(pages[failed]))
    // Lookahead measurements can rebuild the plan without changing this view.
    // Preserve its scroll position and already mounted images in that case.
    if (
      displayed.pages[0] !== first ||
      displayed.pages.at(-1) !== last ||
      displayed.retry !== retry
    ) {
      if (failed === -1) setBroken('')
      setDisplayed({ pages, retry })
    }
  }, [
    pages,
    retry,
    displayed,
    first,
    last,
    total,
    manifest,
    pageURL,
    preload,
    onMeasure,
    decodeVersion,
  ])
  const alignPage = useCallback(() => {
    const s = stage.current
    if (s) s.scrollLeft = fit === 'original' && rtl ? s.scrollWidth - s.clientWidth : 0
  }, [fit, rtl])
  useLayoutEffect(() => {
    if (stage.current) stage.current.scrollTop = 0
    alignPage()
  }, [alignPage, displayed])
  return (
    <>
      <div
        ref={stage}
        className={'stage fit-' + fit}
        onTouchStart={(e) => {
          const s = e.currentTarget
          touch.current =
            !settingsOpen &&
            s.scrollWidth <= s.clientWidth &&
            !s.scrollLeft &&
            e.touches.length === 1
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
          if (
            settingsOpen ||
            fit !== 'height' ||
            e.ctrlKey ||
            !e.deltaY ||
            Math.abs(e.deltaX) > Math.abs(e.deltaY)
          )
            return
          if (performance.now() - lastWheel.current >= 180) {
            lastWheel.current = performance.now()
            move(e.deltaY > 0)
          }
        }}
      >
        <div className="page-zones" inert={settingsOpen}>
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
          {displayed.pages.map((n) => {
            const url = pageURL(n)
            return (
              <img
                key={url + ':' + displayed.retry}
                alt={t('reader.page', { page: n })}
                decoding="sync"
                src={url}
                style={{ '--share': 100 / displayed.pages.length + '%' } as CSSProperties}
                onLoad={({ currentTarget: img }) => {
                  onMeasure?.(n, img.naturalWidth, img.naturalHeight)
                  if (fit === 'original' && rtl) alignPage()
                }}
                onError={() => setBroken(url)}
              />
            )
          })}
        </div>
      </div>
      {pages.some((n) => pageURL(n) === broken) && (
        <div className="image-error">
          {t('reader.imageError')}{' '}
          <button
            className="icon-btn"
            title={t('common.retry')}
            aria-label={t('common.retry')}
            onClick={() => {
              cache.current.delete(broken)
              setBroken('')
              setRetry((n) => n + 1)
            }}
          >
            <Refresh />
          </button>
        </div>
      )}
    </>
  )
}
