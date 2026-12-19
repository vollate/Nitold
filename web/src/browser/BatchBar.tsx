import { useId, useState, type MouseEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { CategoryDTO } from '../api/types'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { isLocalProgressEnabled, markLocalReadStatus } from '../reader/localProgress'
import { Dialog, ErrorBox, Loading } from '../ui'
import { ChevronDown, X } from '../ui/Icons'
import { useRunPlugin } from '../plugins/RunPlugin'
import LabelSearch from '../LabelSearch'
import { MembershipFields } from './MembershipPicker'
import { useTagStyle } from './preferences'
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
  const tagStyle = useTagStyle()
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
        <div className="inline-form">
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
        </div>
        <div className="pills">
          {added.map((v) => (
            <button
              key={v}
              className="pill tag"
              style={tagStyle({ normalized_key: v.includes(':') ? v : ':' + v })}
              onClick={() => setAdded(added.filter((x) => x !== v))}
            >
              {v} <X size={12} />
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
        <div className="actions dialog-actions">
          <button className="ghost" onClick={close}>
            {t('common.cancel')}
          </button>
          <button
            className="primary"
            disabled={invalid || (!all.length && !remove.length)}
            onClick={() => mutation.mutate()}
          >
            {t('common.save')}
          </button>
        </div>
        {mutation.error && <ErrorBox error={mutation.error} />}
      </fieldset>
    </Dialog>
  )
}
function closeMenu(e: MouseEvent<HTMLDivElement>) {
  if ((e.target as Element).closest('button')) e.currentTarget.hidePopover()
}

export function BatchBar({
  userId,
  selected,
  visibleIds,
  clear,
  exit,
  remove,
  category,
  all,
  invert,
}: {
  userId: string
  selected: Selection
  visibleIds: Set<string>
  clear: () => void
  exit: () => void
  remove: (id: string) => void
  category?: CategoryDTO
  all: () => void
  invert: () => void
}) {
  const { t } = useI18n(),
    id = useId(),
    [tray, setTray] = useState(false),
    [dialog, setDialog] = useState<'categories' | 'labels' | null>(null),
    client = useQueryClient()
  const libs = useQuery({
      queryKey: ['libraries'],
      queryFn: api.libraries,
      enabled: tray && selected.size > 0,
    }),
    items = [...selected.values()],
    ids = items.map((a) => a.id),
    other = ids.filter((id) => !visibleIds.has(id)).length,
    manageable = items.filter((a) => a.can_manage),
    local = items.filter((a) => a.library_id === category?.library_id)
  const plugin = useRunPlugin({ batch: manageable, userId })
  const close = () => setDialog(null)
  const saved = () => {
    for (const key of ['archives', 'categories', 'memberships', 'libraries'])
      void client.invalidateQueries({ queryKey: [key] })
    exit()
  }
  async function mark(status: 'read' | 'unread') {
    if (!isLocalProgressEnabled(userId)) return api.batchReadStatus(ids, status)
    for (const a of items)
      markLocalReadStatus(userId, a.id, a.active_revision_id, status, a.page_count)
  }
  const action = useMutation({ mutationFn: (f: () => Promise<unknown>) => f(), onSuccess: saved })
  const confirmation = useConfirmation()
  async function moveToTrash() {
    const archiveIds = manageable.map((a) => a.id)
    if (
      await confirmation.confirm(
        t('common.confirmDelete'),
        t('trash.confirmBatch', { count: archiveIds.length }),
      )
    )
      action.mutate(async () => {
        await api.trashArchives(archiveIds)
        for (const id of archiveIds) client.removeQueries({ queryKey: ['archive', id] })
        void client.invalidateQueries({ queryKey: ['trash-archives'] })
      })
  }
  const download = useMutation({
    mutationFn: async (selectedIds: string[]) => {
      const url =
        selectedIds.length === 1
          ? media.download(selectedIds[0])
          : (await api.createBatchDownload(selectedIds)).url
      const link = document.createElement('a')
      link.href = url
      link.download = ''
      document.body.append(link)
      link.click()
      link.remove()
    },
  })
  const empty = !items.length
  const summary = t(other ? 'gallery.selectedOffPage' : 'gallery.selected', {
    n: ids.length,
    other,
  })
  const selection = (
    <>
      <button onClick={all}>{t('gallery.all')}</button>
      <button onClick={invert}>{t('gallery.invert')}</button>
      <button disabled={empty} onClick={clear}>
        {t('gallery.clear')}
      </button>
    </>
  )
  const ratio = manageable.length > 0 && manageable.length !== items.length && (
    <span className="batch-ratio">{` (${manageable.length}/${items.length})`}</span>
  )
  const primary = (
    <>
      <button disabled={empty} onClick={() => setDialog('categories')}>
        {t('gallery.batchCategories')}
      </button>
      <button disabled={!manageable.length} onClick={() => setDialog('labels')}>
        {t('gallery.labels')}
        {ratio}
      </button>
    </>
  )
  const caret = <ChevronDown size={14} className="inline-block shrink-0" />
  return (
    <aside className="batch-bar" aria-label={t('gallery.multi')}>
      <fieldset
        disabled={action.isPending || download.isPending || plugin.busy}
        className="batch-row"
      >
        <button className="batch-count" popoverTarget={id} aria-expanded={tray} title={summary}>
          <span>{summary}</span>
          {caret}
        </button>
        <div
          id={id}
          popover="auto"
          className="display-panel panel selected-tray"
          onToggle={(e) => setTray(e.newState === 'open')}
        >
          {tray && <strong>{summary}</strong>}
          {tray && !empty && (
            <p>{t('gallery.manageable', { n: manageable.length, total: items.length })}</p>
          )}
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
                  <X size={16} />
                </button>
              </div>
            ))}
        </div>
        <div className="batch-group">
          <div className="batch-wide">{selection}</div>
          <button className="batch-narrow" popoverTarget={id + '-select'}>
            {t('gallery.selectionMenu')}
            {caret}
          </button>
          <div id={id + '-select'} popover="auto" className="batch-menu panel" onClick={closeMenu}>
            {selection}
          </div>
        </div>
        <div className="batch-group">
          <div className="batch-wide">{primary}</div>
          <button disabled={empty} popoverTarget={id + '-actions'}>
            <span className="batch-wide">{t('gallery.more')}</span>
            <span className="batch-narrow">{t('gallery.actionsMenu')}</span>
            {caret}
          </button>
          <div id={id + '-actions'} popover="auto" className="batch-menu panel" onClick={closeMenu}>
            <div className="batch-narrow">{primary}</div>
            <button disabled={empty} onClick={() => download.mutate(ids)}>
              {t('gallery.download')}
            </button>
            <button onClick={() => action.mutate(() => api.batchFavorite(ids, true))}>
              {t('browser.favorite')}
            </button>
            <button onClick={() => action.mutate(() => api.batchFavorite(ids, false))}>
              {t('gallery.unfav')}
            </button>
            <button onClick={() => action.mutate(() => mark('read'))}>
              {t('reader.markRead')}
            </button>
            <button onClick={() => action.mutate(() => mark('unread'))}>
              {t('reader.markUnread')}
            </button>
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
            {plugin.button}
            {plugin.quickButton}
            {manageable.length > 0 && (
              <button className="danger" onClick={moveToTrash}>
                {t('common.delete')}
                {ratio}
              </button>
            )}
          </div>
        </div>
        <div className="batch-group">
          <button onClick={exit}>{t('gallery.exit')}</button>
        </div>
      </fieldset>
      {download.isPending && <Loading />}
      {download.error && <ErrorBox error={download.error} />}
      {action.error && <ErrorBox error={action.error} />}
      {dialog === 'categories' && (
        <Dialog title={t('gallery.batchCategories')} close={close}>
          <div className="category-picker stack">
            <MembershipFields items={items} />
          </div>
        </Dialog>
      )}
      {dialog === 'labels' && <EditLabels items={items} close={close} saved={saved} />}
      {plugin.dialog}
      {confirmation.dialog}
    </aside>
  )
}
