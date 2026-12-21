import { type ReactNode, useEffect, useState } from 'react'
import { type QueryClient, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { jobLink } from '../api/links'
import { api, ApiError } from '../api/client'
import type {
  Archive,
  PluginDiff,
  PluginLog,
  PluginRun,
  RunnableConfig,
  RunInputSchema,
  User,
} from '../api/types'
import { formatApiError, useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading, useRequiredFieldMessages } from '../ui'
import { Check, Puzzle, Refresh, Zap } from '../ui/Icons'
import { pluginChoices, rememberPlugin, useLastPlugin } from './lastPlugin'
import { failureAdvice, isLookup, runSteps } from './runLog'

const metadataFields = ['title', 'description', 'sourceUrl', 'coverPageNo'] as const

export function isUnchangedRun(run: PluginRun) {
  if (run.status !== 'succeeded') return false
  if (run.changed != null) return !run.changed
  const patch = run.patch_diff?.patch
  // Legacy previews did not record changed, but an empty patch is conclusive.
  return (
    !!patch &&
    !metadataFields.some((key) => key in patch) &&
    !patch.addLabels?.length &&
    !patch.removeLabels?.length
  )
}

export function PatchPreview({ diff }: { diff: PluginDiff }) {
  const { t } = useI18n()
  const { patch, before } = diff
  const fields = metadataFields.filter((k) => k in patch)
  const labels = {
    title: 'common.title',
    description: 'drawer.description',
    sourceUrl: 'plugin.sourceUrl',
    coverPageNo: 'overview.cover',
  } as const
  const added = patch.addLabels ?? [],
    removed = patch.removeLabels ?? []
  return (
    <div className="plugin-diff">
      {!fields.length && !added.length && !removed.length && <p>{t('plugin.noChanges')}</p>}
      {fields.map((k) => (
        <div key={k}>
          <small>{t(labels[k])}</small>
          <div>
            <del>{before[k] ?? '—'}</del> → <strong>{patch[k] ?? '—'}</strong>
          </div>
        </div>
      ))}
      {[added, removed].map(
        (tags, i) =>
          tags.length > 0 && (
            <div key={i} className="pills">
              {tags.map(({ namespace, value }, n) => (
                <span key={n} className={'badge ' + (i ? 'diff-remove' : 'diff-add')}>
                  {i ? '−' : '+'} {namespace && namespace + ':'}
                  {value}
                </span>
              ))}
            </div>
          ),
      )}
    </div>
  )
}

function logFields(fields?: PluginLog['fields']) {
  if (!fields || typeof fields !== 'object' || Array.isArray(fields)) return []
  // The backend authorizes and sanitizes these records. As defense in depth,
  // only display scalar fields and skip obvious credential-bearing keys.
  const sensitive =
    /authorization|cookie|password|passwd|secret|credential|token|apikey|sessionid|ipbmemberid|ipbpasshash|igneous/i
  return Object.entries(fields).filter(
    ([key, value]) =>
      !sensitive.test(key.replace(/[^a-z0-9]/gi, '')) &&
      (value === null || ['string', 'number', 'boolean'].includes(typeof value)),
  )
}

export function RunFailure({ run }: { run: PluginRun }) {
  const { t } = useI18n()
  const code = run.error_code
  const advice = failureAdvice(t, run.logs, code) ?? (code && formatApiError({ code }, t))
  return (
    <div className="alert" role="alert">
      {t('jobs.status.failed')}
      {advice && ` · ${advice}`} {code && <code>{code}</code>}
    </div>
  )
}

function LookupMiss({ logs }: { logs: PluginLog[] }) {
  const { t } = useI18n()
  const steps = logs.map((l) => l.fields)
  const searches = steps.filter((f) => f?.stage === 'title' && f.event === 'miss')
  const warned = searches.some((f) => f?.hasSearchWarn || f?.reason === 'search_warning')
  const empty = searches.length > 0 && searches.every((f) => f?.candidates === 0)
  const relaxed =
    searches.some((f) => f?.languageFiltered === true) &&
    searches.some((f) => f?.languageFiltered === false)
  const coverSkip = steps.find((f) => f?.stage === 'cover' && f.event === 'skip')
  function coverResult() {
    if (coverSkip?.code === 'cover_permission_denied') return t('plugin.coverDenied')
    if (coverSkip?.code === 'cover_sdk_unavailable') return t('plugin.coverUpdate')
    if (steps.some((f) => f?.code === 'thumbnail_unavailable'))
      return t('plugin.thumbnailUnavailable')
    if (steps.some((f) => f?.stage === 'cover_hash' && f.event === 'miss'))
      return t('plugin.coverMiss')
    return t(
      steps.some((f) => f?.stage === 'cover') ? 'plugin.coverUnavailable' : 'plugin.coverNotTried',
    )
  }
  return (
    <div className="plugin-result" role="status">
      <strong>{t('plugin.noMatch')}</strong>
      <div>
        {warned
          ? t('failure.warning')
          : empty
            ? t('plugin.titleEmpty', { count: searches.length })
            : searches.length > 0
              ? t('plugin.titleUncertain')
              : null}{' '}
        {!warned && empty && relaxed && t('plugin.languageRemoved')} {coverResult()}
      </div>
      {!warned && (
        <div>
          {searches.some((f) => f?.expunged) ? t('plugin.tryNormalSearch') : t('plugin.tryUrl')}
        </div>
      )}
    </div>
  )
}

export function PluginLogs({ logs, showEmpty }: { logs?: PluginLog[]; showEmpty?: boolean }) {
  const { t } = useI18n()
  const entries = Array.isArray(logs)
    ? logs.filter(
        (log) =>
          log && ['info', 'warn', 'error'].includes(log.level) && typeof log.message === 'string',
      )
    : []
  if (!entries.length) return showEmpty ? <p>{t('plugin.noLogs')}</p> : null
  const steps = runSteps(t, entries)
  const technical = entries.some((l) => isLookup(l) || logFields(l.fields).length)
  return (
    <div className="plugin-logs">
      <strong>{t('plugin.logs')}</strong>
      <ol aria-label={t('plugin.logs')}>
        {steps.map(({ level, badge, text, detail }, i) => (
          <li className="plugin-log-line" key={i}>
            <span className="badge" data-level={level}>
              {badge}
            </span>
            <span>
              <span>{text}</span>
              {detail && <small>{detail}</small>}
            </span>
          </li>
        ))}
      </ol>
      {technical && (
        <details>
          <summary>{t('plugin.logDetails', { count: entries.length })}</summary>
          {entries.map(({ level, message, fields }, i) => (
            <code className="plugin-log-raw" key={i}>
              {level} {message}
              {logFields(fields).map(([key, value]) => (
                <span key={key}>{` ${key}=${value}`}</span>
              ))}
            </code>
          ))}
        </details>
      )}
    </div>
  )
}

export function UnchangedResult({ run }: { run: PluginRun }) {
  const { t } = useI18n()
  const steps = run.logs?.filter(isLookup) ?? []
  const event = steps.at(-1)?.fields
  if (event?.stage === 'lookup' && event.event === 'no_match') return <LookupMiss logs={steps} />
  if (event?.stage === 'gdata' && event.event === 'hit') return <p>{t('plugin.upToDate')}</p>
  return <p>{t('plugin.noChanges')}</p>
}

function PluginRequestError({ error }: { error: Error }) {
  const { t } = useI18n()
  const failure = error instanceof ApiError ? error : null
  const id = failure?.jobId
  const history = useQuery({
    queryKey: ['plugin-runs', 'failure', id],
    enabled: !!id,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      const { items } = await api.listPluginRuns({ job_id: id, limit: 1 }, signal)
      return items?.find((run) => run.job_id === id) ?? null
    },
  })
  const run = history.error ? null : history.data
  const generic = failure?.status === 503 && (!failure.code || failure.code === 'unavailable')
  const code = generic && run?.error_code ? run.error_code : failure?.code
  const message =
    failureAdvice(t, run?.logs, code) ??
    (generic && (!code || code === 'unavailable')
      ? t('plugin.serviceError')
      : formatApiError({ code, status: failure?.status }, t))
  return (
    <>
      <div className="alert" role="alert">
        {message}{' '}
        {failure && (
          <code>
            HTTP {failure.status}
            {code && ` · ${code}`}
          </code>
        )}{' '}
        {id && (
          <Link className="text-link" to={jobLink(id)}>
            {t('jobs.plugin.runs')}
          </Link>
        )}
      </div>
      {id &&
        (history.isPending ? (
          <Loading />
        ) : history.error ? (
          <ErrorBox error={history.error} />
        ) : (
          <PluginLogs logs={run?.logs} showEmpty />
        ))}
    </>
  )
}

function refreshRuns(client: QueryClient, appliedArchiveId?: string) {
  const keys: string[][] = [['plugin-runs']]
  if (appliedArchiveId)
    keys.push(['archive', appliedArchiveId], ['archives'], ['categories'], ['libraries'])
  return Promise.all(keys.map((queryKey) => client.invalidateQueries({ queryKey })))
}

// Only historical previews in the admin console still need a decision.
export function useRunDecision() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ id, apply }: { id: string; apply: boolean }) =>
      apply ? api.applyPluginRun(id) : api.rejectPluginRun(id),
    onSuccess: (run) =>
      refreshRuns(client, run.apply_status === 'applied' ? run.archive_id : undefined),
  })
}

type Target = Pick<Archive, 'id' | 'library_id'>
type Props =
  | {
      archive: Target & Pick<Archive, 'can_manage'>
      role?: User['role']
      batch?: never
      userId: string
      iconOnly?: boolean
      onApplied?: () => void
    }
  | { batch: Target[]; userId: string; archive?: never; role?: never; onApplied?: never }
export function RunPluginButton(props: Props) {
  const { button, quickButton, dialog } = useRunPlugin(props)
  return (
    <>
      {button}
      {quickButton}
      {dialog}
    </>
  )
}

// The batch trigger lives in a popover, but its dialog must be rendered outside it.
export function useRunPlugin(props: Props) {
  const { t } = useI18n(),
    [open, setOpen] = useState(false)
  const library = props.archive?.library_id
  const lastId = useLastPlugin(props.userId)
  const targets = props.batch ?? [props.archive]
  const allowed = props.batch ? targets.length > 0 : props.archive.can_manage
  const configs = useQuery({
    queryKey: ['plugin-configs', library ?? 'all'],
    queryFn: () => api.pluginConfigs(library),
    enabled: allowed && (!!props.batch || open || !!lastId),
    staleTime: 0,
  })
  const { eligible, preferred, quick } = pluginChoices(configs.data, targets, lastId)
  // Keep one mutation across the two entry points: a quick miss opens the
  // same retry form with the actual result/error, without replaying the request.
  const start = usePluginExecution(props)
  const applied = !open && !!start.data?.run && start.variables?.config.id === quick?.id
  useEffect(() => {
    if (!applied) return
    const timer = window.setTimeout(start.reset, 2500)
    return () => window.clearTimeout(timer)
  }, [applied, start.reset])
  if (!allowed || (props.batch && !eligible.length))
    return { button: null, quickButton: null, dialog: null }
  const runtime = configs.data?.runtime
  const title = t('plugin.run')
  const iconOnly = props.archive && props.iconOnly
  let status
  if (configs.isPending || (configs.isFetching && (props.archive || !eligible.length)))
    status = <Loading />
  else if (configs.error) status = <ErrorBox error={configs.error} retry={configs.refetch} />
  else if (runtime?.enabled === false) status = <p role="status">{t('plugin.runtimeDisabled')}</p>
  else if (runtime?.available === false)
    status = (
      <div className="actions">
        <p role="status">{t('errors.plugin_runtime_unavailable')}</p>
        <button className="btn-compact" onClick={() => configs.refetch()}>
          <Refresh /> {t('common.refresh')}
        </button>
      </div>
    )
  else if (!eligible.length)
    status = (
      <div role="status">
        {t('plugin.noRunnableConfigs')}{' '}
        {props.archive && props.role === 'admin' ? (
          <Link className="text-link" to="/settings?tab=plugins">
            {t('plugin.openSettings')}
          </Link>
        ) : (
          t('plugin.contactAdmin')
        )}
      </div>
    )
  const button = (
    <button
      type="button"
      className={iconOnly ? 'icon-btn' : props.archive ? 'btn-compact' : undefined}
      aria-label={title}
      title={title}
      disabled={start.isPending}
      onClick={() => {
        start.reset()
        setOpen(true)
        if (props.archive && lastId) void configs.refetch()
      }}
    >
      {props.archive && <Puzzle />}
      {!iconOnly && t('plugin.run.short')}
    </button>
  )
  const quickButton = quick && !configs.error && (
    <button
      type="button"
      className="btn-compact plugin-quick"
      title={`${t('plugin.quickRun')} · ${quick.name}`}
      disabled={start.isPending || configs.isFetching}
      aria-busy={start.isPending}
      onClick={() =>
        start.mutate(
          { config: quick },
          {
            onSuccess: ({ run }) => {
              if (
                !run ||
                run.status === 'failed' ||
                isUnchangedRun(run) ||
                run.apply_status !== 'applied'
              )
                setOpen(true)
            },
            onError: () => setOpen(true),
          },
        )
      }
    >
      {applied ? <Check /> : <Zap />}
      <span className="action-label" aria-live="polite">
        <span aria-hidden={applied}>{t('plugin.quickRun')}</span>
        <span aria-hidden={!applied}>{t('plugin.applied')}</span>
      </span>
      <small className="truncate">{quick.name}</small>
    </button>
  )
  const dialog = open && (
    <RunPluginDialog
      {...props}
      start={start}
      configs={eligible}
      preferred={preferred?.id}
      status={status}
      close={() => {
        start.reset()
        setOpen(false)
      }}
    />
  )
  return { button, quickButton, dialog, busy: start.isPending }
}

function TemporaryInputs({ schema }: { schema: RunInputSchema }) {
  const { t } = useI18n()
  return (
    <fieldset className="plugin-inputs stack">
      <legend>{t('plugin.temporaryInputs')}</legend>
      {schema.title && <strong>{schema.title}</strong>}
      {schema.description && <p>{schema.description}</p>}
      {Object.entries(schema.properties).map(([key, field]) => {
        const required = schema.required?.includes(key)
        const attrs = { name: `input.${key}`, required }
        const options = field.enum ?? (field.type === 'boolean' ? [true, false] : null)
        return (
          <label key={key}>
            {field.title || key}
            {required && ' *'}
            {options ? (
              <select {...attrs} defaultValue="">
                <option value="">—</option>
                {options.map((value, i) => (
                  <option key={i} value={field.enum ? i : String(value)}>
                    {value === '' ? '""' : String(value)}
                  </option>
                ))}
              </select>
            ) : field.type === 'string' ? (
              <input {...attrs} type="text" pattern={required ? '.*\\S.*' : undefined} />
            ) : (
              <input {...attrs} type="number" step={field.type === 'integer' ? 1 : 'any'} />
            )}
            {field.description && <small>{field.description}</small>}
          </label>
        )
      })}
    </fieldset>
  )
}

function readInputs(schema: RunInputSchema | null | undefined, data: FormData) {
  const input: Record<string, unknown> = Object.create(null)
  for (const [key, field] of Object.entries(schema?.properties ?? {})) {
    const raw = data.get(`input.${key}`)
    if (typeof raw !== 'string' || !raw.trim()) continue
    if (field.enum) input[key] = field.enum[Number(raw)]
    else if (field.type === 'boolean') input[key] = raw === 'true'
    else input[key] = field.type === 'string' ? raw : Number(raw)
  }
  return input
}

function batchDelaySeconds(key: string) {
  try {
    const raw = localStorage.getItem(key)
    if (raw && /^\d+$/.test(raw)) {
      const ms = Number(raw)
      if (ms <= 600_000 && ms % 100 === 0) return ms / 1000
    }
  } catch {
    // Storage may be disabled in this browser.
  }
  return 8
}

function batchDelayKey(userId: string, config: RunnableConfig) {
  return `nitold.batchDelayMs.${userId}.${config.plugin_key || config.plugin_id || config.id}`
}

function usePluginExecution({ archive, batch, userId, onApplied }: Props) {
  const client = useQueryClient()
  return useMutation({
    gcTime: 0,
    mutationFn: async ({ config, data }: { config: RunnableConfig; data?: FormData }) => {
      if (batch) {
        const delayKey = batchDelayKey(userId, config)
        const delayMs = Math.round(
          (data ? Number(data.get('delay')) : batchDelaySeconds(delayKey)) * 1000,
        )
        const result = await api.startPluginBatch({
          config_id: config.id,
          archive_ids: batch.map((a) => a.id),
          dry_run: false,
          delay_ms: delayMs,
        })
        rememberPlugin(userId, config.id)
        try {
          localStorage.setItem(delayKey, String(delayMs))
        } catch {
          // The batch is already queued even if this preference cannot be saved.
        }
        void client.invalidateQueries({ queryKey: ['jobs'] })
        return { job: result.job.id }
      }
      const input = data && readInputs(config.input_schema, data)
      const run = await api.runPlugin({
        config_id: config.id,
        archive_id: archive.id,
        dry_run: false,
        ...(input && Object.keys(input).length ? { input } : {}),
      })
      rememberPlugin(userId, config.id)
      const applied = run.apply_status === 'applied' && run.status !== 'failed'
      void refreshRuns(client, applied ? archive.id : undefined)
      if (applied) onApplied?.()
      return { run }
    },
  })
}

function RunPluginDialog({
  configs,
  preferred,
  start,
  status,
  close,
  archive,
  batch,
  userId,
  role,
}: Props & {
  configs: RunnableConfig[]
  preferred?: string
  start: ReturnType<typeof usePluginExecution>
  status: ReactNode
  close: () => void
}) {
  const { t } = useI18n(),
    fieldMessages = useRequiredFieldMessages()
  const [choice, setSelected] = useState(start.variables?.config.id)
  const selected = choice ?? preferred
  const config = configs.find((c) => c.id === selected)
  const schema = archive && config?.input_schema
  const delayKey = config ? batchDelayKey(userId, config) : ''
  const { run, job } = start.data ?? {}
  const failed = run?.status === 'failed'
  const unchanged = !!run && isUnchangedRun(run)
  const canStart = (!run || failed || unchanged) && !job
  const busy = start.isPending
  if (status && !run && !job && !busy)
    return (
      <Dialog title={t('plugin.run')} close={close}>
        <div className="plugin-form stack">{status}</div>
      </Dialog>
    )
  return (
    <Dialog title={t('plugin.run')} close={close} busy={busy}>
      <form
        className="plugin-run"
        {...fieldMessages}
        autoComplete="off"
        onSubmit={(e) => {
          e.preventDefault()
          if (config && canStart && !busy)
            start.mutate({ config, data: new FormData(e.currentTarget) })
        }}
      >
        <fieldset className="plugin-form stack" disabled={busy}>
          {job ? (
            <div className="notice" role="status">
              {t('plugin.queued')} ·{' '}
              <Link className="text-link" to={jobLink(job)} state={{ back: '/' + location.search }}>
                {t('plugin.trackBatch')}
              </Link>
            </div>
          ) : (
            <>
              {batch && <p>{t('plugin.batchCount', { count: batch.length })}</p>}
              <label>
                {t('plugin.configuration')}
                <select
                  value={selected}
                  onChange={(e) => {
                    setSelected(e.target.value)
                    start.reset()
                  }}
                >
                  {configs.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                      {archive && ` · ${t(c.library_id ? 'reader.library' : 'categories.global')}`}
                      {archive && c.version && ` · v${c.version}`}
                    </option>
                  ))}
                </select>
              </label>
              {config?.builtin_differs && (
                <div className="notice" role="status">
                  {t('plugin.resyncHint')}{' '}
                  {role === 'admin' ? (
                    <Link className="text-link" to="/settings?tab=plugins">
                      {t('plugin.openSettings')}
                    </Link>
                  ) : (
                    t('plugin.contactAdmin')
                  )}
                </div>
              )}
              {archive && config?.description && !run && !start.isError && (
                <small>{config.description}</small>
              )}
              {unchanged && <UnchangedResult run={run} />}
              {canStart && schema && <TemporaryInputs key={selected} schema={schema} />}
              {batch && (
                <label>
                  {t('plugin.batchDelay')}
                  <input
                    type="number"
                    inputMode="decimal"
                    min={0}
                    max={600}
                    step={0.1}
                    required
                    key={delayKey}
                    name="delay"
                    defaultValue={batchDelaySeconds(delayKey)}
                  />
                  <small>{t('plugin.batchDelayHint')}</small>
                </label>
              )}
              {failed ? (
                <RunFailure run={run} />
              ) : (
                !unchanged &&
                run?.apply_status === 'applied' && (
                  <>
                    <div className="notice" role="status">
                      {t('plugin.applySuccess')}
                    </div>
                    {run.patch_diff && <PatchPreview diff={run.patch_diff} />}
                  </>
                )
              )}
              <PluginLogs key={run?.id} logs={run?.logs} showEmpty={failed || unchanged} />
            </>
          )}
          {start.error && <PluginRequestError error={start.error} />}
          {!job && (
            <div className="actions dialog-actions">
              {canStart ? (
                <button type="submit" className="primary" disabled={!config}>
                  {t(
                    batch
                      ? 'plugin.startBatch'
                      : failed || unchanged || start.isError
                        ? 'common.retry'
                        : 'common.run',
                  )}
                </button>
              ) : (
                <button type="button" className="ghost" onClick={close}>
                  {t('common.close')}
                </button>
              )}
            </div>
          )}
        </fieldset>
      </form>
    </Dialog>
  )
}
