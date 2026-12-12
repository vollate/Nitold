import type { Archive } from '../api/types'
import type { parseCatalogParams } from '../reader/nextArchive'
import { isUserLabel } from './tagSearch.ts'

export function selectionScope(
  catalog: ReturnType<typeof parseCatalogParams>,
  requestedQuery: string,
) {
  const { library_id, active, q, flags } = catalog
  // Rows may still belong to the debounced query while the search box is changing.
  return JSON.stringify([library_id, active, q, requestedQuery, flags])
}

export type Selected = Pick<
  Archive,
  'id' | 'library_id' | 'can_manage' | 'labels' | 'title' | 'active_revision_id' | 'page_count'
>
export type Selection = Map<string, Selected>
export function selectItems(
  previous: Selection,
  items: Selected[],
  toggle = false,
): Selection | null {
  const next = new Map(previous)
  for (const a of items) {
    if (toggle && next.has(a.id)) next.delete(a.id)
    else
      next.set(a.id, {
        id: a.id,
        library_id: a.library_id,
        title: a.title,
        active_revision_id: a.active_revision_id,
        page_count: a.page_count,
        can_manage: a.can_manage,
        labels: a.labels ?? [],
      })
  }
  // Check the final set: inversion may remove items after adding others.
  return next.size <= 200 ? next : null
}
export function range<T extends { id: string }>(page: T[], anchor: string, id: string) {
  const to = page.findIndex((x) => x.id === id),
    from = page.findIndex((x) => x.id === anchor)
  if (to < 0) return []
  if (from < 0) return [page[to]]
  return page.slice(Math.min(from, to), Math.max(from, to) + 1)
}
export function byLibrary<T extends { id: string; library_id: string }>(items: T[]) {
  const groups = new Map<string, string[]>()
  for (const a of items) {
    if (!groups.has(a.library_id)) groups.set(a.library_id, [])
    groups.get(a.library_id)!.push(a.id)
  }
  return groups
}
export function commonLabels(items: Selected[]) {
  return (items[0]?.labels ?? []).filter(
    (l) => isUserLabel(l) && items.every((a) => a.labels.some((x) => x.id === l.id)),
  )
}
