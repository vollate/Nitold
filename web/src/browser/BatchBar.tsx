import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { CategoryDTO } from '../api/types'
import { useI18n } from '../i18n'
import { isLocalProgressEnabled, markLocalReadStatus } from '../reader/localProgress'
import { Dialog, ErrorBox } from '../ui'
import { RunPluginButton } from '../plugins/RunPlugin'
import LabelSearch from '../LabelSearch'
import { MembershipPicker } from './MembershipPicker'
import { commonLabels, type Selection, type Selected } from './selection'

function EditLabels({
  items,
  close,
  saved,
}: {
  items: Selected[]
  close: () => void
  saved: () => void
}) {
  const { t } = useI18n(),
    [text, setText] = useState(''),
    [added, setAdded] = useState<string[]>([]),
    [remove, setRemove] = useState<string[]>([])
  const manageable = items.filter((a) => a.can_manage)
  const add = (value: string) => {
    const tag = value.trim()
    if (tag && !added.includes(tag) && added.length < 50) setAdded([...added, tag])
    setText('')
  }
  const all = [...new Set([...added, ...(text.trim() ? [text.trim()] : [])])],
    invalid =
      all.some((s) => ['untag', ':untag'].includes(s.normalize('NFKC').toLowerCase())) ||
      all.length > 50
  const mutation = useMutation({
    mutationFn: () =>
      api.batchUpdateLabels(
        manageable.map((a) => a.id),
        all,
        remove,
      ),
    onSuccess: saved,
  })
  return (
    <Dialog title={t('gallery.labels')} close={close} busy={mutation.isPending}>
      <fieldset className="stack" disabled={mutation.isPending}>
        <p>{t('gallery.manageable', { n: manageable.length, total: items.length })}</p>
        <label htmlFor="batch-tag">{t('drawer.addTag')}</label>
        <LabelSearch
          id="batch-tag"
          q={text}
          update={setText}
          acceptLabel={(l) => add(l.normalized_key)}
          submit={() => add(text)}
        />
        <button disabled={!text.trim() || added.length >= 50} onClick={() => add(text)}>
          {t('common.add')}
        </button>
        <div className="pills">
          {added.map((v) => (
            <button key={v} onClick={() => setAdded(added.filter((x) => x !== v))}>
              {v} ×
            </button>
          ))}
        </div>
        <strong>{t('gallery.removeCommon')}</strong>
        {commonLabels(manageable).map((l) => (
          <label className="check" key={l.id}>
            <input
              type="checkbox"
              checked={remove.includes(l.normalized_key)}
              disabled={remove.length >= 50 && !remove.includes(l.normalized_key)}
              onChange={(e) =>
                setRemove(
                  e.target.checked
                    ? [...remove, l.normalized_key]
                    : remove.filter((x) => x !== l.normalized_key),
                )
              }
            />
            {l.normalized_key}
          </label>
        ))}
        <div className="actions">
          <button
            disabled={invalid || (!all.length && !remove.length)}
            onClick={() => mutation.mutate()}
          >
            {t('common.save')}
          </button>
          <button onClick={close}>{t('common.cancel')}</button>
        </div>
        {mutation.error && <ErrorBox error={mutation.error} />}
      </fieldset>
    </Dialog>
  )
}
export function BatchBar({
  userId,
  selected,
  visibleIds,
  clear,
  remove,
  category,
  all,
  invert,
}: {
  userId: string
  selected: Selection
  visibleIds: Set<string>
  clear: () => void
  remove: (id: string) => void
  category?: CategoryDTO
  all: () => void
  invert: () => void
}) {
  const { t } = useI18n(),
    id = useId(),
    [tray, setTray] = useState(false),
    [editing, setEditing] = useState(false),
    client = useQueryClient()
  const libs = useQuery({ queryKey: ['libraries'], queryFn: api.libraries }),
    items = [...selected.values()],
    ids = items.map((a) => a.id),
    other = ids.filter((id) => !visibleIds.has(id)).length,
    manageable = items.filter((a) => a.can_manage),
    local = items.filter((a) => a.library_id === category?.library_id)
  const saved = () => {
    for (const key of ['archives', 'categories', 'memberships', 'libraries'])
      void client.invalidateQueries({ queryKey: [key] })
    clear()
  }
  async function mark(status: 'read' | 'unread') {
    if (!isLocalProgressEnabled(userId)) return api.batchReadStatus(ids, status)
    for (const a of items)
      markLocalReadStatus(userId, a.id, a.active_revision_id, status, a.page_count)
  }
  const action = useMutation({ mutationFn: (f: () => Promise<unknown>) => f(), onSuccess: saved })
  return (
    <aside className="batch-bar panel">
      <fieldset disabled={action.isPending} className="actions">
        <button popoverTarget={id} aria-expanded={tray}>
          {t(other ? 'gallery.selectedOffPage' : 'gallery.selected', { n: ids.length, other })} ▴
        </button>
        <div
          id={id}
          popover="auto"
          className="display-panel panel selected-tray"
          onToggle={(e) => setTray(e.newState === 'open')}
        >
          {tray &&
            items.map((a) => (
              <div key={a.id}>
                <img loading="lazy" alt="" src={media.cover(a.id)} />
                <span>
                  {a.title}{' '}
                  <small className="badge">
                    {libs.data?.items.find((l) => l.id === a.library_id)?.name ?? a.library_id}
                  </small>
                </span>
                <button
                  aria-label={t('gallery.deselect', { title: a.title })}
                  onClick={() => remove(a.id)}
                >
                  ×
                </button>
              </div>
            ))}
        </div>
        <button onClick={all}>{t('gallery.all')}</button>
        <button onClick={invert}>{t('gallery.invert')}</button>
        <button onClick={clear}>{t('gallery.clear')}</button>
        <MembershipPicker items={items} batch />
        {manageable.length > 0 && <RunPluginButton batch={manageable} />}
        {category && local.length > 0 && (
          <button
            onClick={() =>
              action.mutate(() =>
                api.removeCategoryArchives(
                  category.id,
                  local.map((a) => a.id),
                ),
              )
            }
          >
            {t('gallery.removeCategory')}
          </button>
        )}
        {manageable.length > 0 && (
          <button onClick={() => setEditing(true)}>
            {t('gallery.labels')}
            {manageable.length !== items.length && ` (${manageable.length}/${items.length})`}
          </button>
        )}
        <button onClick={() => action.mutate(() => api.batchFavorite(ids, true))}>
          {t('gallery.fav')}
        </button>
        <button onClick={() => action.mutate(() => api.batchFavorite(ids, false))}>
          {t('gallery.unfav')}
        </button>
        <button onClick={() => action.mutate(() => mark('read'))}>{t('reader.markRead')}</button>
        <button onClick={() => action.mutate(() => mark('unread'))}>
          {t('reader.markUnread')}
        </button>
      </fieldset>
      {action.error && <ErrorBox error={action.error} />}
      {editing && <EditLabels items={items} close={() => setEditing(false)} saved={saved} />}
    </aside>
  )
}
