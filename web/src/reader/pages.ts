import { defaultPreloadPages, maxPreloadPages } from './settings.ts'

export function readerPreset(preset: 'original' | 'desktop', page?: { original_only?: boolean }) {
  return page?.original_only ? 'original' : preset
}

export function spread(page: number, total: number, double: boolean, cover: boolean) {
  if (!double || (cover && (page === 1 || page === total))) return [page]
  const base = cover ? 2 : 1,
    start = base + 2 * Math.floor((page - base) / 2)
  const lastInterior = cover ? total - 1 : total
  return start < lastInterior ? [start, start + 1] : [start]
}
export function lookahead(first: number, last: number, total: number, ahead = defaultPreloadPages) {
  const n = Number.isInteger(ahead)
    ? Math.max(0, Math.min(maxPreloadPages, ahead))
    : defaultPreloadPages
  if (n === 0) return []
  const next = Array.from({ length: n }, (_, i) => last + i + 1)
  return [...next, first - 1].filter((p) => p >= 1 && p <= total)
}
