import { validOverrides, type ReaderSettings } from './settings.ts'

const cookieName = 'nitold_reader_device'

export function parseDeviceReaderSettings(cookieStr: string): Partial<ReaderSettings> {
  const prefix = cookieName + '='
  const cookie = cookieStr
    .split(';')
    .map((part) => part.trim())
    .find((part) => part.startsWith(prefix))
  if (!cookie) return {}
  try {
    const raw = JSON.parse(decodeURIComponent(cookie.slice(prefix.length)))
    return raw && typeof raw === 'object' && !Array.isArray(raw) ? validOverrides(raw) : {}
  } catch {
    return {}
  }
}

export function readDeviceReaderSettings(): Partial<ReaderSettings> {
  return parseDeviceReaderSettings(typeof document !== 'undefined' ? document.cookie : '')
}

export function formatDeviceReaderCookie(
  settings: Partial<ReaderSettings> | null,
  secure = false,
): string {
  const value =
    settings && Object.keys(settings).length
      ? encodeURIComponent(JSON.stringify(validOverrides(settings)))
      : ''
  return `${cookieName}=${value}; Path=/; Max-Age=${value ? 31536000 : 0}; SameSite=Lax${secure ? '; Secure' : ''}`
}

export function writeDeviceReaderSettings(
  settings: Partial<ReaderSettings>,
): Partial<ReaderSettings> {
  const valid = validOverrides(settings)
  document.cookie = formatDeviceReaderCookie(valid, location.protocol === 'https:')
  return valid
}

export function clearDeviceReaderSettings(): void {
  document.cookie = formatDeviceReaderCookie(null, location.protocol === 'https:')
}
