import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, admin } from '../api/client'
import { ScanSummary } from './ScanSummary'
import { JobMonitor, terminal } from './Jobs'
import type { AdminLibrary, LibraryBase, JobDTO, Scan } from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading, useRequiredFieldMessages } from '../ui'
import { Plus } from '../ui/Icons'
import {
  Form,
  SubjectSelect,
  subject,
  ToastRegion,
  useActions,
  useConfirmation,
  useDirectory,
  useLibraries,
  val,
  who,
} from './shared'

function ScanTools({ id }: { id: string }) {
  const { t } = useI18n()
  const [report, setReport] = useState<Scan>(),
    [job, setJob] = useState<JobDTO>(),
    [pending, setPending] = useState<'background' | 'sync'>(),
    { run, feedback } = useActions()
  const jobs = useQuery({
    queryKey: ['jobs', 'library', id],
    queryFn: () => api.listJobs({ library_id: id, limit: 5 }),
    refetchInterval: 5000,
  })
  const active = jobs.data?.items.find((j) => j.kind === 'library.scan' && !terminal(j))
  useEffect(() => {
    if (active) setJob((previous) => (previous?.id === active.id ? previous : active))
  }, [active])
  const scanDisabled = !!pending || jobs.isPending || !!(job && !terminal(job))
  async function scan(mode: 'background' | 'sync') {
    setPending(mode)
    if (mode === 'background') {
      await run(async () => {
        setJob((await api.startScanJob(id)).job)
        setReport(undefined)
      }, 'libraries.scanSubmitted')
    } else {
      await run(async () => setReport(await api.scan(id)), 'libraries.scanComplete')
    }
    setPending(undefined)
  }
  return (
    <div className="scan">
      <div className="actions">
        <button
          className="primary"
          aria-busy={pending === 'background'}
          disabled={scanDisabled}
          onClick={() => scan('background')}
        >
          {t('libraries.startScan')}
        </button>
        <Link
          className="button"
          to={'/?' + new URLSearchParams({ library_id: id, untaggedonly: '1' })}
        >
          {t('libraries.organize')}
        </Link>
        <button aria-busy={pending === 'sync'} disabled={scanDisabled} onClick={() => scan('sync')}>
          {t('libraries.scanNow')}
        </button>
      </div>
      {pending && <small role="status">{t('libraries.scanning')}</small>}
      {feedback}
      {job && <JobMonitor key={job.id} initial={job} onUpdate={setJob} />}
      {report && (
        <div
          className="scan-report"
          data-status={report.failed ? 'warning' : 'succeeded'}
          role="status"
        >
          <b>{t('libraries.summary')}</b>
          <ScanSummary report={report} />
        </div>
      )}
    </div>
  )
}
function LibrarySummary({ library: l, count }: { library: LibraryBase; count?: number }) {
  const { t, locale } = useI18n()
  return (
    <div className="library-summary">
      <h2>{l.name}</h2>
      <div className="library-meta">
        <span className="badge mono">{l.root_path || t('libraries.root')}</span>
        {count !== undefined && (
          <span className="badge">
            {t('browser.count', { count: count.toLocaleString(locale) })}
          </span>
        )}
        {typeof l.default_label_visible === 'boolean' && (
          <span className="badge">
            {t(l.default_label_visible ? 'libraries.visible' : 'libraries.hidden')}
          </span>
        )}
        <span className="badge">
          {t(l.auto_timestamp_new_archives ? 'libraries.timestampOn' : 'libraries.timestampOff')}
        </span>
      </div>
    </div>
  )
}

export function ManagerLibraries() {
  const { t } = useI18n()
  const libs = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  if (libs.error) return <ErrorBox error={libs.error} retry={libs.refetch} />
  if (!libs.data) return <Loading />
  const managed = libs.data.items.filter((l) => l.can_manage)
  return (
    <div className="stack">
      {managed.map((l) => (
        <section className="panel" key={l.id}>
          <LibrarySummary library={l} count={l.archive_count} />
          <ScanTools id={l.id} />
        </section>
      ))}
      {!managed.length && <div className="empty">{t('libraries.empty')}</div>}
    </div>
  )
}
function LibraryFields({ library }: { library?: AdminLibrary }) {
  const { t } = useI18n()
  return (
    <>
      <div className="form-grid">
        <label>
          {t('common.name')}
          <input name="name" defaultValue={library?.name} required />
        </label>
        <label>
          {t('libraries.path')}
          <input
            name="root_path"
            defaultValue={library?.root_path}
            placeholder={t('libraries.pathHint')}
          />
        </label>
      </div>
      <label className="check">
        <input
          type="checkbox"
          name="visible"
          defaultChecked={library?.default_label_visible ?? true}
        />
        {t('libraries.visible')}
      </label>
      <label className="check">
        <input
          type="checkbox"
          name="auto_timestamp_new_archives"
          defaultChecked={library?.auto_timestamp_new_archives ?? false}
        />
        {t('libraries.autoTimestamp')}
      </label>
    </>
  )
}

function LibraryActions({ library }: { library: AdminLibrary }) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const client = useQueryClient()
  const [mode, setMode] = useState<'edit' | 'delete' | null>(null)
  async function refresh() {
    await Promise.all(
      [['admin', 'libraries'], ['libraries'], ['archives'], ['labels'], ['categories']].map(
        (queryKey) => client.invalidateQueries({ queryKey }),
      ),
    )
    setMode(null)
  }
  const update = useMutation({
    mutationFn: (data: FormData) =>
      admin.updateLibrary(library.id, {
        name: val(data, 'name'),
        root_path: val(data, 'root_path'),
        default_label_visible: data.has('visible'),
        auto_timestamp_new_archives: data.has('auto_timestamp_new_archives'),
      }),
    onSuccess: refresh,
  })
  const remove = useMutation({
    mutationFn: () => admin.deleteLibrary(library.id),
    onSuccess: refresh,
  })
  function cancel() {
    setMode(null)
    update.reset()
    remove.reset()
  }
  if (mode === 'edit')
    return (
      <form
        {...fieldMessages}
        onSubmit={(e) => {
          e.preventDefault()
          update.mutate(new FormData(e.currentTarget))
        }}
      >
        <fieldset disabled={update.isPending} className="panel stack">
          <LibraryFields library={library} />
          {update.error && <ErrorBox error={update.error} />}
          <div className="actions">
            <button className="primary" type="submit">
              {t('common.save')}
            </button>
            <button type="button" onClick={cancel}>
              {t('common.cancel')}
            </button>
          </div>
        </fieldset>
      </form>
    )
  return (
    <div className="actions">
      <button type="button" onClick={() => setMode('edit')}>
        {t('common.edit')}
      </button>
      <button type="button" className="danger" onClick={() => setMode('delete')}>
        {t('common.delete')}
      </button>
      {mode === 'delete' && (
        <Dialog
          title={t('libraries.deleteTitle', { name: library.name })}
          close={cancel}
          busy={remove.isPending}
        >
          <p>{t('libraries.deleteRecords')}</p>
          <p>
            <strong>{t('libraries.deleteFilesSafe')}</strong>
          </p>
          {remove.error && <ErrorBox error={remove.error} />}
          <div className="actions dialog-actions">
            <button
              type="button"
              className="ghost"
              autoFocus
              disabled={remove.isPending}
              onClick={cancel}
            >
              {t('common.cancel')}
            </button>
            <button
              type="button"
              className="danger"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              {t('common.confirmDelete')}
            </button>
          </div>
        </Dialog>
      )}
    </div>
  )
}

function GrantDisclosure({ library }: { library: AdminLibrary }) {
  const { t } = useI18n()
  // Load the directory on first use, not once per library on the scan screen.
  const [visited, setVisited] = useState(false)
  return (
    <details
      onToggle={(e) => {
        if (e.currentTarget.open) setVisited(true)
      }}
    >
      <summary>{t('libraries.grants', { count: library.grants?.length || 0 })}</summary>
      {visited && <LibraryGrants library={library} />}
    </details>
  )
}

function LibraryGrants({ library: l }: { library: AdminLibrary }) {
  const { t } = useI18n()
  const { users, groups } = useDirectory()
  const { confirm, dialog } = useConfirmation()
  const { run, busy, feedback } = useActions()
  if (users.error || groups.error)
    return (
      <ErrorBox
        error={users.error || groups.error}
        retry={() => {
          void users.refetch()
          void groups.refetch()
        }}
      />
    )
  if (!users.data || !groups.data) return <Loading />
  const us = users.data.items,
    gs = groups.data.items
  return (
    <>
      {dialog}
      {feedback}
      <fieldset disabled={busy}>
        <ul className="rows">
          {(l.grants || []).map((g) => (
            <li key={g.id}>
              <span>
                {who(g, us, gs, t)} ·{' '}
                {t(g.can_manage ? 'libraries.canManage' : 'libraries.canRead')}
              </span>
              <button
                className="danger"
                onClick={async () => {
                  if (await confirm(t('libraries.revoke'), `${l.name} · ${who(g, us, gs, t)}`))
                    void run(() => admin.revoke(l.id, g.id))
                }}
              >
                {t('libraries.revoke')}
              </button>
            </li>
          ))}
        </ul>
        <Form
          title={t('libraries.grantForm')}
          action={t('libraries.grant')}
          submit={(d) =>
            run(() => admin.grant(l.id, { ...subject(d), can_manage: d.has('manage') }))
          }
        >
          <SubjectSelect users={us} groups={gs} />
          <label className="check">
            <input type="checkbox" name="manage" />
            {t('libraries.allowManage')}
          </label>
        </Form>
      </fieldset>
    </>
  )
}

export function AdminLibraries() {
  const { t } = useI18n()
  const [creating, setCreating] = useState(false)
  const fieldMessages = useRequiredFieldMessages()
  const counts = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  const libs = useLibraries(),
    { run, busy, feedback } = useActions()
  if (libs.error) return <ErrorBox error={libs.error} retry={libs.refetch} />
  if (!libs.data) return <Loading />
  const archiveCounts = new Map(counts.data?.items.map((l) => [l.id, l.archive_count]))
  return (
    <>
      {!creating && feedback}
      <div className="library-head">
        <h2>{t('settings.tab.libraries')}</h2>
        <button className="primary" onClick={() => setCreating(true)}>
          <Plus size={15} className="inline-block" /> {t('libraries.create')}
        </button>
      </div>
      {creating && (
        <Dialog title={t('libraries.create')} busy={busy} close={() => setCreating(false)}>
          <form
            {...fieldMessages}
            onSubmit={async (e) => {
              e.preventDefault()
              const d = new FormData(e.currentTarget)
              if (
                await run(() =>
                  admin.createLibrary({
                    name: val(d, 'name'),
                    root_path: val(d, 'root_path') || undefined,
                    default_label_visible: d.has('visible'),
                    auto_timestamp_new_archives: d.has('auto_timestamp_new_archives'),
                  }),
                )
              )
                setCreating(false)
            }}
          >
            <fieldset disabled={busy} className="stack">
              <LibraryFields />
              <ToastRegion>{feedback}</ToastRegion>
              <div className="actions dialog-actions">
                <button type="button" className="ghost" onClick={() => setCreating(false)}>
                  {t('common.cancel')}
                </button>
                <button className="primary">{t('libraries.create')}</button>
              </div>
            </fieldset>
          </form>
        </Dialog>
      )}
      <fieldset disabled={busy} className="stack">
        {libs.data.items.map((l) => (
          <section key={l.id} className="panel">
            <div className="library-head">
              <LibrarySummary library={l} count={archiveCounts.get(l.id)} />
              <LibraryActions library={l} />
            </div>
            <ScanTools id={l.id} />
            <GrantDisclosure library={l} />
          </section>
        ))}
      </fieldset>
    </>
  )
}
