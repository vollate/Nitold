import type { AdminLabel } from '../api/types'

export function textFilter(query: string) {
  const needle = query.trim().toLowerCase()
  return (text: string) => text.toLowerCase().includes(needle)
}

// Search namespaces independently: a match on a tag's value shouldn't offer
// an unrelated (and much broader) namespace as a permission target.
export function targetOptions(labels: AdminLabel[], query: string, unnamed: string) {
  const matches = textFilter(query)
  const namespaces = new Map(labels.map((l) => [l.namespace_id, l.namespace || unnamed]))
  return {
    tags: labels.filter((l) => matches(l.normalized_key)),
    namespaces: [...namespaces].filter(([, name]) => matches(name)),
  }
}
