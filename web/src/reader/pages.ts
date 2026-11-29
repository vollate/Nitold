export function spread(page: number, total: number, double: boolean, cover: boolean) {
  if (!double || (cover && page === 1)) return [page]
  const base = cover ? 2 : 1,
    start = base + 2 * Math.floor((page - base) / 2)
  return start < total ? [start, start + 1] : [start]
}
export function lookahead(first: number, last: number, total: number) {
  return [last + 1, last + 2, last + 3, first - 1].filter((n) => n >= 1 && n <= total)
}
