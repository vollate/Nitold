import type { ReadStatus } from '../api/types'

export interface LocalArchiveProgress {
  revision_id: string
  current_page: number
  furthest_page: number
  read_status: ReadStatus
  updated_at: number
}

type Entries = Record<string, LocalArchiveProgress>
const modeKey = (userId: string) => `nitold:local-progress-mode:${userId}`
const dataKey = (userId: string) => `nitold:local-progress:${userId}`
const changeEvent = 'nitold:local-progress-change'
const limit = 5000
// If storage is blocked/full, keep this session usable without falling back to cloud writes.
const volatile = new Map<string, string | null>()
function get(key: string) {
  if (volatile.has(key)) return volatile.get(key) ?? null
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}
function put(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
    volatile.delete(key)
  } catch {
    volatile.set(key, value)
  }
  if (typeof window !== 'undefined') window.dispatchEvent(new Event(changeEvent))
}
export function subscribeLocalProgress(notify: () => void) {
  window.addEventListener(changeEvent, notify)
  window.addEventListener('storage', notify)
  return () => {
    window.removeEventListener(changeEvent, notify)
    window.removeEventListener('storage', notify)
  }
}
export function isLocalProgressEnabled(userId: string) {
  return get(modeKey(userId)) === '1'
}
export function setLocalProgressEnabled(userId: string, enabled: boolean) {
  put(modeKey(userId), enabled ? '1' : null)
}
function valid(entry: LocalArchiveProgress | null) {
  return (
    entry &&
    typeof entry.revision_id === 'string' &&
    Number.isInteger(entry.current_page) &&
    Number.isInteger(entry.furthest_page) &&
    Number.isFinite(entry.updated_at) &&
    ['read', 'unread', 'in_progress'].includes(entry.read_status)
  )
}
// A stable, immutable snapshot for subscribers; never parse the map once per gallery card.
let cached: { userId: string; raw: string | null; entries: Entries } | undefined
export function readAllLocalProgress(userId: string): Entries {
  const raw = get(dataKey(userId))
  if (cached?.userId === userId && cached.raw === raw) return cached.entries
  const entries: Entries = Object.create(null)
  try {
    const parsed = raw && JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      for (const [key, entry] of Object.entries(parsed as Entries))
        if (valid(entry)) entries[key] = Object.freeze(entry)
    }
  } catch {
    /* Treat malformed storage as empty. */
  }
  cached = { userId, raw, entries: Object.freeze(entries) }
  return cached.entries
}
export function readLocalProgress(userId: string, archiveId: string): LocalArchiveProgress | null {
  return readAllLocalProgress(userId)[archiveId] ?? null
}
export function writeLocalProgress(userId: string, archiveId: string, entry: LocalArchiveProgress) {
  const entries = { ...readAllLocalProgress(userId), [archiveId]: entry }
  const ids = Object.keys(entries)
  if (ids.length > limit) {
    ids.sort((a, b) => entries[a].updated_at - entries[b].updated_at)
    for (const id of ids.slice(0, ids.length - limit)) delete entries[id]
  }
  put(dataKey(userId), JSON.stringify(entries))
}
export function clampLocalPage(page: number, total: number) {
  return Math.max(1, Math.min(Number.isFinite(page) ? Math.trunc(page) : 1, total))
}
function save(
  userId: string,
  archiveId: string,
  revisionId: string,
  page: number,
  furthest: number,
  status: ReadStatus,
) {
  const entry = {
    revision_id: revisionId,
    current_page: page,
    furthest_page: Math.max(page, furthest),
    read_status: status,
    updated_at: Date.now(),
  }
  writeLocalProgress(userId, archiveId, entry)
  return entry
}
export function updateLocalPage(
  userId: string,
  archiveId: string,
  revisionId: string,
  page: number,
  total: number,
): LocalArchiveProgress {
  const prev = readLocalProgress(userId, archiveId)
  const current = clampLocalPage(page, total)
  return save(
    userId,
    archiveId,
    revisionId,
    current,
    clampLocalPage(prev?.furthest_page ?? 1, total),
    current >= total ? 'read' : 'in_progress',
  )
}
export function markLocalReadStatus(
  userId: string,
  archiveId: string,
  revisionId: string,
  status: 'read' | 'unread',
  total: number,
): LocalArchiveProgress {
  // Marking changes status, not the reader's resume position.
  const prev = readLocalProgress(userId, archiveId)
  return save(
    userId,
    archiveId,
    revisionId,
    clampLocalPage(prev?.current_page ?? 1, total),
    clampLocalPage(prev?.furthest_page ?? 1, total),
    status,
  )
}
export function clearLocalProgress(userId: string) {
  put(dataKey(userId), null)
}
export function countLocalProgress(userId: string) {
  return Object.keys(readAllLocalProgress(userId)).length
}
