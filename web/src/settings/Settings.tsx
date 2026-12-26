import { Link, useLocation, useSearchParams } from 'react-router-dom'
import type { User } from '../api/types'
import { useMetadataAutoSave, type useBrowserPreferences } from '../browser/preferences'
import type { ReaderPreferences } from '../reader/preferences'
import { LocaleSwitcher, useI18n } from '../i18n'
import { ThemeSwitcher } from '../theme'
import { catalogBack } from '../overview/pages'
import { ArrowLeft } from '../ui/Icons'
import { ToastRegion } from '../console/shared'
import { AdminLibraries, ManagerLibraries } from '../console/Libraries'
import People from '../console/People'
import Policies from '../console/Policies'
import Jobs from '../console/Jobs'
import Backup from './Backup'
import MissingGalleries from './MissingGalleries'
import RecycleBin from './RecycleBin'
import Thumbnails from './Thumbnails'
import Plugins from '../console/Plugins'
import System from '../console/System'
import { GalleryDefaults } from '../browser/Controls'
import ReaderDefaults from './ReaderDefaults'
import TagColorsPanel from './TagColorsPanel'

const groups = [
  { name: 'personal', tabs: ['general', 'display', 'reader'] },
  { name: 'maintenance', tabs: ['libraries', 'thumbnails', 'missing', 'trash', 'jobs'] },
  { name: 'admin', tabs: ['people', 'policies', 'backup', 'plugins', 'system'] },
] as const

function General({ user }: { user: User }) {
  const { t } = useI18n()
  const { autoSave, setAutoSave } = useMetadataAutoSave()
  return (
    <div className="stack">
      <section className="panel stack">
        <h2>{t('settings.tab.general')}</h2>
        <div className="pref-row">
          <span>{t('theme.label')}</span>
          <ThemeSwitcher />
        </div>
        <div className="pref-row">
          <span>{t('locale.label')}</span>
          <LocaleSwitcher />
        </div>
        {(user.role === 'admin' || user.role === 'manager') && (
          <label className="pref-row">
            <span>{t('drawer.autoSaveMetadata')}</span>
            <input
              type="checkbox"
              checked={autoSave}
              onChange={(e) => setAutoSave(e.target.checked)}
            />
          </label>
        )}
      </section>
      <section className="panel stack">
        <h2>{t('settings.identity')}</h2>
        <div className="identity">
          <strong>{user.name || user.login}</strong>
          <span className="badge">{t(`shell.role.${user.role}`)}</span>
        </div>
        <p>
          {t('auth.login')}: {user.login}
        </p>
      </section>
    </div>
  )
}

export default function Settings({
  user,
  display,
  preferences,
}: {
  user: User
  display: ReturnType<typeof useBrowserPreferences>
  preferences: ReaderPreferences
}) {
  const { t } = useI18n()
  const [params, setParams] = useSearchParams()
  const { state } = useLocation()
  const visible = groups.filter(
    (g) =>
      g.name === 'personal' ||
      user.role === 'admin' ||
      (g.name === 'maintenance' && user.role === 'manager'),
  )
  const requested = params.get('tab') === 'importer' ? 'backup' : params.get('tab')
  const tab =
    visible.flatMap((g) => [...g.tabs]).find((v) => v === requested) ??
    (user.role === 'user' ? 'general' : 'libraries')
  const selectTab = (tab: string) => setParams({ tab }, { replace: true, state })
  const panels = {
    general: <General user={user} />,
    display: (
      <div className="stack">
        <GalleryDefaults {...display} />
        <TagColorsPanel {...display} />
      </div>
    ),
    reader: <ReaderDefaults userId={user.id} preferences={preferences} />,
    libraries: user.role === 'admin' ? <AdminLibraries /> : <ManagerLibraries />,
    missing: <MissingGalleries isAdmin={user.role === 'admin'} />,
    trash: <RecycleBin isAdmin={user.role === 'admin'} />,
    thumbnails: <Thumbnails isAdmin={user.role === 'admin'} />,
    jobs: <Jobs />,
    people: <People />,
    policies: <Policies />,
    backup: <Backup />,
    plugins: <Plugins />,
    system: <System />,
  }
  return (
    <main className="shell settings-shell">
      <header className="settings-heading">
        <Link className="text-link inline-flex items-center gap-1.5" to={catalogBack(state?.back)}>
          <ArrowLeft size={15} /> {t('console.back')}
        </Link>
        <h1 id="settings-title">{t('settings.title')}</h1>
      </header>
      <ToastRegion>
        <aside className="settings-nav">
          {visible.length > 1 && (
            <select
              aria-labelledby="settings-title"
              value={tab}
              onChange={(e) => selectTab(e.target.value)}
            >
              {visible.map(({ name, tabs }) => (
                <optgroup key={name} label={t(`settings.group.${name}`)}>
                  {tabs.map((v) => (
                    <option key={v} value={v}>
                      {t(`settings.tab.${v}`)}
                    </option>
                  ))}
                </optgroup>
              ))}
            </select>
          )}
          <nav aria-labelledby="settings-title">
            {visible.map(({ name, tabs }) => (
              <section key={name}>
                <h2 className="eyebrow">{t(`settings.group.${name}`)}</h2>
                {tabs.map((v) => (
                  <button key={v} aria-pressed={v === tab} onClick={() => selectTab(v)}>
                    {t(`settings.tab.${v}`)}
                  </button>
                ))}
              </section>
            ))}
          </nav>
        </aside>
        <div className="settings-content">{panels[tab]}</div>
      </ToastRegion>
    </main>
  )
}
