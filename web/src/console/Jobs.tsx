import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useSearchParams } from 'react-router-dom'
import { api, ApiError } from '../api/client'
import type { JobDTO } from '../api/types'
import { formatApiError, useI18n, type Translate } from '../i18n'
import { ErrorBox, Loading } from '../ui'

export const terminal = (j: JobDTO) => !['queued', 'running'].includes(j.status)
const fields = ['discovered', 'created', 'updated', 'skipped', 'failed'] as const
const jobKind = (kind: string, t: Translate) =>
  kind === 'library.scan' || kind === 'plugin.batch' ? t(`jobs.kind.${kind}`) : kind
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
function progressOf(job: JobDTO, counts = job.result, fallback = job.progress) {
  const { done, total } = counts ?? {}
  const fraction =
    !terminal(job) && typeof done === 'number' && typeof total === 'number' && total > 0
      ? done / total
      : fallback
  return Math.min(1, Math.max(0, fraction))
}
const percent = (progress: number) => `${(progress * 100).toFixed(1)}%`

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
    refetchInterval: (q) =>
      q.state.data && !terminal(q.state.data) && !q.state.error ? 3000 : false,
  })
  const job = detail.data,
    [live, setLive] = useState<Record<string, unknown>>({}),
    [reconnecting, setReconnecting] = useState(false)
  const stop =
    terminal(job) ||
    (detail.error instanceof ApiError && [401, 403, 404].includes(detail.error.status))
  const cancel = useMutation({
    mutationFn: () => api.cancelJob(id),
    onSuccess: (j) => client.setQueryData(key, j),
  })
  useEffect(() => {
    if (stop) return
    const source = api.jobEvents(id)
    const refresh = () => {
      void client.invalidateQueries({ queryKey: ['job', id] })
    }
    function receive(event: MessageEvent<string>) {
      let data
      try {
        data = object(JSON.parse(event.data))
      } catch {
        return
      }
      const p = object(data.payload ?? data)
      setLive((v) => ({
        ...v,
        ...p,
        ...object(p.counts),
        ...object(p.result),
        ...object(p.report),
      }))
      if (!['progress', 'scan.progress'].includes(String(data.event_type ?? event.type))) refresh()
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
      refresh()
    }
    return () => source.close()
  }, [id, stop, client])
  const previousStatus = useRef(initial.status)
  useEffect(() => {
    if (
      job.kind === 'library.scan' &&
      job.status === 'succeeded' &&
      previousStatus.current !== 'succeeded'
    ) {
      refreshCatalog(client)
    }
    previousStatus.current = job.status
  }, [client, job.kind, job.status])

  // If the stream disconnects, polling can eventually overtake the last event.
  const snapshotAhead =
    typeof live.done === 'number' &&
    typeof job.result?.done === 'number' &&
    job.result.done > live.done
  const counts =
    terminal(job) || snapshotAhead ? { ...live, ...job.result } : { ...job.result, ...live }
  const progress = progressOf(
    job,
    counts,
    !terminal(job) && typeof live.progress === 'number' ? live.progress : job.progress,
  )
  useEffect(() => {
    onUpdate?.({ ...job, progress })
  }, [job, progress, onUpdate])
  if (detail.error) return <ErrorBox error={detail.error} retry={detail.refetch} />
  const { done, total, current } = counts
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
        · {typeof done === 'number' && typeof total === 'number' && `${done} / ${total} · `}
        {percent(progress)}
      </p>
      <progress aria-label={t('jobs.progress')} value={progress} max={1} />
      {job.kind === 'library.scan' && (
        <p>
          {fields
            .map(
              (k) =>
                `${t(`jobs.${k}`)} ${typeof counts[k] === 'number' ? counts[k] : k === 'discovered' && typeof total === 'number' ? total : '—'}`,
            )
            .join(' · ')}
        </p>
      )}
      {!terminal(job) && typeof current === 'string' && current.length > 0 && (
        <p className="scan-current" title={current}>
          {t('jobs.scanCurrent', { current })}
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
            {t(job.cancel_requested ? 'jobs.cancelRequested' : 'jobs.cancel')}
          </button>
          {reconnecting && <small>{t('jobs.reconnecting')}</small>}
        </>
      )}
      {cancel.error && <ErrorBox error={cancel.error} />}
    </div>
  )
}
function JobRow({ job, library, focused }: { job: JobDTO; library?: string; focused: boolean }) {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const [toggled, setToggled] = useState<boolean>()
  const toggle = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (focused) {
      setToggled(true)
      toggle.current?.focus()
    }
  }, [focused])
  const [monitored, setMonitored] = useState<JobDTO>()
  // A mounted monitor has supplied a snapshot: keep it visible through completion.
  const open = toggled ?? (!terminal(job) || monitored !== undefined)
  const live = open && !terminal(job) ? monitored : undefined
  const previousStatus = useRef(job.status)
  useEffect(() => {
    // Without a mounted detail monitor, the list poll detects completion instead.
    if (
      !open &&
      job.kind === 'library.scan' &&
      job.status === 'succeeded' &&
      previousStatus.current !== 'succeeded'
    ) {
      refreshCatalog(client)
    }
    previousStatus.current = job.status
  }, [client, job.kind, job.status, open])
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
          {t(open ? 'jobs.hide' : 'jobs.view')}
        </button>
      </div>
      {open && <JobMonitor initial={job} onUpdate={setMonitored} />}
    </li>
  )
}

export default function Jobs() {
  const { t } = useI18n()
  const [params] = useSearchParams()
  const id = params.get('job')
  const libraries = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  const names = new Map(libraries.data?.items.map((l) => [l.id, l.name]))
  const list = useQuery({
    queryKey: ['jobs'],
    queryFn: () => api.listJobs({ limit: 30 }),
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
      <h2>{t('console.tab.jobs')}</h2>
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
