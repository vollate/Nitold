import { defaultPreloadPages, maxPreloadPages } from './settings.ts'

export function readerPreset(preset: 'original' | 'desktop', page?: { original_only?: boolean }) {
  return page?.original_only ? 'original' : preset
}

export interface PageSize {
  width: number
  height: number
}

const WIDE_MIN_RATIO = 1.15
const WIDE_RELATIVE_FACTOR = 1.45
const WIDE_STRONG_RATIO = 1.25

function ratio({ width = 0, height = 0 }: Partial<PageSize> = {}) {
  return width > 0 && height > 0 ? width / height : 0
}

// Return 1-based page numbers. Browser dimensions account for EXIF orientation
// and fill gaps left by best-effort probing; unknown pages can pair for now.
export function detectWidePages(
  total: number,
  manifest: readonly Partial<PageSize>[],
  measured?: ReadonlyMap<number, PageSize>,
): ReadonlySet<number> {
  const ratios = Array.from(
    { length: total },
    (_, i) => ratio(measured?.get(i + 1)) || ratio(manifest[i]),
  )
  const known = ratios.filter((r) => r > 0)
  let threshold = WIDE_MIN_RATIO
  if (known.length >= 3 || (known.length === total && total >= 2)) {
    // p35 still samples ordinary pages in a half-stitched book. The floor
    // tolerates near-square crops; the cap isolates even all-landscape books.
    known.sort((a, b) => a - b)
    const reference = known[Math.floor(known.length * 0.35)]
    threshold = Math.min(
      WIDE_STRONG_RATIO,
      Math.max(WIDE_MIN_RATIO, reference * WIDE_RELATIVE_FACTOR),
    )
  }
  const wide = new Set<number>()
  ratios.forEach((r, i) => {
    if (r >= threshold) wide.add(i + 1)
  })
  return wide
}

export interface SpreadPlan {
  spreads: number[][]
  indexByPage: Int32Array
}

export function buildSpreadPlan(
  total: number,
  double: boolean,
  cover: boolean,
  wide?: ReadonlySet<number>,
): SpreadPlan {
  const spreads: number[][] = []
  for (let p = 1; p <= total;) {
    // A wide page breaks pairing on both sides. Restart at the next page,
    // regardless of its parity in the original manifest.
    const pair = double && !(cover && p === 1) && p < total && !wide?.has(p) && !wide?.has(p + 1)
    spreads.push(pair ? [p, p + 1] : [p])
    p += pair ? 2 : 1
  }
  // Only a paired back cover needs a second, solo view. Direct jumps to
  // that page use its last occurrence, while turns visit both in order.
  if (cover && spreads.at(-1)?.length === 2) spreads.push([total])
  const indexByPage = new Int32Array(total + 1).fill(-1)
  spreads.forEach((pages, i) => {
    for (const page of pages) indexByPage[page] = i
  })
  return { spreads, indexByPage }
}

function spreadIndex(plan: SpreadPlan, page: number) {
  return plan.indexByPage[Math.min(plan.indexByPage.length - 1, Math.max(1, page))]
}

export function spreadAt(plan: SpreadPlan, page: number): number[] {
  return plan.spreads[spreadIndex(plan, page)] ?? [page]
}

export function nextSpreadAt(plan: SpreadPlan, page: number): number | null {
  return plan.spreads[spreadIndex(plan, page) + 1]?.[0] ?? null
}

export function prevSpreadAt(plan: SpreadPlan, page: number): number | null {
  return plan.spreads[spreadIndex(plan, page) - 1]?.[0] ?? null
}

export function spread(
  page: number,
  total: number,
  double: boolean,
  cover: boolean,
  wide?: ReadonlySet<number>,
) {
  return spreadAt(buildSpreadPlan(total, double, cover, wide), page)
}

export function nextSpreadPage(
  page: number,
  total: number,
  double: boolean,
  cover: boolean,
  wide?: ReadonlySet<number>,
): number | null {
  return nextSpreadAt(buildSpreadPlan(total, double, cover, wide), page)
}

export function prevSpreadPage(
  page: number,
  total: number,
  double: boolean,
  cover: boolean,
  wide?: ReadonlySet<number>,
): number | null {
  return prevSpreadAt(buildSpreadPlan(total, double, cover, wide), page)
}

export function lookahead(first: number, last: number, total: number, ahead = defaultPreloadPages) {
  const n = Number.isInteger(ahead)
    ? Math.max(0, Math.min(maxPreloadPages, ahead))
    : defaultPreloadPages
  if (n === 0) return []
  const next = Array.from({ length: n }, (_, i) => last + i + 1)
  return [...next, first - 1].filter((p) => p >= 1 && p <= total)
}
