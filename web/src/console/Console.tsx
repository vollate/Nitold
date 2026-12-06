import { Link, useLocation, useSearchParams } from 'react-router-dom'
import type { User } from '../api/types'
import { useI18n } from '../i18n'
import { catalogBack } from '../overview/pages'
import { ToastRegion } from './shared'
import { Heading } from '../ui'
import { AdminLibraries, ManagerLibraries } from './Libraries'
import People from './People'
import Policies from './Policies'
import Jobs from './Jobs'
import Importer from './Importer'
import Plugins from './Plugins'
import System from './System'
export default function Console({ user }: { user: User }) {
  const { t } = useI18n()
  const [params, setParams] = useSearchParams()
  const back = catalogBack(useLocation().state?.back)
  const isAdmin = user.role === 'admin'
  const tabs = ['libraries', 'jobs', 'people', 'policies', 'importer', 'plugins', 'system'] as const
  const visible = isAdmin ? tabs : tabs.slice(0, 2)
  const tab = visible.find((v) => v === params.get('tab')) ?? 'libraries'
  return (
    <main className="shell console-shell">
      <Link className="text-link" to={back}>
        ← {t('console.back')}
      </Link>
      <Heading
        title={t(isAdmin ? 'console.adminTitle' : 'console.managerTitle')}
        kicker={t(isAdmin ? 'console.adminKicker' : 'console.managerKicker')}
      >
        {t(isAdmin ? 'console.adminHint' : 'console.managerHint')}
      </Heading>
      <ToastRegion>
        <nav className="tabs" aria-label={t('console.panel')}>
          {visible.map((v) => (
            <button
              key={v}
              aria-pressed={v === tab}
              onClick={() => setParams({ tab: v }, { replace: true, state: { back } })}
            >
              {t(`console.tab.${v}`)}
            </button>
          ))}
        </nav>
        {tab === 'libraries' ? (
          isAdmin ? (
            <AdminLibraries />
          ) : (
            <ManagerLibraries />
          )
        ) : tab === 'jobs' ? (
          <Jobs />
        ) : isAdmin ? (
          tab === 'people' ? (
            <People />
          ) : tab === 'policies' ? (
            <Policies />
          ) : tab === 'importer' ? (
            <Importer />
          ) : tab === 'plugins' ? (
            <Plugins />
          ) : (
            <System />
          )
        ) : null}
      </ToastRegion>
    </main>
  )
}
