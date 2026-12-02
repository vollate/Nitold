// Treat nested expressions and quoted phrases as opaque. The server owns the
// DSL parser; quick filters only edit the outermost conjunction, never an OR arm.
export function filterTerms(query: string): string[] {
  let quoted = false,
    escaped = false,
    depth = 0,
    token = ''
  const tokens: string[] = []
  for (const c of query.trim()) {
    if (!quoted && depth === 0 && /[\s,]/.test(c)) {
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
// Locate the complete term around the caret, without splitting quoted spaces,
// commas or escaped quotes. Offsets are DOM UTF-16 selection offsets.
export function editingTerm(q: string, caret: number) {
  let start = 0,
    end = q.length,
    quoted = false,
    escaped = false
  for (let i = 0; i < q.length; i++) {
    const c = q[i]
    if (escaped) escaped = false
    else if (quoted && c === '\\') escaped = true
    else if (c === '"') quoted = !quoted
    else if (!quoted && /[\s(),]/.test(c)) {
      if (i >= caret) {
        end = i
        break
      }
      start = i + 1
    }
  }
  const token = q.slice(start, caret)
  return {
    start,
    end,
    negative: token.startsWith('-'),
    prefix: token
      .replace(/^-/, '')
      .replace(/(^|:)"/, '$1')
      .replace(/"\$?$/, '')
      .replace(/\\(["\\])/g, '$1'),
  }
}

export function toggleFilter(terms: string[], term: string) {
  const opposite = term.startsWith('-') ? term.slice(1) : '-' + term
  return (
    terms.includes(term)
      ? terms.filter((t) => t !== term)
      : [...terms.filter((t) => t !== opposite), term]
  ).join(' ')
}
