import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { api, ApiError } from '../api/client'
import type { Preferences } from '../api/types'
import { en } from './locales/en'
import { ja } from './locales/ja'
import { zhCN } from './locales/zh-CN'
import { matchBrowserLocale, normalizeLocalePreference } from './detect'
import type { Locale, LocalePreference, MessageKey, MessageParams, Translate } from './types'

export type { Locale, LocalePreference, MessageKey, MessageParams, Translate } from './types'

const dictionaries: Record<Locale, Record<MessageKey, string>> = { en, 'zh-CN': zhCN, ja }

export function translate(locale: Locale, key: MessageKey, params?: MessageParams): string {
  const text = dictionaries[locale]?.[key] ?? en[key]
  return params
    ? text.replace(/{{(\w+)}}/g, (token, name: string) =>
        Object.hasOwn(params, name) ? String(params[name]) : token,
      )
    : text
}

function isMessageKey(key: string): key is MessageKey {
  return Object.hasOwn(en, key)
}

const statuses: Partial<Record<number, MessageKey>> = {
  400: 'errors.invalid_request',
  401: 'errors.unauthorized',
  403: 'errors.forbidden',
  404: 'errors.not_found',
  405: 'errors.method_not_allowed',
  409: 'errors.conflict',
  429: 'errors.rate_limited',
  503: 'errors.unavailable',
}

export function formatApiError(error: unknown, t: Translate): string {
  if (error && typeof error === 'object') {
    if ('code' in error && typeof error.code === 'string') {
      // The runner stores runtime_unavailable; the HTTP API prefixes it.
      const key =
        error.code === 'runtime_unavailable'
          ? 'errors.plugin_runtime_unavailable'
          : `errors.${error.code}`
      if (isMessageKey(key)) return t(key)
    }
    if ('status' in error && typeof error.status === 'number') {
      return t(statuses[error.status] ?? 'errors.http', { status: error.status })
    }
  }
  // Local validation can supply a message key. Never display raw browser/network errors.
  return typeof error === 'string' && isMessageKey(error) ? t(error) : t('errors.unknown')
}

/** Fetch a fresh snapshot for each merge, including the retry on optimistic lock conflict. */
export async function saveCloudLocale(
  preference: LocalePreference,
  signal?: AbortSignal,
): Promise<Preferences> {
  for (let attempt = 0; ; attempt++) {
    signal?.throwIfAborted()
    const base = await api.getPreferences()
    signal?.throwIfAborted()
    try {
      return await api.savePreferences({
        row_version: base.row_version,
        reader_settings: base.reader_settings,
        ui_settings: { ...base.ui_settings, locale: preference },
      })
    } catch (e) {
      if (attempt !== 0 || !(e instanceof ApiError && e.status === 409)) throw e
    }
  }
}

const storageKey = 'nitold.locale'
function stored(): LocalePreference {
  try {
    return normalizeLocalePreference(localStorage.getItem(storageKey))
  } catch {
    return 'auto'
  }
}
function browser(): Locale {
  if (typeof navigator === 'undefined') return 'en'
  return matchBrowserLocale(
    navigator.languages?.length ? navigator.languages : [navigator.language],
  )
}

type I18n = {
  locale: Locale
  preference: LocalePreference
  setPreference: (value: LocalePreference) => void
  t: Translate
  saveError: unknown
}
const Context = createContext<I18n | null>(null)

type ProviderProps = { children: ReactNode; userId?: string | null }

/** Supply userId only after authentication. Re-keying isolates accounts and pending writes. */
export function I18nProvider(props: ProviderProps) {
  return <SessionProvider key={props.userId ?? ''} {...props} />
}

function SessionProvider({ children, userId }: ProviderProps) {
  const [preference, setSelected] = useState(stored)
  const [browserLocale, setBrowserLocale] = useState(browser)
  const [saveError, setSaveError] = useState<unknown>(null)
  const sequence = useRef(0)
  const session = useRef<AbortController | null>(null)
  const writes = useRef(Promise.resolve())
  useEffect(() => {
    const controller = new AbortController()
    session.current = controller
    if (userId) {
      void api
        .getPreferences()
        .then((base) => {
          const cloud = normalizeLocalePreference(base.ui_settings?.locale)
          // An explicit local selection after mount wins over a slow initial GET.
          if (!controller.signal.aborted && !sequence.current && cloud !== 'auto')
            setSelected(cloud)
        })
        .catch(() => {
          /* Offline/unavailable: keep the local or browser preference. */
        })
    }
    const changed = () => setBrowserLocale(browser())
    window.addEventListener('languagechange', changed)
    return () => {
      controller.abort()
      window.removeEventListener('languagechange', changed)
    }
  }, [userId])

  const setPreference = useCallback(
    (value: LocalePreference) => {
      const version = ++sequence.current
      setSelected(value)
      setSaveError(null)
      try {
        localStorage.setItem(storageKey, value)
      } catch {
        /* memory-only */
      }
      const signal = session.current?.signal
      if (userId && signal) {
        // Do not let out-of-order responses persist an older choice last.
        writes.current = writes.current.then(async () => {
          if (signal.aborted || version !== sequence.current) return
          try {
            await saveCloudLocale(value, signal)
          } catch (e) {
            if (!signal.aborted && version === sequence.current) setSaveError(e)
          }
        })
      }
    },
    [userId],
  )

  const locale = preference === 'auto' ? browserLocale : preference
  useEffect(() => {
    document.documentElement.lang = locale
  }, [locale])
  const value = useMemo<I18n>(
    () => ({
      locale,
      preference,
      setPreference,
      t: (key, params) => translate(locale, key, params),
      saveError,
    }),
    [locale, preference, setPreference, saveError],
  )
  return <Context.Provider value={value}>{children}</Context.Provider>
}

export function useI18n(): I18n {
  const context = useContext(Context)
  if (!context) throw new Error('useI18n requires an I18nProvider')
  return context
}

export function LocaleSwitcher() {
  const { preference, setPreference, t, saveError } = useI18n()
  return (
    <>
      <span className="locale-control">
        <svg
          aria-hidden="true"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.8"
        >
          <circle cx="12" cy="12" r="9" />
          <ellipse cx="12" cy="12" rx="4" ry="9" />
          <path d="M3 12h18" />
        </svg>
        <select
          className="locale-switcher"
          aria-label={t('locale.label')}
          value={preference}
          onChange={(e) => setPreference(normalizeLocalePreference(e.target.value))}
        >
          {(['auto', 'en', 'zh-CN', 'ja'] as const).map((id) => (
            <option value={id} lang={id === 'auto' ? undefined : id} key={id}>
              {t(`locale.${id}`)}
            </option>
          ))}
        </select>
      </span>
      {saveError != null && (
        <small role="alert">
          {t('locale.saveFailed')} {formatApiError(saveError, t)}{' '}
          <button type="button" onClick={() => setPreference(preference)}>
            {t('common.retry')}
          </button>
        </small>
      )}
    </>
  )
}
