// Treat nested expressions and quoted phrases as opaque. The server owns the
// DSL parser; quick filters only edit the outermost conjunction, never an OR arm.
export function filterTerms(query: string): string[] {
  let quoted = false,
    escaped = false,
    depth = 0,
    token = ''
  const tokens: string[] = []
  for (const c of query.trim()) {
    if (!quoted && depth === 0 && /\s/.test(c)) {
      if (token) tokens.push(token)
      token = ''
      continue
    }
    token += c
    if (escaped) escaped = false
    else if (quoted && c === '\\') escaped = true
    else if (c === '"') quoted = !quoted
    else if (!quoted && c === '(') depth++
    else if (!quoted && c === ')') depth--
  }
  if (token) tokens.push(token)
  if (tokens.some((t) => /^(OR|NOT)$/i.test(t))) return [`(${query.trim()})`]
  return tokens.filter((t) => !/^AND$/i.test(t))
}
export function toggleFilter(terms: string[], term: string) {
  const opposite = term.startsWith('-') ? term.slice(1) : '-' + term
  return (
    terms.includes(term)
      ? terms.filter((t) => t !== term)
      : [...terms.filter((t) => t !== opposite), term]
  ).join(' ')
}
