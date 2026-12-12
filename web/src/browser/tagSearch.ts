import type { Label } from '../api/types'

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

export function tagSearchHref(label: Label, libraryId?: string): string {
  const params = new URLSearchParams({ q: labelTerm(label) })
  if (libraryId) params.set('library_id', libraryId)
  return '/?' + params
}
