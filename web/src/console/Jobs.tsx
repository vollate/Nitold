import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError } from '../api/client'
import type { JobDTO } from '../api/types'
import { formatApiError, useI18n, type Translate } from '../i18n'
import { ErrorBox, Loading } from '../ui'

const terminal = (j: JobDTO) => !['queued', 'running'].includes(j.status)
const fields = ['discovered', 'created', 'updated', 'skipped', 'failed'] as const
const jobKind = (kind: string, t: Translate) =>
  kind === 'library.scan' ? t('jobs.kind.library.scan') : kind
const object = (v: unknown): Record<string, unknown> =>
  v && typeof v === 'object' ? (v as Record<string, unknown>) : {}
export function JobMonitor({ initial }: { initial: JobDTO }) {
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
      const p = object(data.payload ?? data),
        progress =
          typeof p.progress === 'number'
            ? p.progress
            : typeof p.done === 'number' && typeof p.total === 'number' && p.total > 0
              ? p.done / p.total
              : undefined
      setLive((v) => ({
        ...v,
        ...p,
        ...object(p.counts),
        ...object(p.result),
        ...object(p.report),
        ...(progress === undefined ? {} : { progress }),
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
  if (detail.error) return <ErrorBox error={detail.error} retry={detail.refetch} />
  const counts = { ...live, ...job.result },
    progress = Math.min(
      1,
      Math.max(
        0,
        terminal(job)
          ? job.progress
          : typeof live.progress === 'number'
            ? live.progress
            : job.progress,
      ),
    )
  return (
    <div className="scan-report">
      <b>
        {jobKind(job.kind, t)} · {t(`jobs.status.${job.status}`)}
      </b>
      <p>
        {t('jobs.attempt', {
          attempt: job.attempt,
          max: job.max_attempts,
          percent: Math.round(progress * 100),
        })}
      </p>
      <progress aria-label={t('jobs.progress')} value={progress} max={1} />
      {job.kind === 'library.scan' && (
        <p>
          {fields
            .map(
              (k) =>
                `${t(`jobs.${k}`)} ${typeof counts[k] === 'number' ? counts[k] : k === 'discovered' && typeof live.total === 'number' ? live.total : '—'}`,
            )
            .join(' · ')}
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
export default function Jobs() {
  const { t, locale } = useI18n()
  const list = useQuery({
      queryKey: ['jobs'],
      queryFn: () => api.listJobs({ limit: 30 }),
      refetchInterval: 5000,
    }),
    [selected, setSelected] = useState<JobDTO>()
  return (
    <section className="panel">
      <h2>{t('console.tab.jobs')}</h2>
      {list.error ? (
        <ErrorBox error={list.error} retry={list.refetch} />
      ) : !list.data ? (
        <Loading />
      ) : (
        <>
          <ul className="rows">
            {list.data.items.map((j) => (
              <li key={j.id}>
                <span>
                  {jobKind(j.kind, t)} · {t(`jobs.status.${j.status}`)}
                  <br />
                  <small>
                    {j.library_id} · {new Date(j.created_at).toLocaleString(locale)}
                  </small>
                </span>
                <button onClick={() => setSelected(j)}>{t('jobs.view')}</button>
              </li>
            ))}
          </ul>
          {!list.data.items.length && <p>{t('jobs.empty')}</p>}
          {selected && <JobMonitor key={selected.id} initial={selected} />}
        </>
      )}
    </section>
  )
}
