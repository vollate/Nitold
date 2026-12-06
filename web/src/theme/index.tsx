import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react'
import { api, ApiError } from '../api/client'
import { formatApiError, useI18n } from '../i18n'
import {
  normalizeThemePreference,
  resolveTheme,
  type ThemePreference,
  type ResolvedTheme,
} from './detect'

const storageKey = 'nitold.theme'
const media = '(prefers-color-scheme: dark)'
function stored(): ThemePreference {
  try {
    return normalizeThemePreference(localStorage.getItem(storageKey))
  } catch {
    return 'system'
  }
}
function remember(value: ThemePreference) {
  try {
    localStorage.setItem(storageKey, value)
  } catch {
    /* memory only */
  }
}
function systemDark() {
  return window.matchMedia(media).matches
}
function subscribe(changed: () => void) {
  const query = window.matchMedia(media)
  query.addEventListener('change', changed)
  return () => query.removeEventListener('change', changed)
}
const noSubscription = () => () => {}

export async function saveCloudTheme(theme: ThemePreference, signal?: AbortSignal) {
  for (let retries = 0; ; retries++) {
    signal?.throwIfAborted()
    const base = await api.getPreferences()
    signal?.throwIfAborted()
    try {
      return await api.savePreferences(
        {
          row_version: base.row_version,
          reader_settings: base.reader_settings,
          ui_settings: { ...base.ui_settings, theme },
        },
        false,
        signal,
      )
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 409) || retries >= 3) throw e
    }
  }
}

type Theme = {
  preference: ThemePreference
  resolved: ResolvedTheme
  setPreference: (value: ThemePreference) => void
  saveError: unknown
}
const Context = createContext<Theme | null>(null)
type Props = { children: ReactNode; userId?: string | null }
export function ThemeProvider(props: Props) {
  return <Session key={props.userId ?? ''} {...props} />
}
function Session({ children, userId }: Props) {
  const [preference, select] = useState(stored)
  const [saveError, setSaveError] = useState<unknown>(null)
  const session = useRef<AbortController | null>(null)
  const revision = useRef(0)
  const queue = useRef(Promise.resolve())
  const dark = useSyncExternalStore(
    preference === 'system' ? subscribe : noSubscription,
    systemDark,
  )
  const resolved = resolveTheme(preference, dark)

  useLayoutEffect(() => {
    const root = document.documentElement
    root.dataset.theme = resolved
    root.classList.toggle('dark', resolved === 'dark')
    root.style.colorScheme = resolved
    document
      .querySelector('meta[name="theme-color"]')
      ?.setAttribute('content', resolved === 'dark' ? '#09090b' : '#ffffff')
  }, [resolved])

  useEffect(() => {
    const ctl = new AbortController()
    session.current = ctl
    if (userId)
      void api
        .getPreferences()
        .then((base) => {
          const cloud = base.ui_settings?.theme
          if (
            !ctl.signal.aborted &&
            !revision.current &&
            (cloud === 'system' || cloud === 'light' || cloud === 'dark')
          ) {
            select(cloud)
            remember(cloud)
          }
        })
        .catch(() => {
          /* offline: keep the device preference */
        })
    return () => ctl.abort()
  }, [userId])

  function setPreference(value: ThemePreference) {
    const version = ++revision.current
    select(value)
    remember(value)
    setSaveError(null)
    const signal = session.current?.signal
    if (userId && signal)
      queue.current = queue.current.then(async () => {
        if (signal.aborted || version !== revision.current) return
        try {
          await saveCloudTheme(value, signal)
        } catch (e) {
          if (!signal.aborted && version === revision.current) setSaveError(e)
        }
      })
  }
  return (
    <Context.Provider value={{ preference, resolved, setPreference, saveError }}>
      {children}
    </Context.Provider>
  )
}
export function useTheme() {
  const context = useContext(Context)
  if (!context) throw new Error('useTheme requires a ThemeProvider')
  return context
}
export function ThemeSwitcher() {
  const { t } = useI18n()
  const { preference, setPreference, saveError } = useTheme()
  return (
    <>
      <span className="theme-control">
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
          <path d="M12 3a9 9 0 0 1 0 18Z" fill="currentColor" />
        </svg>
        <select
          aria-label={t('theme.label')}
          value={preference}
          onChange={(e) => setPreference(normalizeThemePreference(e.target.value))}
        >
          {(['system', 'light', 'dark'] as const).map((mode) => (
            <option key={mode} value={mode}>
              {t(`theme.${mode}`)}
            </option>
          ))}
        </select>
      </span>
      {saveError != null && (
        <small role="alert">
          {t('theme.saveFailed')} {formatApiError(saveError, t)}{' '}
          <button type="button" onClick={() => setPreference(preference)}>
            {t('common.retry')}
          </button>
        </small>
      )}
    </>
  )
}
