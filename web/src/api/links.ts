// Never hand the router an authority, an auth loop, or a path that normalizes into one.
export function safeNext(value: string | null): string {
  if (!value?.startsWith('/') || value.trimEnd() !== value || /[\\\x00-\x1f\x7f]/.test(value))
    return '/'
  try {
    const path = decodeURIComponent(value.split(/[?#]/, 1)[0])
    if (/^\/\/|[\\\x00-\x1f\x7f]|(?:^|\/)\.{1,2}(?:\/|$)|^\/(?:login|register)(?:\/|$)/i.test(path))
      return '/'
    return value
  } catch {
    return '/'
  }
}

export const inviteLink = (origin: string, token: string) =>
  `${origin}/register?token=${encodeURIComponent(token)}`

export const jobLink = (id: string) => `/settings?tab=jobs&job=${encodeURIComponent(id)}`

export function externalSource(value: string | null): string | null {
  if (!value) return null
  try {
    const url = new URL(value)
    return ['http:', 'https:'].includes(url.protocol) ? url.href : null
  } catch {
    return null
  }
}
