import { type ReactNode, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { jobLink } from '../api/links'
import { api } from '../api/client'
import type {
  Archive,
  PluginDiff,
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

export function useRunDecision(done?: (run: PluginRun) => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ id, apply }: { id: string; apply: boolean }) =>
      apply ? api.applyPluginRun(id) : api.rejectPluginRun(id),
    onSuccess: async (run) => {
      const keys: string[][] = [['plugin-runs']]
      if (run.apply_status === 'applied')
        keys.push(['archive', run.archive_id], ['archives'], ['categories'], ['libraries'])
      await Promise.all(keys.map((queryKey) => client.invalidateQueries({ queryKey })))
      done?.(run)
    },
  })
}

type Target = Pick<Archive, 'id' | 'library_id'>
type Props =
  { archive: Target; role?: User['role']; batch?: never } | { batch: Target[]; archive?: never }
// Mounted only for manageable works. Library-scoped configs must cover the entire selection.
export function RunPluginButton(props: Props) {
  const { t } = useI18n(),
    [open, setOpen] = useState(false),
    [applied, setApplied] = useState(false)
  const library = props.archive?.library_id
  const configs = useQuery({
    queryKey: ['plugin-configs', library ?? 'all'],
    queryFn: () => api.pluginConfigs(library),
    enabled: open || !!props.batch,
    // Refresh runtime availability and input schemas on each manual invocation.
    ...(props.archive && { staleTime: 0 }),
  })
  const targets = props.batch ?? [props.archive]
  const eligible = (configs.data?.items ?? []).filter(
    (c) => c.enabled && (!c.library_id || targets.every((a) => a.library_id === c.library_id)),
  )
  if (props.batch && !eligible.length) return null
  const runtime = configs.data?.runtime
  const title = t('plugin.run')
  function close(run?: PluginRun) {
    setApplied(run?.apply_status === 'applied')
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
  return (
    <>
      <button
        type="button"
        className={props.archive ? 'btn-compact' : undefined}
        aria-label={title}
        title={title}
        onClick={() => {
          setApplied(false)
          setOpen(true)
        }}
      >
        {props.archive ? (
          <>
            <Puzzle /> {t('plugin.run.short')}
          </>
        ) : (
          title
        )}
      </button>
      {applied && <small role="status">{t('plugin.applySuccess')}</small>}
      {open && <RunPluginDialog {...props} configs={eligible} status={status} close={close} />}
    </>
  )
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
  const decision = useRunDecision(close),
    busy = start.isPending || decision.isPending
  if (status && !preview && !job && !busy)
    return (
      <Dialog title={t('plugin.run')} close={close}>
        <div className="plugin-form stack">
          {status}
          <button onClick={() => close()}>{t('common.close')}</button>
        </div>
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
            </>
          )}
          {(start.error || decision.error) && <ErrorBox error={start.error || decision.error} />}
          <div className="actions">
            {canStart && (
              <button type="submit" className="primary" disabled={!config}>
                {t(batch ? 'plugin.startBatch' : failed ? 'common.retry' : 'plugin.dry')}
              </button>
            )}
            {!failed && preview?.apply_status === 'preview' && (
              <>
                <button
                  type="button"
                  className="primary"
                  onClick={() => decision.mutate({ id: preview.id, apply: true })}
                >
                  {t('plugin.apply')}
                </button>
                <button
                  type="button"
                  onClick={() => decision.mutate({ id: preview.id, apply: false })}
                >
                  {t('plugin.discard')}
                </button>
              </>
            )}
            <button type="button" onClick={() => close()}>
              {t('common.close')}
            </button>
          </div>
        </fieldset>
      </form>
    </Dialog>
  )
}
