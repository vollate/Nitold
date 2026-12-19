import { useEffect, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { Toast } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { X } from '../ui/Icons'
import { ScopedArchiveList, useArchiveList, type ListScope } from './ArchiveList'

const units = [
  ['day', 86400],
  ['hour', 3600],
  ['minute', 60],
  ['second', 1],
] as const

// Preserve the exact retention period. Round countdowns down, never promising extra time.
function duration(seconds: number, locale: string, countdown = false) {
  const [unit, size] =
    units.find(([, size]) => (countdown ? seconds >= size : seconds % size === 0)) ?? units[3]
  return new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'long' }).format(
    Math.floor(seconds / size),
  )
}

function Expiry({ expires, now }: { expires: string; now: number }) {
  const { t, locale } = useI18n()
  const date = new Date(expires)
  const seconds = (date.getTime() - now) / 1000
  if (!Number.isFinite(seconds)) return null
  return (
    <small>
      <time dateTime={expires} title={date.toLocaleString(locale)}>
        {seconds <= 0
          ? t('trash.expired')
          : seconds < 60
            ? t('trash.soon')
            : t('trash.remaining', { duration: duration(seconds, locale, true) })}
      </time>
    </small>
  )
}

type Action = { type: 'restore' | 'delete'; ids: string[] } | { type: 'empty' }

function TrashList(scope: ListScope) {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const list = useArchiveList(scope, 'trash', api.listTrash)
  const { selected, total } = list
  const retention = list.data?.retention_seconds
  const [now, setNow] = useState(Date.now)
  const ticking = list.items.some((item) => item.expires_at)
  useEffect(() => {
    if (!ticking) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [ticking])

  const action = useMutation({
    mutationFn: async (op: Action) => {
      if (op.type === 'empty') return api.emptyTrash(scope.library?.id)
      return op.type === 'restore' ? api.restoreTrash(op.ids) : api.deleteTrash(op.ids)
    },
    onSuccess: async () => {
      list.clear()
      await Promise.all(
        [
          ['trash-archives'],
          ['archives'],
          ['libraries'],
          ['admin', 'libraries'],
          ['missing-archives'],
          ['categories'],
        ].map((queryKey) => client.invalidateQueries({ queryKey })),
      )
    },
  })
  const deleteLabel = t('common.deletePermanently', { count: selected.length })
  async function remove(all: boolean) {
    if (all ? !total : !selected.length) return
    const ok = await list.confirm(
      all ? t('trash.emptyBin') : deleteLabel,
      all
        ? t('trash.confirmEmpty', { scope: scope.library?.name ?? t('shell.allLibraries') })
        : t('trash.confirmDelete', { count: selected.length }),
    )
    if (ok) action.mutate(all ? { type: 'empty' } : { type: 'delete', ids: selected })
  }
  return (
    <section className="panel stack recycle-bin">
      {list.heading}
      <fieldset className="stack missing-controls" disabled={action.isPending}>
        {list.toolbar}
        {retention !== undefined && (
          <div className="notice trash-policy">
            {retention > 0
              ? t('trash.retention', { duration: duration(retention, locale) })
              : t('trash.noRetention')}
          </div>
        )}
        <div className="actions archive-actions">
          {list.selection}
          <button
            disabled={!selected.length}
            onClick={() => action.mutate({ type: 'restore', ids: selected })}
          >
            {t('trash.restoreSelected', { count: selected.length })}
          </button>
          <button className="danger" disabled={!selected.length} onClick={() => remove(false)}>
            {deleteLabel}
          </button>
          <button className="danger" disabled={!total} onClick={() => remove(true)}>
            {t('trash.emptyBin')}
          </button>
        </div>
        {list.renderRows(
          (item) => (
            <>
              <small>
                {t('trash.details', {
                  pages: item.page_count,
                  labels: item.label_count,
                  date: new Date(item.trashed_at).toLocaleString(locale),
                })}
              </small>
              {item.expires_at && <Expiry expires={item.expires_at} now={now} />}
            </>
          ),
          (item) => (
            <button
              type="button"
              className="btn-compact"
              onClick={() => action.mutate({ type: 'restore', ids: [item.id] })}
            >
              {t('trash.restore')}
            </button>
          ),
        )}
      </fieldset>
      {(action.error || action.data) && (
        <Toast>
          {action.error && <ErrorBox error={action.error} />}
          {action.data && (
            <div className="notice" role="status">
              {'restored' in action.data
                ? t('trash.restored', { count: action.data.restored })
                : t('trash.deleted', { count: action.data.deleted })}
            </div>
          )}
          <button
            type="button"
            className="icon-btn"
            aria-label={t('common.close')}
            onClick={action.reset}
          >
            <X />
          </button>
        </Toast>
      )}
      {list.dialog}
    </section>
  )
}

export default function RecycleBin({ isAdmin }: { isAdmin: boolean }) {
  return <ScopedArchiveList isAdmin={isAdmin} List={TrashList} />
}
