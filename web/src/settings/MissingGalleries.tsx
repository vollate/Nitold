import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox, Loading, useDebounce } from '../ui'
import { LibraryScope, useMaintenanceLibraries, type ScopeLibrary } from './Maintenance'

const limit = 50

function MissingList({
  library,
  scopeSelector,
}: {
  library?: ScopeLibrary
  scopeSelector: React.ReactNode
}) {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const { confirm, cancel, dialog } = useConfirmation()
  const [q, setQuery] = useState('')
  const search = useDebounce(q, 240)
  const debouncing = search !== q
  const [offset, setOffset] = useState(0)
  const [checked, setChecked] = useState<Set<string>>(new Set())
  const scope = library?.id
  const list = useQuery({
    queryKey: ['missing-archives', scope, search, offset],
    queryFn: () => api.listMissingArchives({ library_id: scope, q: search, limit, offset }),
    enabled: !debouncing,
  })
  // Disabled queries can still expose cached rows for the previous search.
  const results = !debouncing && list.isSuccess ? list.data : undefined
  const items = results?.items ?? []
  const total = results?.total
  const selected = items.filter((item) => checked.has(item.id)).map((item) => item.id)
  function go(next: number) {
    if (dialog) cancel()
    setOffset(next)
    setChecked(new Set())
  }
  // A refresh can remove the last page (for example when files return to disk).
  useEffect(() => {
    if (total !== undefined && offset > 0 && offset >= total)
      go(Math.floor(Math.max(0, total - 1) / limit) * limit)
  }, [total, offset])

  const removal = useMutation({
    mutationFn: (ids: string[] | null) =>
      ids ? api.deleteMissingArchives(ids) : api.clearMissingArchives(scope),
    onSuccess: async () => {
      go(0)
      await Promise.all(
        [['missing-archives'], ['libraries'], ['admin', 'libraries']].map((queryKey) =>
          client.invalidateQueries({ queryKey }),
        ),
      )
    },
  })
  const deleteLabel = t('missing.deleteSelected', { count: selected.length })
  async function remove(all: boolean) {
    if (all ? !total : !selected.length) return
    const ok = await confirm(
      all ? t('missing.clear') : deleteLabel,
      all
        ? t('missing.confirmClear', { scope: library?.name ?? t('shell.allLibraries') })
        : t('missing.confirmDelete', { count: selected.length }),
    )
    if (ok) removal.mutate(all ? null : selected)
  }
  return (
    <section className="panel stack">
      <div className="section-line">
        <h2>{t('settings.tab.missing')}</h2>
        {total !== undefined && (
          <span className="badge">{t('missing.count', { count: total })}</span>
        )}
      </div>
      <fieldset className="stack missing-controls" disabled={removal.isPending}>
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
        <div className="actions">
          <button
            disabled={!items.length || selected.length === items.length}
            onClick={() => setChecked(new Set(items.map((item) => item.id)))}
          >
            {t('gallery.all')}
          </button>
          <button disabled={!selected.length} onClick={() => setChecked(new Set())}>
            {t('gallery.clear')}
          </button>
          <button className="danger" disabled={!selected.length} onClick={() => remove(false)}>
            {deleteLabel}
          </button>
          <button className="danger" disabled={!total} onClick={() => remove(true)}>
            {t('missing.clear')}
          </button>
        </div>
        {debouncing || list.isPending ? (
          <Loading />
        ) : list.error ? (
          <ErrorBox error={list.error} retry={list.refetch} />
        ) : items.length ? (
          <ul className="missing-list">
            {items.map((item) => (
              <li key={item.id}>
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
                    <small>
                      {t('missing.details', {
                        pages: item.page_count,
                        labels: item.label_count,
                        date: new Date(item.updated_at).toLocaleDateString(locale),
                      })}
                    </small>
                  </span>
                </label>
              </li>
            ))}
          </ul>
        ) : (
          <p className="empty">{t(search ? 'missing.noMatches' : 'missing.empty')}</p>
        )}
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
      </fieldset>
      {removal.error && <ErrorBox error={removal.error} />}
      {removal.data && (
        <div className="notice" role="status">
          {t('missing.deleted', { count: removal.data.deleted })}
        </div>
      )}
      {dialog}
    </section>
  )
}

export default function MissingGalleries({ isAdmin }: { isAdmin: boolean }) {
  const { t } = useI18n()
  const { libraries, error, refetch } = useMaintenanceLibraries(isAdmin)
  const [scope, setScope] = useState('')
  if (error) return <ErrorBox error={error} retry={refetch} />
  if (!libraries) return <Loading />
  if (!isAdmin && !libraries.length) return <p className="empty">{t('libraries.empty')}</p>
  const library = libraries.find((l) => l.id === scope) ?? (isAdmin ? undefined : libraries[0])
  return (
    <MissingList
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
