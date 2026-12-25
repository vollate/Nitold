import type { Label, Search, Sort } from '../api/types'
import { normalizeTagColors, type TagColors } from './tagColors.ts'

export const catalogSorts: Sort[] = [
  'last_read_at',
  'updated_at',
  'created_at',
  'title',
  'page_count',
  'random',
]
export type CatalogOrder = Pick<Search, 'sort' | 'order'>
export function validSort(value: unknown): value is Sort {
  return catalogSorts.some((sort) => sort === value)
}
export function validOrder(value: unknown): value is Search['order'] {
  return value === 'asc' || value === 'desc'
}

export const defaultPriority = [
  'artist',
  'group',
  'parody',
  'character',
  'language',
  'category',
  'female',
  'male',
  'mixed',
  'other',
]
export const pageSizes = [12, 24, 36, 48, 72, 96]
export const columnOptions = [0, 1, 2, 3, 4, 5, 6, 8] as const
export const maxColumns = 8
export const maxCardTags = 8
export const viewModes = ['minimal', 'compact', 'extended', 'thumbnail'] as const
export type ViewMode = (typeof viewModes)[number]
export const completedReopenModes = ['ask', 'restart', 'stay'] as const
export type CompletedReopen = (typeof completedReopenModes)[number]
export const defaults = {
  viewMode: 'thumbnail' as ViewMode,
  priority: defaultPriority,
  tagColors: {} as TagColors,
  maxTags: 3,
  hideTime: true,
  autoSaveMetadata: false,
  completedReopen: 'ask' as CompletedReopen,
  sort: 'updated_at' as Sort,
  order: 'desc' as Search['order'],
  perPage: 24,
  columns: 0,
}
export type DisplaySettings = typeof defaults

export function namespaceOrder(names: unknown[]): string[] {
  return [
    ...new Set(
      names
        .filter((s): s is string => typeof s === 'string')
        .map((s) =>
          s
            .trim()
            .replace(/^:+|:+$/g, '')
            .trim()
            .toLowerCase(),
        )
        .filter((s) => s && s.length <= 128),
    ),
  ].slice(0, 128)
}
export function validLimit(n: unknown): n is number {
  return typeof n === 'number' && Number.isInteger(n) && n >= 1 && n <= 100
}
export function displaySettings(raw: unknown): DisplaySettings {
  const v = raw && typeof raw === 'object' ? (raw as Partial<DisplaySettings>) : {}
  return {
    viewMode: v.viewMode && viewModes.includes(v.viewMode) ? v.viewMode : defaults.viewMode,
    priority: Array.isArray(v.priority) ? namespaceOrder(v.priority) : defaultPriority,
    tagColors: normalizeTagColors(v.tagColors),
    maxTags:
      Number.isInteger(v.maxTags) && v.maxTags! >= 0 && v.maxTags! <= maxCardTags
        ? v.maxTags!
        : defaults.maxTags,
    hideTime: typeof v.hideTime === 'boolean' ? v.hideTime : defaults.hideTime,
    autoSaveMetadata: v.autoSaveMetadata === true,
    completedReopen:
      v.completedReopen && completedReopenModes.includes(v.completedReopen)
        ? v.completedReopen
        : defaults.completedReopen,
    sort: validSort(v.sort) ? v.sort : defaults.sort,
    order: validOrder(v.order) ? v.order : defaults.order,
    perPage: validLimit(v.perPage) ? v.perPage : defaults.perPage,
    columns:
      typeof v.columns === 'number' &&
      Number.isInteger(v.columns) &&
      v.columns >= 0 &&
      v.columns <= maxColumns
        ? v.columns
        : defaults.columns,
  }
}

export function cardLabels(labels: Label[], settings: DisplaySettings) {
  const ranks = new Map(settings.priority.map((ns, i) => [ns, i]))
  const ranked = labels
    .flatMap((label) => {
      const ns = label.normalized_key.split(':', 1)[0]
      const time = ns === 'timestamp' || ns === 'date_added'
      if (time && settings.hideTime) return []
      const rank = label.is_system ? ranks.size + 2 : (ranks.get(ns) ?? ranks.size + Number(time))
      return [{ label, rank }]
    })
    .sort((a, b) => a.rank - b.rank)
    .map((item) => item.label)
  return { visible: ranked.slice(0, settings.maxTags), rest: ranked.slice(settings.maxTags) }
}

// A single missing page is always shown as a number rather than an ellipsis.
export function pageNumbers(current: number, end: number): (number | '…')[] {
  if (end <= 9) return Array.from({ length: end }, (_, i) => i + 1)
  const start = Math.max(2, Math.min(current - 2, end - 5))
  const stop = Math.min(end - 1, Math.max(current + 2, 6))
  return [
    1,
    ...(start === 3 ? [2] : start > 2 ? ['…' as const] : []),
    ...Array.from({ length: stop - start + 1 }, (_, i) => start + i),
    ...(stop === end - 2 ? [end - 1] : stop < end - 1 ? ['…' as const] : []),
    end,
  ]
}

export function jumpPage(input: string, end: number) {
  return /^-?\d+$/.test(input.trim()) ? Math.min(end, Math.max(1, Number(input))) : null
}
