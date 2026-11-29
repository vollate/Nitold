import { useState } from 'react'
import { Link } from 'react-router-dom'
import type { User } from '../api/types'
import { useI18n } from '../i18n'
import { Heading } from '../ui'
import { AdminLibraries, ManagerLibraries } from './Libraries'
import People from './People'
import Policies from './Policies'
import Jobs from './Jobs'
import Importer from './Importer'
export default function Console({ user }: { user: User }) {
  const { t } = useI18n()
  const [tab, setTab] = useState(0),
    isAdmin = user.role === 'admin'
  const tabs = ['libraries', 'jobs', 'people', 'policies', 'importer'] as const
  return (
    <main className="shell">
      <Link className="text-link" to="/">
        ← {t('console.back')}
      </Link>
      <Heading
        title={t(isAdmin ? 'console.adminTitle' : 'console.managerTitle')}
        kicker={t(isAdmin ? 'console.adminKicker' : 'console.managerKicker')}
      >
        {t(isAdmin ? 'console.adminHint' : 'console.managerHint')}
      </Heading>
      <>
        <nav className="tabs" aria-label={t('console.panel')}>
          {(isAdmin ? tabs : tabs.slice(0, 2)).map((v, i) => (
            <button key={v} aria-pressed={i === tab} onClick={() => setTab(i)}>
              {t(`console.tab.${v}`)}
            </button>
          ))}
        </nav>
        {tab === 0 ? (
          isAdmin ? (
            <AdminLibraries />
          ) : (
            <ManagerLibraries />
          )
        ) : tab === 1 ? (
          <Jobs />
        ) : isAdmin ? (
          tab === 2 ? (
            <People />
          ) : tab === 3 ? (
            <Policies />
          ) : (
            <Importer />
          )
        ) : null}
      </>
    </main>
  )
}
