import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import type { Archive } from '../api/types'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'
import { ArrowDown, ArrowUp, GripVertical } from '../ui/Icons'

export function Reorder({ id, close }: { id: string; close: () => void }) {
  const { t } = useI18n(),
    client = useQueryClient(),
    [draft, setDraft] = useState<Archive[]>(),
    [drag, setDrag] = useState<string>()
  // The backend puts omitted members FIRST: never submit only the current page.
  const source = useQuery({
    queryKey: ['order', id],
    queryFn: async ({ signal }) => {
      const out: Archive[] = []
      for (;;) {
        const p = await api.listCategoryArchives(id, { limit: 100, offset: out.length }, signal)
        out.push(...p.items)
        if (out.length >= p.total || !p.items.length) return out
      }
    },
  })
  const rows = draft ?? source.data ?? []
  function move(from: number, to: number) {
    if (from < 0 || to < 0 || to >= rows.length || from === to) return
    const next = rows.slice(),
      [a] = next.splice(from, 1)
    next.splice(to, 0, a)
    setDraft(next)
  }
  const first = rows.findIndex((a, i) => a.id !== source.data?.[i]?.id),
    suffix = first < 0 ? [] : rows.slice(first).map((a) => a.id)
  const oversized = JSON.stringify({ archive_ids: suffix }).length > 32768
  const save = useMutation({
    mutationFn: () => api.reorderCategoryArchives(id, suffix),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['archives'] })
      close()
    },
  })
  return (
    <Dialog title={t('gallery.order')} close={close} busy={save.isPending}>
      {source.error ? (
        <ErrorBox error={source.error} retry={source.refetch} />
      ) : source.isPending ? (
        <Loading />
      ) : (
        <div className="reorder-body stack">
          <ol className="order-list">
            {rows.map((a, i) => (
              <li
                key={a.id}
                draggable={!save.isPending}
                onDragStart={() => setDrag(a.id)}
                onDragEnd={() => setDrag(undefined)}
                onDragOver={(e) => {
                  if (drag && !save.isPending) e.preventDefault()
                }}
                onDrop={(e) => {
                  e.preventDefault()
                  if (!drag || save.isPending) return
                  move(
                    rows.findIndex((x) => x.id === drag),
                    i,
                  )
                }}
              >
                <GripVertical size={16} className="drag-handle" />
                <span>{a.title}</span>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={t('gallery.up', { title: a.title })}
                  disabled={save.isPending || i === 0}
                  onClick={() => move(i, i - 1)}
                >
                  <ArrowUp size={15} />
                </button>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={t('gallery.down', { title: a.title })}
                  disabled={save.isPending || i === rows.length - 1}
                  onClick={() => move(i, i + 1)}
                >
                  <ArrowDown size={15} />
                </button>
              </li>
            ))}
          </ol>
          {oversized && <p>{t('gallery.orderLimit')}</p>}
          {save.error && <ErrorBox error={save.error} />}
          <div className="actions dialog-actions">
            <button type="button" className="ghost" disabled={save.isPending} onClick={close}>
              {t('common.cancel')}
            </button>
            <button
              type="button"
              className="primary"
              disabled={save.isPending || !suffix.length || oversized}
              onClick={() => save.mutate()}
            >
              {t('common.save')}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  )
}
