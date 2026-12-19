import { useEffect, useState, type ComponentType, type ReactNode } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import type { MissingArchive } from '../api/types'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox, Loading, useDebounce } from '../ui'
import { LibraryScope, useMaintenanceLibraries, type ScopeLibrary } from './Maintenance'

export type ListScope = { library?: ScopeLibrary; scopeSelector: ReactNode }

export function ScopedArchiveList({
  isAdmin,
  List,
}: {
  isAdmin: boolean
  List: ComponentType<ListScope>
}) {
  const { t } = useI18n()
  const { libraries, error, refetch } = useMaintenanceLibraries(isAdmin)
  const [scope, setScope] = useState('')
  if (error) return <ErrorBox error={error} retry={refetch} />
  if (!libraries) return <Loading />
  if (!isAdmin && !libraries.length) return <p className="empty">{t('libraries.empty')}</p>
  const library = libraries.find((l) => l.id === scope) ?? (isAdmin ? undefined : libraries[0])
  return (
    <List
      key={library?.id ?? ''}
      library={library}
      scopeSelector={
        <LibraryScope
          libraries={libraries}
          allowAll={isAdmin}
          value={library?.id ?? ''}
          onChange={setScope}
        />
      }
    />
  )
}

const limit = 50
type Row = Pick<MissingArchive, 'id' | 'title' | 'library_name' | 'last_path'>

export function useArchiveList<T extends { items: Row[]; total: number }>(
  { library, scopeSelector }: ListScope,
  kind: 'missing' | 'trash',
  fetchList: (params: {
    library_id?: string
    q: string
    limit: number
    offset: number
  }) => Promise<T>,
) {
  const { t } = useI18n()
  const { confirm, cancel, dialog } = useConfirmation()
  const [q, setQuery] = useState('')
  const search = useDebounce(q, 240)
  const debouncing = search !== q
  const [offset, setOffset] = useState(0)
  const [checked, setChecked] = useState<Set<string>>(new Set())
  const scope = library?.id
  const list = useQuery({
    queryKey: [`${kind}-archives`, scope, search, offset],
    queryFn: () => fetchList({ library_id: scope, q: search, limit, offset }),
    enabled: !debouncing,
    placeholderData: keepPreviousData,
  })
  // Keep the scope's retention notice stable, but never act on a previous search or page.
  const results = !debouncing && !list.isPlaceholderData && list.isSuccess ? list.data : undefined
  const items: T['items'][number][] = results?.items ?? []
  const total = results?.total
  const selected = items.filter((item) => checked.has(item.id)).map((item) => item.id)
  function go(next: number) {
    if (dialog) cancel()
    setOffset(next)
    setChecked(new Set())
  }
  useEffect(() => {
    if (total !== undefined && offset > 0 && offset >= total)
      go(Math.floor(Math.max(0, total - 1) / limit) * limit)
  }, [total, offset])

  const heading = (
    <div className="section-line">
      <h2>{t(`settings.tab.${kind}`)}</h2>
      {total !== undefined && <span className="badge">{t(`${kind}.count`, { count: total })}</span>}
    </div>
  )
  const toolbar = (
    <div className="missing-toolbar">
      {scopeSelector}
      <label>
        {t('missing.search')}
        <input
          type="search"
          value={q}
          onChange={(e) => {
            setQuery(e.target.value)
            go(0)
          }}
        />
      </label>
      <button disabled={list.isFetching || debouncing} onClick={() => list.refetch()}>
        {t('common.refresh')}
      </button>
    </div>
  )
  const clear = () => setChecked(new Set())
  const selection = (
    <>
      <button
        disabled={!items.length || selected.length === items.length}
        onClick={() => setChecked(new Set(items.map((item) => item.id)))}
      >
        {t('gallery.all')}
      </button>
      <button disabled={!selected.length} onClick={clear}>
        {t('gallery.clear')}
      </button>
    </>
  )
  function row(item: Row, details: ReactNode) {
    return (
      <label className="missing-row">
        <input
          type="checkbox"
          aria-label={t('gallery.select', { title: item.title })}
          checked={checked.has(item.id)}
          onChange={(e) => {
            const next = new Set(checked)
            if (e.target.checked) next.add(item.id)
            else next.delete(item.id)
            setChecked(next)
          }}
        />
        <span>
          <strong>{item.title}</strong> <span className="badge">{item.library_name}</span>
          <small className="mono">{item.last_path}</small>
          {details}
        </span>
      </label>
    )
  }
  type RenderItem = (item: T['items'][number]) => ReactNode
  function renderRows(details: RenderItem, action?: RenderItem) {
    if (debouncing || list.isPending || list.isPlaceholderData) return <Loading />
    if (list.error) return <ErrorBox error={list.error} retry={list.refetch} />
    if (!items.length)
      return <p className="empty">{t(search ? `${kind}.noMatches` : `${kind}.empty`)}</p>
    return (
      <>
        <ul className="missing-list">
          {items.map((item) => (
            <li key={item.id} className={kind === 'trash' ? 'trash-row' : undefined}>
              {row(item, details(item))}
              {action?.(item)}
            </li>
          ))}
        </ul>
        {total !== undefined && total > limit && (
          <div className="actions">
            <button disabled={!offset} onClick={() => go(offset - limit)}>
              {t('common.previous')}
            </button>
            <span>
              {offset + 1}–{Math.min(total, offset + limit)} / {total}
            </span>
            <button disabled={offset + limit >= total} onClick={() => go(offset + limit)}>
              {t('common.next')}
            </button>
          </div>
        )}
      </>
    )
  }
  return {
    data: list.data,
    items,
    total,
    selected,
    go,
    clear,
    confirm,
    dialog,
    heading,
    toolbar,
    selection,
    renderRows,
  }
}
