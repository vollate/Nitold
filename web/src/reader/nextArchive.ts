import type { api } from '../api/client'
import type { Search, Sort } from '../api/types'
import { defaults, validLimit } from '../browser/display.ts'
import { catalogBack } from '../overview/pages.ts'

export const catalogSorts: Sort[] = [
  'last_read_at',
  'updated_at',
  'created_at',
  'title',
  'page_count',
]

export function conjunction(q: string, filters: string[]) {
  return filters.length ? [...(q.trim() ? ['(' + q + ')'] : []), ...filters].join(' AND ') : q
}

function paramsOf(search: string) {
  return new URLSearchParams(search.startsWith('/') ? search.slice(1) : search)
}

export function parseCatalogParams(search: string, defaultLimit = defaults.perPage) {
  const params = paramsOf(search)
  const q = params.get('q') ?? '',
    active = params.get('category') ?? '',
    library_id = params.get('library_id') || undefined,
    sort = catalogSorts.find((s) => s === params.get('sort')) ?? 'updated_at',
    order = params.get('order') === 'asc' ? 'asc' : 'desc',
    newOnly = params.get('newonly') === '1',
    untagged = params.get('untaggedonly') === '1',
    favoritesOnly = params.get('favonly') === '1'
  const n = Number(params.get('limit')),
    limit = validLimit(n) ? n : defaultLimit,
    raw = Number(params.get('offset')),
    offset = Number.isSafeInteger(raw) && raw > 0 ? Math.floor(raw / limit) * limit : 0
  const flags = [
    ...(newOnly ? ['new:true'] : []),
    ...(untagged ? ['untag'] : []),
    ...(favoritesOnly ? ['favorite:true'] : []),
  ]
  const categoryOnly =
    !!active && !q && !flags.length && !params.has('sort') && !params.has('order')
  const searchParams: Search = {
    q: conjunction(q, [...flags, ...(active ? [`category:${JSON.stringify(active)}`] : [])]),
    library_id,
    sort,
    order,
    limit,
    offset,
  }
  return {
    q,
    active,
    library_id,
    sort,
    order,
    newOnly,
    untagged,
    favoritesOnly,
    flags,
    limit,
    offset,
    categoryOnly,
    searchParams,
  }
}

export function withCatalogOffset(back: string, offset: number, limit: number) {
  const params = paramsOf(back)
  params.set('offset', String(offset))
  params.set('limit', String(limit))
  return '/?' + params
}

export type QueueItem = { id: string; title: string }
export type CatalogQueue = {
  back: string
  items: QueueItem[]
  offset: number
  limit: number
  total: number
}
export type NextTarget = { next: QueueItem; back: string; queue: CatalogQueue }

function record(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}
function count(v: unknown): v is number {
  return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0
}
export function catalogQueue(raw: unknown): CatalogQueue | null {
  if (!record(raw)) return null
  const { back, items, offset, limit, total } = raw
  if (
    back !== catalogBack(back) ||
    typeof back !== 'string' ||
    !Array.isArray(items) ||
    !items.length ||
    !validLimit(limit) ||
    !count(offset) ||
    !count(total)
  )
    return null
  const rows: QueueItem[] = []
  for (const item of items) {
    if (
      !record(item) ||
      typeof item.id !== 'string' ||
      !item.id.trim() ||
      typeof item.title !== 'string' ||
      !item.title.trim()
    )
      return null
    rows.push({ id: item.id, title: item.title })
  }
  return { back, items: rows, offset, limit, total }
}

export function inQueueNext(queue: CatalogQueue | null, currentId: string): NextTarget | null {
  if (!queue) return null
  const idx = queue.items.findIndex((item) => item.id === currentId)
  return idx >= 0 && idx + 1 < queue.items.length
    ? { next: queue.items[idx + 1], back: queue.back, queue }
    : null
}

type Fetchers = {
  fetchArchives: typeof api.archives
  fetchCategoryArchives: typeof api.listCategoryArchives
}
export function fetchCatalogPage(
  params: ReturnType<typeof parseCatalogParams>,
  fetchers: Fetchers,
  signal?: AbortSignal,
) {
  const { active, categoryOnly, searchParams, offset, limit } = params
  return categoryOnly
    ? fetchers.fetchCategoryArchives(active, { offset, limit }, signal)
    : fetchers.fetchArchives(searchParams, signal)
}

export async function resolveNextArchive(
  opts: Fetchers & {
    currentId: string
    libraryId: string
    back: string
    queue: CatalogQueue | null
    signal?: AbortSignal
  },
): Promise<NextTarget | null> {
  const { currentId, libraryId, back, signal } = opts
  let queue = opts.queue
  const known = inQueueNext(queue, currentId)
  if (known) return known
  // A direct reader link has no catalog URL; scope its default list to this library.
  const scoped = (url: string) =>
    url === '/' ? '/?' + new URLSearchParams({ library_id: libraryId }) : url
  const fetchPage = (params: ReturnType<typeof parseCatalogParams>) =>
    fetchCatalogPage(params, opts, signal)
  const row = ({ id, title }: QueueItem) => ({ id, title })
  if (!queue || !queue.items.some((item) => item.id === currentId)) {
    if (back === '/' && !libraryId) return null
    const params = parseCatalogParams(scoped(back))
    const res = await fetchPage(params)
    const items = res.items.map(row)
    if (!items.some((item) => item.id === currentId)) return null
    queue = { back, items, offset: params.offset, limit: params.limit, total: res.total }
    const next = inQueueNext(queue, currentId)
    if (next) return next
  }
  if (queue.offset + queue.items.length >= queue.total) return null
  const offset = queue.offset + queue.limit,
    limit = queue.limit
  const nextBack = withCatalogOffset(scoped(queue.back), offset, limit)
  const res = await fetchPage(parseCatalogParams(nextBack, limit))
  const seen = new Set(queue.items.map((item) => item.id))
  const items = res.items.filter((item) => !seen.has(item.id)).map(row)
  if (!items.length) return null
  return {
    next: items[0],
    back: nextBack,
    queue: { back: nextBack, items, offset, limit, total: res.total },
  }
}
