import { type ReactNode, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { jobLink } from '../api/links'
import { api } from '../api/client'
import type {
  Archive,
  PluginDiff,
  PluginLog,
  PluginRun,
  RunnableConfig,
  RunInputSchema,
  User,
} from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading, useRequiredFieldMessages } from '../ui'
import { Puzzle, Refresh } from '../ui/Icons'

export function PatchPreview({ diff }: { diff: PluginDiff }) {
  const { t } = useI18n()
  const { patch, before } = diff
  const fields = (['title', 'description', 'sourceUrl', 'coverPageNo'] as const).filter(
    (k) => k in patch,
  )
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

export function PluginLogs({ logs }: { logs?: PluginLog[] }) {
  const { t } = useI18n()
  if (!logs?.length) return null
  return (
    <div className="plugin-logs" role="status">
      <strong>{t('plugin.logs')}</strong>
      {logs.map(({ level, message, fields }, i) => (
        <div key={i}>
          <span className="badge" data-level={level}>
            {level.toUpperCase()}
          </span>
          <span>
            {message}
            {fields &&
              Object.entries(fields).map(([key, value]) => (
                <small key={key}>{` ${key}=${value}`}</small>
              ))}
          </span>
        </div>
      ))}
    </div>
  )
}

export function useRunDecision(done?: (run: PluginRun) => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ id, apply }: { id: string; apply: boolean }) =>
      apply ? api.applyPluginRun(id) : api.rejectPluginRun(id),
    onSuccess: async (run) => {
      const keys: string[][] = [['plugin-runs']]
      if (run.apply_status === 'applied')
        keys.push(['archive', run.archive_id], ['archives'], ['categories'], ['libraries'])
      // The reader holds its own snapshot; refresh it alongside the active queries.
      const refresh = Promise.all(keys.map((queryKey) => client.invalidateQueries({ queryKey })))
      done?.(run)
      await refresh
    },
  })
}

type Target = Pick<Archive, 'id' | 'library_id'>
type Props =
  | {
      archive: Target
      role?: User['role']
      batch?: never
      iconOnly?: boolean
      onApplied?: () => void
    }
  | { batch: Target[]; archive?: never }
export function RunPluginButton(props: Props) {
  const { button, dialog } = useRunPlugin(props)
  return (
    <>
      {button}
      {dialog}
    </>
  )
}

// The batch trigger lives in a popover, but its dialog must be rendered outside it.
export function useRunPlugin(props: Props) {
  const { t } = useI18n(),
    [open, setOpen] = useState(false),
    [applied, setApplied] = useState(false)
  const library = props.archive?.library_id
  const configs = useQuery({
    queryKey: ['plugin-configs', library ?? 'all'],
    queryFn: () => api.pluginConfigs(library),
    enabled: props.batch ? props.batch.length > 0 : open,
    // Refresh runtime availability and input schemas on each manual invocation.
    ...(props.archive && { staleTime: 0 }),
  })
  const targets = props.batch ?? [props.archive]
  const eligible = (configs.data?.items ?? []).filter(
    (c) =>
      c.enabled &&
      !c.types?.includes('login') &&
      (!c.library_id || targets.every((a) => a.library_id === c.library_id)),
  )
  if (props.batch && (!targets.length || !eligible.length)) return { button: null, dialog: null }
  const runtime = configs.data?.runtime
  const title = t('plugin.run')
  const iconOnly = props.archive && props.iconOnly
  function close(run?: PluginRun) {
    const success = run?.apply_status === 'applied'
    if (success && props.archive) props.onApplied?.()
    setApplied(success)
    setOpen(false)
  }
  let status
  if (configs.isPending || (configs.isFetching && (props.archive || !eligible.length)))
    status = <Loading />
  else if (configs.error) status = <ErrorBox error={configs.error} retry={configs.refetch} />
  else if (runtime?.enabled === false) status = <p role="status">{t('plugin.runtimeDisabled')}</p>
  else if (runtime?.available === false)
    status = (
      <div className="actions">
        <p role="status">{t('plugin.runtimeUnavailable')}</p>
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
      onClick={() => {
        setApplied(false)
        setOpen(true)
      }}
    >
      {props.archive ? (
        <>
          <Puzzle />
          {!iconOnly && t('plugin.run.short')}
        </>
      ) : (
        title
      )}
    </button>
  )
  const dialog = (
    <>
      {applied && (
        <small className={iconOnly ? 'sr-only' : undefined} role="status">
          {t('plugin.applySuccess')}
        </small>
      )}
      {open && <RunPluginDialog {...props} configs={eligible} status={status} close={close} />}
    </>
  )
  return { button, dialog }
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

function RunPluginDialog({
  configs,
  status,
  close,
  archive,
  batch,
}: Props & { configs: RunnableConfig[]; status: ReactNode; close: (run?: PluginRun) => void }) {
  const { t } = useI18n(),
    client = useQueryClient(),
    fieldMessages = useRequiredFieldMessages()
  const [selected = configs[0]?.id, setSelected] = useState<string>(),
    [dry, setDry] = useState(true)
  const [preview, setPreview] = useState<PluginRun>(),
    [job, setJob] = useState('')
  const config = configs.find((c) => c.id === selected)
  const schema = archive && config?.input_schema
  const start = useMutation({
    gcTime: 0,
    mutationFn: async (input: Record<string, unknown>) => {
      if (batch) {
        const result = await api.startPluginBatch({
          config_id: selected,
          archive_ids: batch.map((a) => a.id),
          dry_run: dry,
        })
        setJob(result.job.id)
        void client.invalidateQueries({ queryKey: ['jobs'] })
      } else {
        setPreview(
          await api.runPlugin({
            config_id: selected,
            archive_id: archive.id,
            dry_run: true,
            ...(Object.keys(input).length ? { input } : {}),
          }),
        )
        void client.invalidateQueries({ queryKey: ['plugin-runs'] })
      }
    },
  })
  const failed = preview?.status === 'failed'
  const canStart = (!preview || failed) && !job
  const canDecide = !failed && preview?.apply_status === 'preview'
  const decision = useRunDecision(close),
    busy = start.isPending || decision.isPending
  if (status && !preview && !job && !busy)
    return (
      <Dialog title={t('plugin.run')} close={close}>
        <div className="plugin-form stack">{status}</div>
      </Dialog>
    )
  return (
    <Dialog title={t('plugin.run')} close={close} busy={busy}>
      <form
        {...fieldMessages}
        autoComplete="off"
        onSubmit={(e) => {
          e.preventDefault()
          if (config && canStart && !busy)
            start.mutate(readInputs(schema, new FormData(e.currentTarget)))
        }}
      >
        <fieldset className="plugin-form stack" disabled={busy}>
          {job ? (
            <div className="notice" role="status">
              {t('plugin.queued')} ·{' '}
              <Link className="text-link" to={jobLink(job)} state={{ back: '/' + location.search }}>
                {t('settings.tab.jobs')} →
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
                    setPreview(undefined)
                    start.reset()
                  }}
                  disabled={!!preview && !failed}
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
              {archive && config?.description && <p>{config.description}</p>}
              {canStart && schema && <TemporaryInputs key={selected} schema={schema} />}
              {batch && (
                <label>
                  {t('plugin.mode')}
                  <select
                    value={dry ? 'preview' : 'apply'}
                    onChange={(e) => setDry(e.target.value === 'preview')}
                  >
                    <option value="preview">{t('plugin.dry')}</option>
                    <option value="apply">{t('plugin.auto')}</option>
                  </select>
                </label>
              )}
              {failed ? (
                <div className="alert" role="alert">
                  {t('jobs.status.failed')}
                  {preview.error_code && (
                    <>
                      {' '}
                      · <code>{preview.error_code}</code>
                    </>
                  )}
                </div>
              ) : (
                preview?.patch_diff && <PatchPreview diff={preview.patch_diff} />
              )}
              <PluginLogs logs={preview?.logs} />
            </>
          )}
          {(start.error || decision.error) && <ErrorBox error={start.error || decision.error} />}
          {(canStart || canDecide) && (
            <div className="actions dialog-actions">
              {canStart && (
                <button type="submit" className="primary" disabled={!config}>
                  {t(batch ? 'plugin.startBatch' : failed ? 'common.retry' : 'plugin.dry')}
                </button>
              )}
              {canDecide && (
                <>
                  <button
                    type="button"
                    className="ghost"
                    onClick={() => decision.mutate({ id: preview.id, apply: false })}
                  >
                    {t('plugin.discard')}
                  </button>
                  <button
                    type="button"
                    className="primary"
                    onClick={() => decision.mutate({ id: preview.id, apply: true })}
                  >
                    {t('plugin.apply')}
                  </button>
                </>
              )}
            </div>
          )}
        </fieldset>
      </form>
    </Dialog>
  )
}
