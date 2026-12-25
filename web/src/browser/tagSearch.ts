import type { Label } from '../api/types'
import { validOrder, validSort } from './display.ts'

// Older cached responses can contain the internal Gate association.
export function isUserLabel(l: Label) {
  return !l.is_system && l.normalized_key !== ':untag'
}

export function labelTerm(l: Label) {
  if (l.normalized_key === ':untag') return 'untag'
  const [ns, ...parts] = l.normalized_key.split(':'),
    name = parts.join(':')
  const quote = (s: string) => '"' + s.replace(/["\\]/g, '\\$&') + '"'
  // A label namespace can also be a DSL keyword (notably pages: and read:).
  if (/^(title|category|pages|read|favorite|unread|new)$/i.test(ns) || /[\s(),"]|^-/.test(ns)) {
    return /[*?]/.test(l.normalized_key)
      ? '*' + quote(l.normalized_key)
      : quote(l.normalized_key) + '$'
  }
  return ns + ':' + (/[\s(),"\\$]/.test(name) ? quote(name) : name)
}

export function tagSearchHref(label: Label, fallbackLibrary?: string, back = '/'): string {
  // Keep explicit overrides, not the old query, category, filters or pagination.
  // Absent fields continue to follow the signed-in user's display preferences.
  const source = new URLSearchParams(back.slice(1))
  const libraryId = source.get('library_id') || fallbackLibrary
  const sort = source.get('sort'),
    order = source.get('order')
  const params = new URLSearchParams({ q: labelTerm(label) })
  if (libraryId) params.set('library_id', libraryId)
  if (validSort(sort)) params.set('sort', sort)
  if (validOrder(order)) params.set('order', order)
  return '/?' + params
}
