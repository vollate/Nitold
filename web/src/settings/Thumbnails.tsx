import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { jobLink } from '../api/links'
import type { JobDTO } from '../api/types'
import { JobMonitor, terminal } from '../console/Jobs'
import { useConfirmation, useLibraries } from '../console/shared'
import { useI18n } from '../i18n'
import { Loading, ErrorBox } from '../ui'
import { LibraryScope, StatGrid, type ScopeLibrary } from './Maintenance'

function bytes(value: number, locale: string) {
  const units = ['B', 'KB', 'MB', 'GB']
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${value.toLocaleString(locale, { maximumFractionDigits: 1 })} ${units[i]}`
}

function DiskStatus() {
  const { t, locale } = useI18n()
  const stats = useQuery({ queryKey: ['cache-stats'], queryFn: api.cacheStats })
  const data = stats.data
  return (
    <section className="panel stack">
      <div className="section-line">
        <h2>{t('cache.status')}</h2>
        <button onClick={() => stats.refetch()} disabled={stats.isFetching}>
          {t('common.refresh')}
        </button>
      </div>
      {stats.isPending && <Loading />}
      {stats.error && <ErrorBox error={stats.error} />}
      {data && (
        <>
          <label>
            {bytes(data.used_bytes, locale)} / {bytes(data.quota_bytes, locale)}
            <progress className="cache-meter" value={data.used_bytes} max={data.quota_bytes} />
          </label>
          <StatGrid
            entries={[
              ['cache.thumbRecipes', data.thumb_recipe_count],
              ['cache.recipes', data.recipe_count],
              ['cache.blobs', data.blob_count],
            ]}
          />
        </>
      )}
    </section>
  )
}

function CacheTools({ isAdmin, libraries }: { isAdmin: boolean; libraries: ScopeLibrary[] }) {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const [selected, select] = useState('')
  const library = libraries.find((l) => l.id === selected) ?? (isAdmin ? undefined : libraries[0])
  const scope = library?.id
  const scopeName = library?.name ?? t('shell.allLibraries')
  const { confirm, dialog } = useConfirmation()
  const [monitored, setMonitored] = useState<JobDTO>()
  const recent = useQuery({
    queryKey: ['jobs', 'recent-covers'],
    queryFn: () => api.listJobs({ limit: 10 }),
    refetchInterval: 5000,
  })
  const active =
    recent.data?.items.filter(
      (j) =>
        j.kind === 'covers.generate' &&
        !terminal(j) &&
        !(j.id === monitored?.id && terminal(monitored)),
    ) ?? []
  const job =
    monitored && !terminal(monitored)
      ? monitored
      : (active.find((j) => (j.library_id || undefined) === scope) ?? active[0] ?? monitored)
  const start = useMutation({
    mutationFn: api.startCoverJob,
    onSuccess: ({ job }) => {
      setMonitored(job)
      void client.invalidateQueries({ queryKey: ['jobs'] })
    },
  })
  const disabled =
    recent.isPending || recent.isError || start.isPending || !!(job && !terminal(job))
  const clear = useMutation({
    mutationFn: api.clearCache,
    onSuccess: () => client.invalidateQueries({ queryKey: ['cache-stats'] }),
  })
  async function generate(force: boolean) {
    if (
      !force ||
      (await confirm(t('cache.regenerate'), t('cache.confirmRegenerate', { scope: scopeName })))
    )
      start.mutate({ force, library_id: scope })
  }
  async function cleanup(all: boolean) {
    if (
      await confirm(
        t(all ? 'cache.clearAll' : 'cache.clearThumbs'),
        all ? t('cache.confirmAll') : t('cache.confirmThumbs', { scope: scopeName }),
      )
    ) {
      clear.mutate(all ? { scope: 'all' } : { scope: 'thumbs', library_id: scope })
    }
  }
  return (
    <div className="stack">
      <DiskStatus />
      <section className="panel stack">
        <h2>{t('jobs.kind.covers.generate')}</h2>
        <LibraryScope
          libraries={libraries}
          value={scope ?? ''}
          onChange={select}
          allowAll={isAdmin}
        />
        <div className="actions">
          <button className="primary" disabled={disabled} onClick={() => generate(false)}>
            {t('cache.generate')}
          </button>
          <button className="danger" disabled={disabled} onClick={() => generate(true)}>
            {t('cache.regenerate')}
          </button>
        </div>
        {recent.error && <ErrorBox error={recent.error} retry={recent.refetch} />}
        {start.error && <ErrorBox error={start.error} />}
        {job && (
          <>
            <JobMonitor key={job.id} initial={job} onUpdate={setMonitored} />
            <Link className="text-link" to={jobLink(job.id)}>
              {t('settings.tab.jobs')} →
            </Link>
          </>
        )}
      </section>
      <section className="panel stack">
        <h2>{t('cache.cleanup')}</h2>
        <div className="actions">
          <button disabled={clear.isPending} onClick={() => cleanup(false)}>
            {t('cache.clearThumbs')}
          </button>
          {isAdmin && (
            <button className="danger" disabled={clear.isPending} onClick={() => cleanup(true)}>
              {t('cache.clearAll')}
            </button>
          )}
        </div>
        {clear.error && <ErrorBox error={clear.error} />}
        {clear.data && (
          <div className="notice" role="status">
            {t('cache.cleared', {
              recipes: clear.data.removed_recipes,
              blobs: clear.data.removed_blobs,
              bytes: bytes(clear.data.freed_bytes, locale),
            })}
          </div>
        )}
      </section>
      {dialog}
    </div>
  )
}

export default function Thumbnails({ isAdmin }: { isAdmin: boolean }) {
  const { t } = useI18n()
  const adminLibs = useLibraries(isAdmin)
  const managerLibs = useQuery({
    queryKey: ['libraries'],
    queryFn: api.libraries,
    enabled: !isAdmin,
  })
  const libs = isAdmin ? adminLibs : managerLibs
  if (libs.error) return <ErrorBox error={libs.error} retry={libs.refetch} />
  const libraries = isAdmin
    ? adminLibs.data?.items
    : managerLibs.data?.items.filter((l) => l.can_manage)
  if (!libraries) return <Loading />
  if (!isAdmin && !libraries.length) return <p className="empty">{t('libraries.empty')}</p>
  return <CacheTools isAdmin={isAdmin} libraries={libraries} />
}
