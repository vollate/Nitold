import { useLayoutEffect, useRef, useImperativeHandle, type CSSProperties, type Ref } from 'react'
import { media } from '../api/client'
import type { ArchiveDetail } from '../api/types'

import { useI18n } from '../i18n'

export interface StripHandle {
  jump(page: number): void
}
export default function Webtoon({
  archive,
  preset,
  fit,
  initialPage,
  onPage,
  handle,
}: {
  archive: ArchiveDetail
  preset: 'original' | 'desktop'
  fit: 'height' | 'width' | 'original'
  initialPage: number
  onPage: (page: number) => void
  handle: Ref<StripHandle>
}) {
  const { t } = useI18n()
  const root = useRef<HTMLDivElement>(null),
    currentPageRef = useRef(initialPage),
    programmed = useRef(-1)
  const jump = (n: number) => {
    const r = root.current,
      p = r?.querySelector<HTMLElement>(`[data-page="${n}"]`)
    if (r && p) {
      currentPageRef.current = n
      r.scrollTop = p.offsetTop
      programmed.current = r.scrollTop
    }
  }
  useImperativeHandle(handle, () => ({ jump }), [])
  useLayoutEffect(() => {
    jump(currentPageRef.current)
  }, [fit])
  useLayoutEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries)
          if (entry.isIntersecting) {
            const img = entry.target as HTMLImageElement
            img.src = img.dataset.url!
            observer.unobserve(img)
          }
      },
      { root: root.current, rootMargin: '600px 0px' },
    )
    root.current!.querySelectorAll('img[data-url]').forEach((img) => observer.observe(img))
    return () => observer.disconnect()
  }, [archive.pages, preset])
  return (
    <div
      className={`stage webtoon gap-0 fit-${fit}`}
      ref={root}
      onScroll={(e) => {
        const r = e.currentTarget
        if (r.scrollTop === programmed.current) return
        programmed.current = -1
        // Track by vertical position: horizontal panning can leave a narrow page offscreen.
        const pages = r.children as HTMLCollectionOf<HTMLElement>
        let lo = 0,
          hi = pages.length - 1
        if (hi < 0) return
        while (lo < hi) {
          const mid = Math.ceil((lo + hi) / 2)
          if (pages[mid].offsetTop <= r.scrollTop) lo = mid
          else hi = mid - 1
        }
        currentPageRef.current = Number(pages[lo].dataset.page)
        onPage(currentPageRef.current)
      }}
    >
      {archive.pages.map((p) => {
        const probed = p.width > 0 && p.height > 0
        const tiles = probed ? p.tiles : undefined
        const tileURL = (i: number) =>
          media.tile(
            archive.id,
            archive.active_revision_id,
            p.page_no,
            i,
            'auto',
            preset === 'desktop' ? 1600 : undefined,
          )
        return (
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
                <img
                  key={tile.index}
                  alt={t('reader.tile', { page: p.page_no, tile: tile.index + 1 })}
                  decoding="async"
                  data-url={tileURL(tile.index)}
                  style={{
                    left: `${(100 * tile.x) / p.width}%`,
                    top: `${(100 * tile.y) / p.height}%`,
                    width: `${(100 * tile.width) / p.width}%`,
                    height: `${(100 * tile.height) / p.height}%`,
                  }}
                />
              ))
            ) : (
              <img
                alt={t('reader.page', { page: p.page_no })}
                decoding="async"
                data-url={media.page(archive.id, archive.active_revision_id, p.page_no, preset)}
              />
            )}
          </div>
        )
      })}
    </div>
  )
}
