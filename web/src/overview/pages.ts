export const sliceSize = 30

export function sliceFor(page: number) {
  return Math.ceil(page / sliceSize)
}

export function sliceRange(slice: number, total: number) {
  return [(slice - 1) * sliceSize + 1, Math.min(slice * sliceSize, total)] as const
}

export function thumbnailPages(slice: number, total: number) {
  const [start, end] = sliceRange(slice, total)
  return Array.from({ length: end - start + 1 }, (_, i) => start + i)
}

export function requestedPage(search: string, total: number) {
  const raw = new URLSearchParams(search).get('page')
  if (!raw || !/^\d+$/.test(raw)) return null
  const n = Number(raw)
  return Number.isSafeInteger(n) && n >= 1 && n <= total ? n : null
}

// Overview links have exactly one encoded archive ID, never a relative path,
// query, fragment, or dot segment (including their percent-encoded forms).
export function returnTarget(from: unknown): string | null {
  if (typeof from !== 'string' || !/^\/archives\/(?:[\w.!~*'()-]|%[\da-fA-F]{2})+$/.test(from))
    return null
  try {
    const id = decodeURIComponent(from.slice('/archives/'.length))
    return id === '.' || id === '..' || /[\\/\x00-\x1f\x7f]/.test(id) ? null : from
  } catch {
    return null
  }
}

export function catalogBack(back: unknown): string {
  return typeof back === 'string' && back.startsWith('/?') ? back : '/'
}
