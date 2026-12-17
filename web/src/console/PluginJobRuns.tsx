import { memo, useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { api, ApiError } from '../api/client'
import type { PluginRun } from '../api/types'
import { formatApiError, useI18n } from '../i18n'
import { isUnchangedRun, PatchPreview, PluginLogs, UnchangedResult } from '../plugins/RunPlugin'
import { ErrorBox, Loading } from '../ui'

export const isPluginJob = (kind: string) => kind === 'plugin.batch' || kind === 'plugin.run'

const count = (v: unknown) =>
  typeof v === 'number' && Number.isSafeInteger(v) && v >= 0 ? v : undefined

// Both job.result and plugin.progress are counters only. Older jobs used completed.
export function pluginCounts(data?: Record<string, unknown>) {
  const keys = ['done', 'total', 'failed', 'changed', 'unchanged'] as const
  const values: Partial<Record<(typeof keys)[number], number>> = {}
  for (const key of keys) {
    const value = count(data?.[key]) ?? (key === 'done' ? count(data?.completed) : undefined)
    if (value !== undefined) values[key] = value
  }
  return values
}

const RunDetails = memo(function RunDetails({ run }: { run: PluginRun }) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const title = run.archive_title?.trim() || run.archive_id
  const unchanged = isUnchangedRun(run)
  return (
    <details className="plugin-job-run" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <strong>{title}</strong> <span className="badge">{t(`jobs.status.${run.status}`)}</span>{' '}
        {unchanged && <span className="badge">{t('jobs.plugin.unchanged')}</span>}{' '}
        {!unchanged && run.apply_status !== 'none' && (
          <span className="badge">{t(`plugin.${run.apply_status}`)}</span>
        )}
      </summary>
      {open && (
        <div className="plugin-job-run-body stack">
          <Link className="text-link" to={'/archives/' + encodeURIComponent(run.archive_id)}>
            {t('jobs.plugin.openArchive')} ↗
          </Link>
          {run.error_code && (
            <div className="alert">
              {formatApiError({ code: run.error_code }, t)} · <code>{run.error_code}</code>
            </div>
          )}
          {unchanged ? (
            <UnchangedResult run={run} />
          ) : (
            run.patch_diff && <PatchPreview diff={run.patch_diff} />
          )}
          <PluginLogs logs={run.logs} showEmpty />
        </div>
      )}
    </details>
  )
})

const limit = 200

export function PluginJobRuns({ id, finished }: { id: string; finished: boolean }) {
  const { t } = useI18n()
  const runs = useQuery({
    queryKey: ['plugin-runs', 'job', id],
    queryFn: async ({ signal }) => {
      const { items } = await api.listPluginRuns({ job_id: id, limit }, signal)
      if (items != null && !Array.isArray(items)) throw new ApiError(502, '')
      // Older servers may ignore job_id. Never show or cache a foreign run here.
      const own = new Map<string, PluginRun>()
      for (const run of items ?? []) if (run?.job_id === id) own.set(run.id, run)
      return [...own.values()].slice(0, limit)
    },
    // Keep authorized details only while viewed, and revalidate terminal runs as
    // permissions, retention, or a preview decision can change after completion.
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: true,
    refetchInterval: ({ state }) =>
      state.error instanceof ApiError && [401, 403, 404].includes(state.error.status)
        ? false
        : finished
          ? 10_000
          : 5_000,
  })
  const previous = useRef(finished)
  const { refetch } = runs
  useEffect(() => {
    if (finished && !previous.current) void refetch({ cancelRefetch: false })
    previous.current = finished
  }, [finished, refetch])

  return (
    <div className="plugin-job-runs">
      <b>{t('jobs.plugin.runs')}</b>{' '}
      {!runs.error && runs.data && <span className="badge">{runs.data.length}</span>}
      {runs.error ? (
        <ErrorBox error={runs.error} retry={refetch} />
      ) : !runs.data ? (
        <Loading />
      ) : !runs.data.length ? (
        <p>{t(finished ? 'jobs.plugin.noRuns' : 'jobs.plugin.waitingRuns')}</p>
      ) : (
        runs.data.map((run) => <RunDetails run={run} key={run.id} />)
      )}
    </div>
  )
}
