import { defaultPreloadPages, maxPreloadPages } from './settings.ts'

export function readerPreset(preset: 'original' | 'desktop', page?: { original_only?: boolean }) {
  return page?.original_only ? 'original' : preset
}

export function spread(page: number, total: number, double: boolean, cover: boolean) {
  if (!double || (cover && (page === 1 || page === total))) return [page]
  const base = cover ? 2 : 1,
    start = base + 2 * Math.floor((page - base) / 2)
  return start < total ? [start, start + 1] : [start]
}

export function nextSpreadPage(
  page: number,
  total: number,
  double: boolean,
  cover: boolean,
): number | null {
  const pages = spread(page, total, double, cover)
  const last = pages[pages.length - 1]
  if (last < total) return last + 1
  // An odd back cover belongs to both the final pair and its own solo view.
  if (double && cover && pages.length > 1 && last === total) return total
  return null
}

export function prevSpreadPage(
  page: number,
  total: number,
  double: boolean,
  cover: boolean,
): number | null {
  const first = spread(page, total, double, cover)[0]
  return first <= 1 ? null : spread(first - 1, total, double, cover)[0]
}

export function lookahead(first: number, last: number, total: number, ahead = defaultPreloadPages) {
  const n = Number.isInteger(ahead)
    ? Math.max(0, Math.min(maxPreloadPages, ahead))
    : defaultPreloadPages
  if (n === 0) return []
  const next = Array.from({ length: n }, (_, i) => last + i + 1)
  return [...next, first - 1].filter((p) => p >= 1 && p <= total)
}
