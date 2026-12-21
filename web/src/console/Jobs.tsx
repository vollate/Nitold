import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useSearchParams } from 'react-router-dom'
import { api, ApiError } from '../api/client'
import type { JobDTO } from '../api/types'
import { formatApiError, useI18n, type Translate } from '../i18n'
import { ErrorBox, Loading } from '../ui'

import { isPluginJob, pluginCounts, PluginJobRuns } from './PluginJobRuns'
import { scanSummary, ScanSummary } from './ScanSummary'

export const terminal = (j: JobDTO) => !['queued', 'running'].includes(j.status)

const jobKind = (kind: string, t: Translate) =>
  kind === 'library.scan' || isPluginJob(kind) || kind === 'covers.generate'
    ? t(`jobs.kind.${kind}`)
    : kind
const object = (v: unknown): Record<string, unknown> =>
  v && typeof v === 'object' ? (v as Record<string, unknown>) : {}
function refreshCatalog(client: QueryClient) {
  for (const queryKey of [
    ['libraries'],
    ['admin', 'libraries'],
    ['archives'],
    ['labels'],
    ['jobs'],
  ]) {
    void client.invalidateQueries({ queryKey })
  }
}
// A collapsed row observes transitions through the list poll instead of the monitor.
function useTerminalRefresh({ kind, status }: JobDTO, enabled = true) {
  const client = useQueryClient()
  const previous = useRef(status)
  useEffect(() => {
    if (enabled && status !== previous.current) {
      if (kind === 'library.scan' && status === 'succeeded') refreshCatalog(client)
      if (kind === 'covers.generate' && status !== 'queued' && status !== 'running') {
        void client.invalidateQueries({ queryKey: ['cache-stats'] })
        void client.invalidateQueries({ queryKey: ['jobs'] })
        if (status === 'succeeded') void client.invalidateQueries({ queryKey: ['archives'] })
      }
    }
    previous.current = status
  }, [client, kind, status, enabled])
}
function progressOf(job: JobDTO, counts = job.result, fallback = job.progress) {
  const { done, total } = counts ?? {}
  const fraction =
    !terminal(job) && typeof done === 'number' && typeof total === 'number' && total > 0
      ? done / total
      : fallback
  return Math.min(1, Math.max(0, fraction))
}
const percent = (progress: number) => `${(progress * 100).toFixed(1)}%`
const accessLost = (error: unknown) =>
  error instanceof ApiError && [401, 403, 404].includes(error.status)

export function JobMonitor({
  initial,
  onUpdate,
}: {
  initial: JobDTO
  onUpdate?: (job: JobDTO) => void
}) {
  const { t } = useI18n()
  const id = initial.id,
    client = useQueryClient(),
    key = ['job', id]
  const detail = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => api.getJob(id, signal),
    initialData: initial,
    refetchInterval: (q) => {
      const j = q.state.data
      if (!j || accessLost(q.state.error)) return false
      if (!terminal(j)) return 3000
      // Don't keep displaying a cached, expanded report indefinitely after revocation.
      return j.kind === 'library.scan' &&
        typeof j.result?.failed === 'number' &&
        j.result.failed > 0
        ? 5000
        : false
    },
  })
  const job = detail.data,
    [live, setLive] = useState<Record<string, unknown>>({}),
    [reconnecting, setReconnecting] = useState(false)
  const plugin = isPluginJob(job.kind)
  const stop = terminal(job) || accessLost(detail.error)
  const cancel = useMutation({
    mutationFn: () => api.cancelJob(id),
    onSuccess: (j) => client.setQueryData(key, j),
  })
  useEffect(() => {
    if (stop) return
    const source = api.jobEvents(id)
    const refresh = () => {
      void client.invalidateQueries({ queryKey: ['job', id] }, { cancelRefetch: false })
    }
    function receive(event: MessageEvent<string>) {
      let data
      try {
        data = object(JSON.parse(event.data))
      } catch {
        return
      }
      const type = String(data.event_type ?? event.type)
      // Job access alone does not authorize run details. Only the run endpoint
      // feeds log/patch UI, even if an older server also streams plugin.log.
      if (type === 'plugin.log') return
      const p = object(data.payload ?? data)
      if (plugin) {
        if (type === 'plugin.progress') setLive(pluginCounts({ ...p, ...object(p.counts) }))
        else if (
          type === 'status' ||
          ['job.completed', 'job.failed', 'job.cancelled'].includes(type)
        )
          refresh()
        return
      }
      setLive((v) => ({
        ...(type === 'scan.progress' ? {} : v),
        ...p,
        ...object(p.counts),
        ...object(p.result),
        ...object(p.report),
      }))
      if (!['progress', 'scan.progress', 'covers.progress'].includes(type)) refresh()
    }
    // Native EventSource retains Last-Event-ID across reconnects. Snapshots also
    // cover missed terminal events and servers that only send wake-up signals.
    for (const name of [
      'message',
      'job',
      'progress',
      'scan.progress',
      'job.progress',
      'job_event',
      'scan.completed',
      'covers.progress',
      'covers.completed',
      'plugin.progress',
      'status',
      'running',
      'succeeded',
      'failed',
      'cancelled',
      'job.started',
      'job.completed',
      'job.failed',
      'job.cancelled',
    ])
      source.addEventListener(name, receive as EventListener)
    source.onopen = () => setReconnecting(false)
    source.onerror = () => {
      setReconnecting(true)
      if (!plugin) refresh()
    }
    return () => source.close()
  }, [id, stop, client, plugin])
  useTerminalRefresh(job)

  // If the stream disconnects, polling can eventually overtake the last event.
  const snapshot = plugin ? pluginCounts(job.result) : job.result
  const snapshotAhead =
    typeof live.done === 'number' && typeof snapshot?.done === 'number' && snapshot.done > live.done
  const counts: Record<string, unknown> =
    terminal(job) || snapshotAhead ? { ...live, ...snapshot } : { ...snapshot, ...live }
  const progress = progressOf(
    job,
    counts,
    !terminal(job) && typeof live.progress === 'number' ? live.progress : job.progress,
  )
  useEffect(() => {
    onUpdate?.({ ...job, progress })
  }, [job, progress, onUpdate])
  if (detail.error) return <ErrorBox error={detail.error} retry={detail.refetch} />
  const { done, total, errors } = counts
  const pluginStats = plugin ? pluginCounts(counts) : undefined
  // A redacted polling snapshot supersedes private fields from earlier SSE events.
  const redacted = (snapshot?: Record<string, unknown>) =>
    typeof snapshot?.done === 'number' && typeof snapshot.current !== 'string'
  const current =
    job.kind === 'library.scan' && (redacted(job.result) || redacted(live))
      ? undefined
      : counts.current
  const covers = job.kind === 'covers.generate'
  return (
    <div className="scan-report" data-status={job.status}>
      <b>
        {jobKind(job.kind, t)} · {t(`jobs.status.${job.status}`)}
      </b>
      <p>
        {t('jobs.attempt', {
          attempt: job.attempt,
          max: job.max_attempts,
        })}{' '}
        ·{' '}
        {!plugin &&
          (!covers || !terminal(job)) &&
          typeof done === 'number' &&
          typeof total === 'number' &&
          `${done} / ${total} · `}
        {percent(progress)}
      </p>
      <progress aria-label={t('jobs.progress')} value={progress} max={1} />
      {pluginStats && (
        <p>
          {t('jobs.plugin.counts', {
            done: pluginStats.done ?? '—',
            total: pluginStats.total ?? '—',
            failed: pluginStats.failed ?? '—',
            changed: pluginStats.changed ?? '—',
            unchanged: pluginStats.unchanged ?? '—',
          })}
        </p>
      )}
      {job.kind === 'library.scan' && (
        <ScanSummary
          report={scanSummary(
            terminal(job) ? (job.result ?? {}) : { ...counts, errors: undefined },
          )}
        />
      )}
      {covers && (
        <p>
          {(['total', 'generated', 'skipped', 'failed'] as const)
            .map(
              (k) =>
                `${t(k === 'total' || k === 'generated' ? `jobs.covers.${k}` : `jobs.${k}`)} ${typeof counts[k] === 'number' ? counts[k] : '—'}`,
            )
            .join(' · ')}
        </p>
      )}
      {covers &&
        typeof counts.failed === 'number' &&
        counts.failed > 0 &&
        Array.isArray(errors) &&
        errors.length > 0 && (
          <ul>
            {errors
              .filter((e): e is string => typeof e === 'string')
              .slice(0, 10)
              .map((e, i) => (
                <li key={i}>{e}</li>
              ))}
          </ul>
        )}
      {!terminal(job) && typeof current === 'string' && current.length > 0 && (
        <p className="scan-current" title={current}>
          {t(covers ? 'jobs.covers.current' : 'jobs.scanCurrent', { current })}
        </p>
      )}
      {job.error_code && (
        <p>
          {formatApiError({ code: job.error_code }, t)} · <code>{job.error_code}</code>
        </p>
      )}
      {!terminal(job) && (
        <>
          <button
            disabled={job.cancel_requested || cancel.isPending}
            onClick={() => cancel.mutate()}
          >
            <span className="action-label" aria-live="polite">
              <span aria-hidden={job.cancel_requested}>{t('jobs.cancel')}</span>
              <span aria-hidden={!job.cancel_requested}>{t('jobs.cancelRequested')}</span>
            </span>
          </button>
          {reconnecting && <small>{t('jobs.reconnecting')}</small>}
        </>
      )}
      {cancel.error && <ErrorBox error={cancel.error} />}
      {plugin && <PluginJobRuns id={id} finished={terminal(job)} />}
    </div>
  )
}
function JobRow({ job, library, focused }: { job: JobDTO; library?: string; focused: boolean }) {
  const { t, locale } = useI18n()
  const [toggled, setToggled] = useState<boolean>()
  const toggle = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (focused) {
      setToggled(true)
      toggle.current?.focus()
    }
  }, [focused])
  const [monitored, setMonitored] = useState<JobDTO>()
  const plugin = isPluginJob(job.kind)
  // Do not auto-open a polling log report for every active plugin job. A linked
  // job still opens automatically; scans and covers keep their live monitors.
  const open = toggled ?? (!plugin && (!terminal(job) || monitored !== undefined))
  const live = open && !terminal(job) ? monitored : undefined
  useTerminalRefresh(job, !open)
  return (
    <li className="job-item">
      <div className="job-header">
        <span>
          {jobKind(job.kind, t)} · {t(`jobs.status.${live?.status ?? job.status}`)} ·{' '}
          {percent(live?.progress ?? progressOf(job))}
          <br />
          <small>
            {job.library_id && `${library || job.library_id} · `}
            <time dateTime={job.created_at}>
              {new Date(job.created_at).toLocaleString(locale, {
                dateStyle: 'short',
                timeStyle: 'short',
              })}
            </time>
          </small>
        </span>
        <button ref={toggle} aria-expanded={open} onClick={() => setToggled(!open)}>
          <span className="action-label">
            <span aria-hidden={open}>{t(plugin ? 'jobs.plugin.view' : 'jobs.view')}</span>
            <span aria-hidden={!open}>{t(plugin ? 'jobs.plugin.hide' : 'jobs.hide')}</span>
          </span>
        </button>
      </div>
      {open && <JobMonitor initial={job} onUpdate={setMonitored} />}
    </li>
  )
}

export default function Jobs() {
  const { t } = useI18n()
  const [params] = useSearchParams()
  const [library, setLibrary] = useState('')
  const id = library ? null : params.get('job')
  const libraries = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  const names = new Map(libraries.data?.items.map((l) => [l.id, l.name]))
  const list = useQuery({
    queryKey: ['jobs', library],
    queryFn: () => api.listJobs({ limit: 30, library_id: library || undefined }),
    refetchInterval: 5000,
  })
  const recent = list.data?.items ?? []
  const missing = !!id && !list.isPending && !recent.some((j) => j.id === id)
  const linked = useQuery({
    queryKey: ['job', id],
    queryFn: ({ signal }) => api.getJob(id!, signal),
    enabled: missing,
  })
  const rows = missing && linked.data ? [linked.data, ...recent] : recent
  return (
    <section className="panel">
      <h2>{t('settings.tab.jobs')}</h2>
      {!!names.size && (
        <label>
          {t('reader.library')}
          <select value={library} onChange={(e) => setLibrary(e.target.value)}>
            <option value="">{t('shell.allLibraries')}</option>
            {Array.from(names, ([id, name]) => (
              <option key={id} value={id}>
                {name}
              </option>
            ))}
          </select>
        </label>
      )}
      {list.error && <ErrorBox error={list.error} retry={list.refetch} />}
      {(list.isPending || (missing && linked.isPending)) && <Loading />}
      {missing && linked.error && !linked.data && (
        <ErrorBox error={linked.error} retry={linked.refetch} />
      )}
      <ul className="rows">
        {rows.map((job) => (
          <JobRow
            key={job.id}
            job={job}
            focused={job.id === id}
            library={job.library_id && names.get(job.library_id)}
          />
        ))}
      </ul>
      {list.data && !rows.length && !(missing && linked.isPending) && <p>{t('jobs.empty')}</p>}
    </section>
  )
}
