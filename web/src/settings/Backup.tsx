import { useState } from 'react'
import { useQuery, useMutation } from '@tanstack/react-query'
import { admin } from '../api/client'
import { useLibraries } from '../console/shared'
import Importer from '../console/Importer'
import { useI18n } from '../i18n'
import { Loading, ErrorBox } from '../ui'
import { LibraryScope, StatGrid, type ScopeLibrary } from './Maintenance'

function DatabaseSummary() {
  const { t } = useI18n()
  const stats = useQuery({ queryKey: ['admin', 'backup-stats'], queryFn: admin.backupStats })
  const data = stats.data
  return (
    <section className="panel stack">
      <div className="section-line">
        <h2>{t('backup.summary')}</h2>
        <button disabled={stats.isFetching} onClick={() => stats.refetch()}>
          {t('common.refresh')}
        </button>
      </div>
      {stats.error && <ErrorBox error={stats.error} />}
      {stats.isPending && <Loading />}
      {data && (
        <StatGrid
          entries={[
            ['backup.libraries', data.libraries],
            ['backup.archives', data.archives],
            ['backup.labels', data.labels],
            ['categories.title', data.categories],
            ['console.users', data.users],
            ['console.groups', data.groups],
          ]}
        />
      )}
    </section>
  )
}

function ExportCard({
  format,
  libraries,
}: {
  format: 'nitold' | 'lrr'
  libraries: ScopeLibrary[]
}) {
  const { t } = useI18n()
  const [scope, select] = useState('')
  const [personal, setPersonal] = useState(false)
  const nitold = format === 'nitold'
  const download = useMutation({
    mutationFn: async () => {
      const { blob, filename } = await admin.downloadBackup({
        format,
        library_id: scope || undefined,
        include_personal: nitold && personal,
      })
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      try {
        link.href = url
        link.download = filename
        document.body.append(link)
        link.click()
      } finally {
        link.remove()
        setTimeout(() => URL.revokeObjectURL(url), 1000)
      }
      return filename
    },
  })
  return (
    <section className="panel stack" aria-labelledby={`export-${format}`}>
      <h3 id={`export-${format}`}>{t(nitold ? 'backup.nitold' : 'backup.lrr')}</h3>
      <LibraryScope allowAll libraries={libraries} value={scope} onChange={select} />
      {nitold && (
        <label className="check">
          <input
            type="checkbox"
            checked={personal}
            onChange={(e) => setPersonal(e.target.checked)}
          />
          {t('backup.personal')}
        </label>
      )}
      <p>{t(nitold ? 'backup.personalHint' : 'backup.lrrHint')}</p>
      <button
        className={nitold ? 'primary' : undefined}
        disabled={download.isPending}
        onClick={() => download.mutate()}
      >
        {t('backup.download')}
      </button>
      {download.error && <ErrorBox error={download.error} />}
      {download.data && (
        <p className="notice" role="status">
          {t('backup.downloaded', { filename: download.data })}
        </p>
      )}
    </section>
  )
}

function Command({ command }: { command: string }) {
  const { t } = useI18n()
  const [copied, setCopied] = useState<boolean>()
  async function copy() {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }
  return (
    <div>
      <div className="actions">
        <button onClick={copy}>{t('backup.copy')}</button>
        {copied !== undefined && (
          <small role="status">{t(copied ? 'people.copied' : 'people.copyManually')}</small>
        )}
      </div>
      <pre className="backup-command">
        <code>{command}</code>
      </pre>
    </div>
  )
}

export default function Backup() {
  const { t } = useI18n()
  const libs = useLibraries()
  return (
    <div className="stack">
      <DatabaseSummary />
      <section className="stack">
        <h2>{t('backup.export')}</h2>
        {libs.error && <ErrorBox error={libs.error} retry={libs.refetch} />}
        {libs.isPending && <Loading />}
        {libs.data && (
          <div className="settings-cards">
            {(['nitold', 'lrr'] as const).map((format) => (
              <ExportCard key={format} format={format} libraries={libs.data.items} />
            ))}
          </div>
        )}
      </section>
      <Importer />
      <details className="panel">
        <summary>{t('backup.postgres')}</summary>
        <p>{t('backup.postgresHint')}</p>
        <Command command={'pg_dump --format=custom --file=nitold.dump "$SOURCE_DATABASE_URL"'} />
        <Command
          command={'pg_restore --exit-on-error --dbname="$EMPTY_DATABASE_URL" nitold.dump'}
        />
      </details>
    </div>
  )
}
