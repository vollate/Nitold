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
import { useBrowserPreferences } from './browser/preferences'
import { ReaderPreferences } from './reader/preferences'
import Auth from './Auth'
import Browser from './Browser'
import './styles.css'

const Reader = lazy(() => import('./reader/Reader'))
const Console = lazy(() => import('./console/Console'))
const queries = new QueryClient({
  defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false, gcTime: 0 } },
})
function Header({ user }: { user: User }) {
  const { t } = useI18n()
  const { search, pathname } = useLocation(),
    navigate = useNavigate()
  const libraries = useQuery({
    queryKey: ['libraries'],
    queryFn: api.libraries,
    enabled: pathname === '/',
  })
  const [err, setError] = useState<unknown>(),
    [busy, setBusy] = useState(false)
  const params = new URLSearchParams(search)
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
          <div className="account flex-wrap">
            <LocaleSwitcher />
            <span className="user-name">{user.name}</span>
            <span className="badge">{t(`shell.role.${user.role}`)}</span>
            {user.role !== 'user' && (
              <Link to="/admin" className="text-link">
                {t('shell.console')}
              </Link>
            )}
            <button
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
      </header>
      {err ? (
        <ErrorBox error={err} />
      ) : libraries.error && pathname === '/' ? (
        <ErrorBox error={libraries.error} retry={libraries.refetch} />
      ) : null}
    </>
  )
}
function ReaderRoute({ preferences }: { preferences: ReaderPreferences }) {
  const { archiveId = '' } = useParams()
  return <Reader key={archiveId} id={archiveId} preferences={preferences} />
}
function Private() {
  const me = useQuery({ queryKey: ['me'], queryFn: api.me })
  return (
    <I18nProvider userId={me.data?.id}>
      {me.error ? (
        <ErrorBox error={me.error} retry={me.refetch} />
      ) : me.data ? (
        <PrivateRoutes key={me.data.id} user={me.data} />
      ) : (
        <Loading />
      )}
    </I18nProvider>
  )
}
function PrivateRoutes({ user }: { user: User }) {
  const display = useBrowserPreferences(user.id)
  const [preferences] = useState(() => new ReaderPreferences(user.id))
  useEffect(() => {
    // Resume a save interrupted by a full navigation, even on the catalog route.
    void preferences.flush().catch(() => {})
  }, [preferences])
  return (
    <Suspense fallback={<Loading />}>
      <Routes>
        <Route
          path="/"
          element={
            <>
              <Header user={user} />
              <Browser role={user.role} {...display} />
            </>
          }
        />
        <Route
          path="/admin"
          element={
            user.role === 'user' ? (
              <Navigate to="/" replace />
            ) : (
              <>
                <Header user={user} />
                <Console user={user} />
              </>
            )
          }
        />
        <Route path="/read/:archiveId" element={<ReaderRoute preferences={preferences} />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Suspense>
  )
}
createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={queries}>
    <BrowserRouter>
      <Routes>
        <Route
          element={
            <I18nProvider>
              <Outlet />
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
