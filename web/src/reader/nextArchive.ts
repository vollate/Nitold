import type { api } from '../api/client'
import type { Search } from '../api/types'
import {
  defaults,
  validLimit,
  validOrder,
  validSort,
  type CatalogOrder,
} from '../browser/display.ts'
import { catalogBack } from '../overview/pages.ts'

export function conjunction(q: string, filters: string[]) {
  return filters.length ? [...(q.trim() ? ['(' + q + ')'] : []), ...filters].join(' AND ') : q
}

function paramsOf(search: string) {
  return new URLSearchParams(search.startsWith('/') ? search.slice(1) : search)
}

export function parseCatalogParams(
  search: string,
  defaultLimit = defaults.perPage,
  ordering: CatalogOrder = defaults,
  allowCategoryOrder = true,
) {
  const params = paramsOf(search)
  const urlSort = params.get('sort'),
    urlOrder = params.get('order')
  const q = params.get('q') ?? '',
    active = params.get('category') ?? '',
    library_id = params.get('library_id') || undefined,
    sort = validSort(urlSort) ? urlSort : ordering.sort,
    order = validOrder(urlOrder) ? urlOrder : ordering.order,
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
    allowCategoryOrder &&
    !!active &&
    !q &&
    !flags.length &&
    !validSort(urlSort) &&
    !validOrder(urlOrder)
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
  // Snapshot the actual search order without changing the return URL. Custom
  // category queues and older history entries have no ordering snapshot.
  ordering?: CatalogOrder
  // Catalog window boundaries, independent of how many duplicate rows were skipped.
  offset: number
  nextOffset?: number
  limit: number
  total: number
}
export type NextTarget = { next: QueueItem; back: string; queue: CatalogQueue }
export type PrevTarget = { prev: QueueItem; back: string; queue: CatalogQueue }

function record(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}
function count(v: unknown): v is number {
  return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0
}
export function catalogQueue(raw: unknown): CatalogQueue | null {
  if (!record(raw)) return null
  const { back, items, ordering, offset, nextOffset, limit, total } = raw
  if (
    back !== catalogBack(back) ||
    typeof back !== 'string' ||
    !Array.isArray(items) ||
    !items.length ||
    !validLimit(limit) ||
    !count(offset) ||
    (nextOffset !== undefined && (!count(nextOffset) || nextOffset <= offset)) ||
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
  return {
    back,
    items: rows,
    ...(record(ordering) &&
      validSort(ordering.sort) &&
      validOrder(ordering.order) && {
        ordering: { sort: ordering.sort, order: ordering.order },
      }),
    offset,
    limit,
    total,
    ...(nextOffset !== undefined && { nextOffset }),
  }
}

export function inQueueNext(queue: CatalogQueue | null, currentId: string): NextTarget | null {
  if (!queue) return null
  const idx = queue.items.findIndex((item) => item.id === currentId)
  return idx >= 0 && idx + 1 < queue.items.length
    ? { next: queue.items[idx + 1], back: queue.back, queue }
    : null
}

export function inQueuePrev(queue: CatalogQueue | null, currentId: string): PrevTarget | null {
  if (!queue) return null
  const idx = queue.items.findIndex((item) => item.id === currentId)
  return idx > 0 ? { prev: queue.items[idx - 1], back: queue.back, queue } : null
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

export type ArchiveLookup = Fetchers & {
  currentId: string
  libraryId: string
  back: string
  queue: CatalogQueue | null
  settings?: CatalogOrder & { perPage: number }
  signal?: AbortSignal
}

export function resolveNextArchive(opts: ArchiveLookup) {
  return resolveAdjacentArchive(opts, 1, inQueueNext)
}

export function resolvePrevArchive(opts: ArchiveLookup) {
  return resolveAdjacentArchive(opts, -1, inQueuePrev)
}

async function resolveAdjacentArchive<T>(
  opts: ArchiveLookup,
  step: 1 | -1,
  inQueue: (queue: CatalogQueue | null, currentId: string) => T | null,
): Promise<T | null> {
  const { currentId, libraryId, back, signal } = opts
  let queue = opts.queue
  const known = inQueue(queue, currentId)
  if (known) return known
  // A direct reader link has no catalog URL; scope its default list to this library.
  const scoped = (url: string) =>
    url === '/' ? '/?' + new URLSearchParams({ library_id: libraryId }) : url
  const fetchPage = (params: ReturnType<typeof parseCatalogParams>) =>
    fetchCatalogPage(params, opts, signal)
  const row = ({ id, title }: QueueItem) => ({ id, title })
  if (!queue || !queue.items.some((item) => item.id === currentId)) {
    if (back === '/' && !libraryId) return null
    const params = parseCatalogParams(scoped(back), opts.settings?.perPage, opts.settings)
    const res = await fetchPage(params)
    const items = res.items.map(row)
    if (!items.some((item) => item.id === currentId)) return null
    queue = {
      back,
      items,
      offset: params.offset,
      limit: params.limit,
      total: res.total,
      ...(!params.categoryOnly &&
        opts.settings && { ordering: { sort: params.sort, order: params.order } }),
    }
    const adjacent = inQueue(queue, currentId)
    if (adjacent) return adjacent
  }
  const { offset, limit, nextOffset = offset + limit } = queue
  if (step < 0 ? offset === 0 : nextOffset >= queue.total) return null
  const pageOffset = step < 0 ? Math.max(0, offset - limit) : nextOffset
  // Fetch with a temporary offset; back always points to the original catalog.
  const url = withCatalogOffset(scoped(queue.back), pageOffset, limit)
  const res = await fetchPage(
    parseCatalogParams(url, limit, queue.ordering ?? opts.settings, !queue.ordering),
  )
  const seen = new Set(queue.items.map((item) => item.id))
  const items = res.items.filter((item) => !seen.has(item.id)).map(row)
  if (!items.length) return null
  const merged = {
    ...queue,
    items: step < 0 ? [...items, ...queue.items] : [...queue.items, ...items],
    offset: step < 0 ? pageOffset : offset,
    nextOffset: step < 0 ? nextOffset : pageOffset + limit,
    total: res.total,
  }
  return inQueue(merged, currentId)
}
