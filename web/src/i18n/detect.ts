import type { Locale, LocalePreference } from './types'

// Preference values are exact application IDs, not browser language tags.
export function normalizeLocalePreference(raw: unknown): LocalePreference {
  return raw === 'en' || raw === 'zh-CN' || raw === 'ja' ? raw : 'auto'
}

export function matchBrowserLocale(languages: readonly string[] | undefined): Locale {
  for (const tag of languages ?? []) {
    const primary = tag.trim().toLowerCase().split('-', 1)[0]
    if (primary === 'zh') return 'zh-CN'
    if (primary === 'ja' || primary === 'en') return primary
  }
  return 'en'
}

export function resolveLocale(opts: {
  cloudPreference?: string | null
  storedPreference?: string | null
  browserLanguages?: readonly string[]
}): Locale {
  for (const raw of [opts.cloudPreference, opts.storedPreference]) {
    const pref = normalizeLocalePreference(raw)
    if (pref !== 'auto') return pref
  }
  return matchBrowserLocale(opts.browserLanguages)
}
