import type { Label } from '../api/types'

export type TagColors = Record<string, string>

// Only overrides are persisted, so new defaults also reach existing accounts.
export const DEFAULT_TAG_COLORS: Readonly<TagColors> = {
  artist: '#8654cc',
  group: '#5865ce',
  parody: '#c27a18',
  character: '#ca526c',
  female: '#cb438b',
  male: '#377bd4',
  mixed: '#a349aa',
  language: '#0b9488',
  category: '#568d36',
  reclass: '#b05c38',
  series: '#9761a8',
  source: '#1784aa',
  misc: '#847465',
  other: '#64748b',
  rating: '#d24d41',
  date_added: '#577e87',
  timestamp: '#577e87',
}

// Leave room for the other UI and reader settings in the 32 KiB preferences PUT.
// 96 overrides, including JSON escaping and jsonb spacing, take less than 14 KiB.
export const maxTagColors = 96
export const maxTagColorKeyBytes = 128
const encoder = new TextEncoder()
const hexColor = /^#[0-9a-f]{6}$/i

function canonicalKey(raw: string) {
  const key = raw.normalize('NFKC').trim().toLowerCase()
  const colon = key.indexOf(':')
  if (colon < 0) return key
  const name = key.slice(colon + 1).trim()
  return name ? key.slice(0, colon).trim() + ':' + name : ''
}

export function normalizeTagColorKey(raw: string) {
  const key = canonicalKey(raw)
  if (
    !key ||
    /[\p{Cc}\p{Cs}]/u.test(key) ||
    Object.hasOwn(Object.prototype, key) ||
    key === 'prototype' ||
    encoder.encode(JSON.stringify(key)).length > maxTagColorKeyBytes + 2
  )
    return ''
  return key
}

export function normalizeTagColors(raw: unknown): TagColors {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const rules = new Map<string, string>()
  for (const [rawKey, color] of Object.entries(raw)) {
    if (typeof color !== 'string' || !hexColor.test(color)) continue
    const key = normalizeTagColorKey(rawKey)
    if (key) rules.set(key, color.toLowerCase())
    if (rules.size === maxTagColors) break
  }
  return Object.fromEntries(rules)
}

export function resolveTagColor(label: Pick<Label, 'normalized_key'>, tagColors: TagColors = {}) {
  const key = canonicalKey(label.normalized_key)
  const namespace = key.split(':', 1)[0]
  for (const match of [key, namespace]) {
    if (Object.hasOwn(tagColors, match) && hexColor.test(tagColors[match])) return tagColors[match]
    if (Object.hasOwn(DEFAULT_TAG_COLORS, match)) return DEFAULT_TAG_COLORS[match]
  }
  return DEFAULT_TAG_COLORS.other
}
