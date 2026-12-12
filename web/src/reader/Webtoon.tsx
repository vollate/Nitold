import {
  useLayoutEffect,
  useRef,
  useState,
  useImperativeHandle,
  type CSSProperties,
  type Ref,
} from 'react'
import { Link } from 'react-router-dom'
import { media } from '../api/client'
import type { ArchiveDetail } from '../api/types'

import { readerPreset } from './pages'
import { useI18n } from '../i18n'
import { ArrowLeft, BookNext, Refresh } from '../ui/Icons'

export interface StripHandle {
  jump(page: number): void
  scrollStep(direction: 1 | -1): boolean
}

function StripImage({ url, alt, style }: { url: string; alt: string; style?: CSSProperties }) {
  const { t } = useI18n()
  const img = useRef<HTMLImageElement>(null)
  const [failed, setFailed] = useState(false)
  const retryLabel = failed
    ? `${alt} · ${t('reader.imageError')} · ${t('common.retry')}`
    : undefined
  return (
    <>
      <img
        ref={img}
        alt={alt}
        decoding="async"
        data-url={url}
        style={style}
        onLoad={() => setFailed(false)}
        onError={() => setFailed(true)}
      />
      {failed && (
        <div className="strip-error" style={style}>
          <button
            className="icon-btn"
            title={retryLabel}
            aria-label={retryLabel}
            onClick={() => {
              setFailed(false)
              img.current!.src = url
            }}
          >
            <Refresh />
          </button>
        </div>
      )}
    </>
  )
}
export default function Webtoon({
  archive,
  preset,
  preload,
  fit,
  initialPage,
  onPage,
  handle,
  nextState,
  maxWidth,
  back = '/',
}: {
  archive: ArchiveDetail
  preset: 'original' | 'desktop'
  preload: number
  fit: 'height' | 'width' | 'original'
  initialPage: number
  onPage: (page: number) => void
  handle: Ref<StripHandle>
  nextState: 'loading' | 'none' | { title: string; open: () => void; busy?: boolean }
  maxWidth?: string
  back?: string
}) {
  const { t } = useI18n()
  const root = useRef<HTMLDivElement>(null),
    currentPageRef = useRef(initialPage),
    ratio = useRef(0),
    programmed = useRef(-1),
    pageNodes = useRef<NodeListOf<HTMLElement> | null>(null)
  const jump = (n: number, fraction = 0) => {
    const r = root.current,
      p = r?.querySelector<HTMLElement>(`[data-page="${n}"]`)
    if (r && p) {
      currentPageRef.current = n
      ratio.current = fraction
      r.scrollTop = p.offsetTop + fraction * p.offsetHeight
      programmed.current = r.scrollTop
    }
  }
  useImperativeHandle(
    handle,
    () => ({
      jump,
      scrollStep(direction) {
        const r = root.current
        // Shift+Space should leave the work only when already at the top,
        // not halfway through a tall first page.
        if (!r || (direction < 0 && r.scrollTop <= 0)) return false
        r.scrollBy({
          top: direction * r.clientHeight * 0.85,
          behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth',
        })
        return true
      },
    }),
    [],
  )
  useLayoutEffect(() => {
    // Fullscreen changes the strip geometry, especially for height-fitted pages.
    const restore = () => jump(currentPageRef.current, ratio.current)
    restore()
    const resize = new ResizeObserver(restore)
    resize.observe(root.current!)
    return () => resize.disconnect()
  }, [fit, maxWidth])
  useLayoutEffect(() => {
    pageNodes.current = root.current!.querySelectorAll('[data-page]')
    const margin = preload <= 0 ? 0 : Math.min(6000, preload * 200)
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries)
          if (entry.isIntersecting) {
            const img = entry.target as HTMLImageElement
            img.src = img.dataset.url!
            observer.unobserve(img)
          }
      },
      { root: root.current, rootMargin: `${margin}px 0px` },
    )
    root
      .current!.querySelectorAll('img[data-url]:not([src])')
      .forEach((img) => observer.observe(img))
    return () => observer.disconnect()
  }, [archive.pages, preset, preload])
  return (
    <div
      className={`stage webtoon gap-0 fit-${fit}`}
      ref={root}
      style={{ '--webtoon-max-w': maxWidth === 'auto' ? undefined : maxWidth } as CSSProperties}
      onScroll={(e) => {
        const r = e.currentTarget
        if (r.scrollTop === programmed.current) return
        programmed.current = -1
        // Track by vertical position: horizontal panning can leave a narrow page offscreen.
        const pages = pageNodes.current
        if (!pages) return
        let lo = 0,
          hi = pages.length - 1
        if (hi < 0) return
        while (lo < hi) {
          const mid = Math.ceil((lo + hi) / 2)
          if (pages[mid].offsetTop <= r.scrollTop) lo = mid
          else hi = mid - 1
        }
        currentPageRef.current = Number(pages[lo].dataset.page)
        ratio.current = Math.min(
          1,
          Math.max(0, (r.scrollTop - pages[lo].offsetTop) / (pages[lo].offsetHeight || 1)),
        )
        onPage(currentPageRef.current)
      }}
    >
      {archive.pages.map((p, i) => {
        const probed = p.width > 0 && p.height > 0
        const tiles = probed && !p.original_only ? p.tiles : undefined
        const tileURL = (i: number) =>
          media.tile(
            archive.id,
            archive.active_revision_id,
            p.page_no,
            i,
            'auto',
            preset === 'desktop' ? 1600 : undefined,
          )
        const frame = (
          <div
            key={p.page_no}
            data-page={p.page_no}
            className={`strip-page${!probed ? ' strip-unprobed' : tiles?.length ? ' strip-tiled' : ''}`}
            style={
              probed
                ? ({
                    aspectRatio: `${p.width}/${p.height}`,
                    '--w': String(p.width),
                    '--h': String(p.height),
                    ...(tiles?.length && {
                      '--tile-h': String(Math.max(...tiles.map((t) => t.height))),
                    }),
                  } as CSSProperties)
                : undefined
            }
          >
            {tiles?.length ? (
              tiles.map((tile) => (
                <StripImage
                  key={tileURL(tile.index)}
                  alt={t('reader.tile', { page: p.page_no, tile: tile.index + 1 })}
                  url={tileURL(tile.index)}
                  style={{
                    left: `${(100 * tile.x) / p.width}%`,
                    top: `${(100 * tile.y) / p.height}%`,
                    width: `${(100 * tile.width) / p.width}%`,
                    height: `${(100 * tile.height) / p.height}%`,
                  }}
                />
              ))
            ) : (
              <StripImage
                key={readerPreset(preset, p)}
                alt={t('reader.page', { page: p.page_no })}
                url={media.page(
                  archive.id,
                  archive.active_revision_id,
                  p.page_no,
                  readerPreset(preset, p),
                )}
              />
            )}
          </div>
        )
        if (i < archive.pages.length - 1) return frame
        return (
          <div key={p.page_no} className="webtoon-tail">
            {frame}
            <footer className="webtoon-end">
              <strong>{t('reader.endOfWork')}</strong>
              {typeof nextState === 'object' ? (
                <button
                  className="primary reader-next-archive"
                  onClick={nextState.open}
                  disabled={nextState.busy}
                  title={t('reader.nextArchiveTitle', { title: nextState.title })}
                  aria-label={t('reader.nextArchiveTitle', { title: nextState.title })}
                >
                  <BookNext /> {t('reader.nextArchive')}
                </button>
              ) : (
                <small>{t(nextState === 'loading' ? 'common.loading' : 'reader.endOfList')}</small>
              )}
              <Link className="inline-flex items-center gap-1" to={back} replace>
                <ArrowLeft /> {t('reader.library')}
              </Link>
            </footer>
          </div>
        )
      })}
    </div>
  )
}
