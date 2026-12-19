import { createRoot } from 'react-dom/client'
import { lazy, Suspense, useEffect, useState } from 'react'
import {
  BrowserRouter,
  Link,
  Navigate,
  Outlet,
  Route,
  Routes,
  useLocation,
  useNavigate,
  useParams,
} from 'react-router-dom'
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { api } from './api/client'
import type { User } from './api/types'
import { Brand, ErrorBox, Loading } from './ui'
import { I18nProvider, LocaleSwitcher, useI18n } from './i18n'
import {
  CompletedReopenContext,
  MetadataAutoSaveContext,
  TagColorsContext,
  useBrowserPreferences,
} from './browser/preferences'
import { ReaderPreferences } from './reader/preferences'
import { ThemeProvider, ThemeSwitcher } from './theme'
import Auth from './Auth'
import Browser from './Browser'
import './styles.css'

const Reader = lazy(() => import('./reader/Reader'))
const Overview = lazy(() => import('./overview/Overview'))
const Settings = lazy(() => import('./settings/Settings'))
const queries = new QueryClient({
  defaultOptions: {
    queries: { retry: false, refetchOnWindowFocus: false, gcTime: 5 * 60_000, staleTime: 30_000 },
  },
})
// A cached job list can reattach an obsolete monitor or miss a newly started scan.
// Unlike catalog snapshots, live job state must be rediscovered on mount.
for (const key of ['jobs', 'job']) queries.setQueryDefaults([key], { staleTime: 0, gcTime: 0 })

function Header({ user }: { user: User }) {
  const { t } = useI18n()
  const { search, pathname, state } = useLocation(),
    settingsState = pathname === '/' ? { back: '/' + search } : state,
    navigate = useNavigate()
  const libraries = useQuery({
    queryKey: ['libraries'],
    queryFn: api.libraries,
    enabled: pathname === '/',
  })
  const [err, setError] = useState<unknown>(),
    [busy, setBusy] = useState(false)
  const params = new URLSearchParams(search)
  const name = user.name || user.login || t(`shell.role.${user.role}`)
  return (
    <>
      <header className="mast">
        <div className="mast-inner">
          <Brand />
          {pathname === '/' && (
            <select
              aria-label={t('shell.chooseLibrary')}
              value={params.get('library_id') || ''}
              onChange={(e) => {
                if (e.target.value) params.set('library_id', e.target.value)
                else params.delete('library_id')
                params.delete('offset')
                params.delete('category')
                navigate('/?' + params)
              }}
            >
              <option value="">{t('shell.allLibraries')}</option>
              {libraries.data?.items.map((l) => (
                <option value={l.id} key={l.id}>
                  {l.name} ({l.archive_count})
                </option>
              ))}
            </select>
          )}
          <div className="account">
            <button
              className="account-trigger"
              aria-label={t('shell.account')}
              popoverTarget="account-menu"
            >
              <span className="avatar" aria-hidden>
                {Array.from(name)[0].toLocaleUpperCase()}
              </span>
              <span className="user-name">{name}</span>
            </button>
            <div
              id="account-menu"
              className="account-menu panel"
              popover="auto"
              role="group"
              aria-label={t('shell.account')}
            >
              <div className="identity">
                <strong>{name}</strong>
                <span className="badge">{t(`shell.role.${user.role}`)}</span>
              </div>
              <hr />
              <div className="pref-row">
                <span>{t('theme.label')}</span>
                <ThemeSwitcher />
              </div>
              <div className="pref-row">
                <span>{t('locale.label')}</span>
                <LocaleSwitcher />
              </div>
              <Link
                to="/settings"
                state={settingsState}
                className="button ghost"
                onClick={(e) => e.currentTarget.closest<HTMLElement>('[popover]')?.hidePopover()}
              >
                {t('shell.settings')}
              </Link>
              <hr />
              <button
                className="ghost danger"
                disabled={busy}
                onClick={async () => {
                  setBusy(true)
                  try {
                    await api.logout()
                    queries.clear()
                    location.replace('/login')
                  } catch (e) {
                    setError(e)
                    setBusy(false)
                  }
                }}
              >
                {t('shell.logout')}
              </button>
            </div>
          </div>
        </div>
      </header>
      {err ? (
        <ErrorBox error={err} />
      ) : libraries.error && pathname === '/' ? (
        <ErrorBox error={libraries.error} retry={libraries.refetch} />
      ) : null}
    </>
  )
}
function ReaderRoute({ user, preferences }: { user: User; preferences: ReaderPreferences }) {
  const { archiveId = '' } = useParams()
  return (
    <Reader
      key={archiveId}
      userId={user.id}
      role={user.role}
      id={archiveId}
      preferences={preferences}
    />
  )
}
function Private() {
  const me = useQuery({
    queryKey: ['me'],
    queryFn: async () => {
      const user = await api.me()
      if (queries.getQueryData<User>(['me'])?.id !== user.id)
        queries.removeQueries({ predicate: (q) => q.queryKey[0] !== 'me' })
      return user
    },
  })
  return (
    <I18nProvider userId={me.data?.id}>
      <ThemeProvider userId={me.data?.id}>
        {me.error ? (
          <ErrorBox error={me.error} retry={me.refetch} />
        ) : me.data ? (
          <PrivateRoutes key={me.data.id} user={me.data} />
        ) : (
          <Loading />
        )}
      </ThemeProvider>
    </I18nProvider>
  )
}
function AdminRedirect() {
  const loc = useLocation()
  return (
    <Navigate
      to={{ pathname: '/settings', search: loc.search, hash: loc.hash }}
      state={loc.state}
      replace
    />
  )
}
function PrivateRoutes({ user }: { user: User }) {
  const display = useBrowserPreferences(user.id)
  const [scrollPositions] = useState(() => new Map<string, number>())
  const [preferences] = useState(() => new ReaderPreferences(user.id))
  useEffect(() => {
    // Resume a save interrupted by a full navigation, even on the catalog route.
    void preferences.flush().catch(() => {})
  }, [preferences])
  const routes = (
    <Suspense fallback={<Loading />}>
      <Routes>
        <Route
          path="/"
          element={
            <>
              <Header user={user} />
              <Browser
                userId={user.id}
                role={user.role}
                scrollPositions={scrollPositions}
                {...display}
              />
            </>
          }
        />
        <Route path="/admin" element={<AdminRedirect />} />
        <Route
          path="/settings"
          element={
            <>
              <Header user={user} />
              <Settings user={user} display={display} preferences={preferences} />
            </>
          }
        />
        <Route
          path="/archives/:archiveId"
          element={
            <>
              <Header user={user} />
              <Overview userId={user.id} role={user.role} />
            </>
          }
        />
        <Route
          path="/read/:archiveId"
          element={<ReaderRoute user={user} preferences={preferences} />}
        />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Suspense>
  )
  return (
    <TagColorsContext value={display.settings.tagColors}>
      <MetadataAutoSaveContext
        value={{
          autoSave: display.settings.autoSaveMetadata,
          setAutoSave: (v) => display.change({ autoSaveMetadata: v }),
        }}
      >
        <CompletedReopenContext
          value={{
            completedReopen: display.settings.completedReopen,
            setCompletedReopen: (completedReopen) => display.change({ completedReopen }),
            pending: display.pendingCompletedReopen,
            rowVersion: display.rowVersion,
          }}
        >
          {routes}
        </CompletedReopenContext>
      </MetadataAutoSaveContext>
    </TagColorsContext>
  )
}
createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={queries}>
    {/* The catalog search input is URL-controlled: deferred location updates can reset its caret. */}
    <BrowserRouter useTransitions={false}>
      <Routes>
        <Route
          element={
            <I18nProvider>
              <ThemeProvider>
                <Outlet />
              </ThemeProvider>
            </I18nProvider>
          }
        >
          <Route path="/login" element={<Auth key="login" />} />
          <Route path="/register" element={<Auth key="register" register />} />
        </Route>
        <Route path="*" element={<Private />} />
      </Routes>
    </BrowserRouter>
  </QueryClientProvider>,
)
