import type { Archive, ArchivePatch, Label } from '../api/types'

export type MetadataDraft = {
  title?: string
  description?: string
  addLabels?: string[]
  removeLabels?: string[]
}

// ParseLabel splits before normalizing, and only at the first ASCII colon.
function fold(value: string) {
  return value.normalize('NFKC').trim().toLowerCase().replaceAll('ß', 'ss').replaceAll('ς', 'σ')
}

export function labelKey(raw: string) {
  const colon = raw.indexOf(':')
  return (colon < 0 ? '' : fold(raw.slice(0, colon))) + ':' + fold(raw.slice(colon + 1))
}

function has(labels: string[] | undefined, key: string) {
  return labels?.some((raw) => labelKey(raw) === key)
}

export function editLabel(labels: Label[], draft: MetadataDraft, raw: string, add: boolean) {
  const value = raw.trim(),
    key = labelKey(value)
  const existing = labels.find((l) => labelKey(l.normalized_key) === key)
  if (key === ':untag' || existing?.is_system) return 'system_label_immutable'
  if (!value) return draft
  const { addLabels = [], removeLabels = [] } = draft
  if (add) {
    if (has(removeLabels, key))
      return { ...draft, removeLabels: removeLabels.filter((v) => labelKey(v) !== key) }
    if (existing || has(addLabels, key)) return draft
    return { ...draft, addLabels: [...addLabels, value] }
  }
  if (has(addLabels, key))
    return { ...draft, addLabels: addLabels.filter((v) => labelKey(v) !== key) }
  if (!existing || has(removeLabels, key)) return draft
  return { ...draft, removeLabels: [...removeLabels, existing.normalized_key] }
}

// Discard only edits already reflected by the archive (e.g. after a plugin run).
export function pruneDraft(
  a: Pick<Archive, 'title' | 'description' | 'labels'>,
  draft: MetadataDraft,
) {
  let next = draft
  if (draft.title !== undefined && draft.title === a.title) {
    next = { ...next }
    delete next.title
  }
  if (draft.description === (a.description || '')) {
    next = { ...next }
    delete next.description
  }
  if (draft.addLabels?.length || draft.removeLabels?.length) {
    const keys = new Set((a.labels ?? []).map((l) => labelKey(l.normalized_key)))
    const addLabels = draft.addLabels?.filter((v) => !keys.has(labelKey(v)))
    const removeLabels = draft.removeLabels?.filter((v) => keys.has(labelKey(v)))
    if (
      addLabels?.length !== draft.addLabels?.length ||
      removeLabels?.length !== draft.removeLabels?.length
    )
      next = { ...next, addLabels, removeLabels }
  }
  return next
}

export function metadataPatch(
  a: Pick<Archive, 'title' | 'description'>,
  draft: MetadataDraft,
  showDescription: boolean,
) {
  const title = draft.title ?? a.title,
    description = draft.description ?? (a.description || '')
  const titleDirty = title !== a.title
  const descDirty = showDescription && description !== (a.description || '')
  const tagsDirty = !!(draft.addLabels?.length || draft.removeLabels?.length)
  const patch: ArchivePatch = {}
  if (titleDirty && title.trim()) patch.title = title.trim()
  if (descDirty) patch.description = description
  if (draft.addLabels?.length) patch.add_labels = draft.addLabels
  if (draft.removeLabels?.length) patch.remove_labels = draft.removeLabels
  return { title, description, dirty: titleDirty || descDirty || tagsDirty, patch }
}

// Deltas are relative to the pre-request archive. Undoing a sent change while
// waiting for the response requires the *opposite* delta against the new base.
export function reconcileDraft(
  current: MetadataDraft,
  snapshot: MetadataDraft,
  sent: ArchivePatch,
) {
  const next = { ...current }
  if (sent.title !== undefined && current.title === snapshot.title) delete next.title
  if (sent.description !== undefined && current.description === snapshot.description)
    delete next.description
  const added = new Set(sent.add_labels?.map(labelKey))
  const removed = new Set(sent.remove_labels?.map(labelKey))
  const add = current.addLabels?.filter((v) => !added.has(labelKey(v))) ?? []
  const remove = current.removeLabels?.filter((v) => !removed.has(labelKey(v))) ?? []
  for (const key of added) if (!has(current.addLabels, key)) remove.push(key)
  for (const key of removed) if (!has(current.removeLabels, key)) add.push(key)
  if (add.length) next.addLabels = add
  else delete next.addLabels
  if (remove.length) next.removeLabels = remove
  else delete next.removeLabels
  return next
}
