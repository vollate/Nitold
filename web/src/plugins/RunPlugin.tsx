import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { jobLink } from '../api/links'
import { api } from '../api/client'
import type { Archive, PluginDiff, PluginRun, RunnableConfig } from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox } from '../ui'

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

export function useRunDecision(done?: () => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ id, apply }: { id: string; apply: boolean }) =>
      apply ? api.applyPluginRun(id) : api.rejectPluginRun(id),
    onSuccess: async (run) => {
      const keys: string[][] = [['plugin-runs']]
      if (run.apply_status === 'applied') keys.push(['archive', run.archive_id], ['archives'])
      await Promise.all(keys.map((queryKey) => client.invalidateQueries({ queryKey })))
      done?.()
    },
  })
}

type Target = Pick<Archive, 'id' | 'library_id'>
type Props = { archive: Target; batch?: never } | { batch: Target[]; archive?: never }
// Mounted only for manageable works. Library-scoped configs must cover the entire selection.
export function RunPluginButton(props: Props) {
  const { t } = useI18n(),
    [open, setOpen] = useState(false)
  const library = props.archive?.library_id
  const configs = useQuery({
    queryKey: ['plugin-configs', library ?? 'all'],
    queryFn: () => api.pluginConfigs(library),
  })
  const targets = props.batch ?? [props.archive]
  const eligible = (configs.data?.items ?? []).filter(
    (c) => c.enabled && (!c.library_id || targets.every((a) => a.library_id === c.library_id)),
  )
  if (!eligible.length) return null
  return (
    <>
      <button onClick={() => setOpen(true)}>{t('plugin.run')}</button>
      {open && <RunPluginDialog {...props} configs={eligible} close={() => setOpen(false)} />}
    </>
  )
}

function RunPluginDialog({
  configs,
  close,
  archive,
  batch,
}: Props & { configs: RunnableConfig[]; close: () => void }) {
  const { t } = useI18n(),
    client = useQueryClient()
  const [selected, setSelected] = useState(configs[0].id),
    [dry, setDry] = useState(true)
  const [preview, setPreview] = useState<PluginRun>(),
    [job, setJob] = useState('')
  const start = useMutation({
    mutationFn: async () => {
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
          await api.runPlugin({ config_id: selected, archive_id: archive.id, dry_run: true }),
        )
        void client.invalidateQueries({ queryKey: ['plugin-runs'] })
      }
    },
  })
  const failed = preview?.status === 'failed'
  const decision = useRunDecision(close),
    busy = start.isPending || decision.isPending
  return (
    <Dialog title={t('plugin.run')} close={close} busy={busy}>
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
                }}
                disabled={!!preview && !failed}
              >
                {configs.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
            </label>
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
          {(!preview || failed) && !job && (
            <button
              className="primary"
              disabled={!configs.some((c) => c.id === selected)}
              onClick={() => start.mutate()}
            >
              {t(batch ? 'plugin.startBatch' : failed ? 'common.retry' : 'plugin.dry')}
            </button>
          )}
          {!failed && preview?.apply_status === 'preview' && (
            <>
              <button
                className="primary"
                onClick={() => decision.mutate({ id: preview.id, apply: true })}
              >
                {t('plugin.apply')}
              </button>
              <button onClick={() => decision.mutate({ id: preview.id, apply: false })}>
                {t('plugin.discard')}
              </button>
            </>
          )}
          <button onClick={close}>{t('common.close')}</button>
        </div>
      </fieldset>
    </Dialog>
  )
}
