import { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import type { Archive, Role, Sort } from './api/types'
import { useI18n, type MessageKey } from './i18n'
import { ErrorBox, Heading, Loading } from './ui'
import CategoriesSidebar, { CreateCategory, useCategories } from './CategoriesSidebar'
import LabelSearch from './LabelSearch'
import { filterTerms, toggleFilter } from './filters'
import { validLimit, type DisplaySettings } from './browser/display'
import { DisplayControls, Pager } from './browser/Controls'
import { Gallery } from './browser/Gallery'
import { BatchBar } from './browser/BatchBar'
import { range, selectItems, type Selection } from './browser/selection'
import { Reorder } from './browser/Reorder'

const sorts: Record<Sort, MessageKey> = {
  last_read_at: 'browser.sort.last_read_at',
  updated_at: 'browser.sort.updated_at',
  created_at: 'browser.sort.created_at',
  title: 'browser.sort.title',
  page_count: 'browser.sort.page_count',
}
function conjunction(q: string, filters: string[]) {
  return filters.length ? [...(q.trim() ? ['(' + q + ')'] : []), ...filters].join(' AND ') : q
}
export default function Browser({
  role,
  settings,
  change,
}: {
  role: Role
  settings: DisplaySettings
  change: (p: Partial<DisplaySettings>) => void
}) {
  const { t } = useI18n(),
    client = useQueryClient(),
    [params, setParams] = useSearchParams(),
    q = params.get('q') ?? '',
    active = params.get('category') ?? '',
    library_id = params.get('library_id') || undefined,
    sort = Object.hasOwn(sorts, params.get('sort') ?? '')
      ? (params.get('sort') as Sort)
      : 'updated_at',
    order = params.get('order') === 'asc' ? 'asc' : 'desc',
    newOnly = params.get('newonly') === '1',
    untagged = params.get('untaggedonly') === '1'
  const n = Number(params.get('limit')),
    limit = validLimit(n) ? n : settings.perPage,
    raw = Number(params.get('offset')),
    offset = Number.isSafeInteger(raw) && raw > 0 ? Math.floor(raw / limit) * limit : 0
  function update(k: string, v: string, replace = false) {
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (k !== 'offset') p.delete('offset')
        else p.set('limit', String(limit))
        if (k === 'sort' && !v) p.delete('order')
        if (v) p.set(k, v)
        else p.delete(k)
        return p
      },
      { replace },
    )
  }
  const [text, setText] = useState(q),
    [creating, setCreating] = useState(false),
    [ordering, setOrdering] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => setText(q), 240)
    return () => clearTimeout(timer)
  }, [q])
  function clearFilters() {
    setJumpInput('')
    setText('')
    setParams((prev) => {
      const p = new URLSearchParams(prev)
      for (const key of ['q', 'category', 'newonly', 'untaggedonly', 'offset']) p.delete(key)
      return p
    })
  }
  const flags = [...(newOnly ? ['new:true'] : []), ...(untagged ? ['untag'] : [])],
    filters = !!(q || flags.length || active),
    categoryOnly = !!active && !text && !flags.length && !params.has('sort') && !params.has('order')
  const search = {
    q: conjunction(text, [...flags, ...(active ? [`category:${JSON.stringify(active)}`] : [])]),
    library_id,
    sort,
    order,
    limit,
    offset,
  } as const
  const books = useQuery({
    queryKey: ['archives', search, categoryOnly],
    queryFn: ({ signal }) =>
      categoryOnly
        ? api.listCategoryArchives(active, { limit, offset }, signal)
        : api.archives(search, signal),
  })
  function submitSearch() {
    if (text === q) void books.refetch()
    else setText(q)
  }
  const cats = useCategories(library_id, !!active),
    category = cats.data?.items.find((c) => c.id === active && c.can_edit && c.kind === 'static')
  const [jumpInput, setJumpInput] = useState('')
  const items = books.data?.items ?? [],
    count = books.data?.total ?? 0,
    end = Math.max(1, Math.ceil(count / limit)),
    page = offset / limit + 1,
    pager = {
      page: Math.min(page, end),
      end,
      input: jumpInput,
      setInput: setJumpInput,
      go: (v: number) => {
        setJumpInput('')
        update('offset', String((v - 1) * limit))
      },
    }
  useEffect(() => {
    if (!books.data || page <= end) return
    const p = new URLSearchParams(params)
    p.set('limit', String(limit))
    p.set('offset', String((end - 1) * limit))
    setParams(p, { replace: true })
  }, [books.data, page, end, params, limit, setParams])
  const [selected, setSelected] = useState<Selection>(new Map()),
    [multi, setMulti] = useState(false),
    [tooMany, setTooMany] = useState(false),
    anchor = useRef('')
  function select(rows: Archive[], toggle = false) {
    const next = selectItems(selected, rows, toggle)
    setTooMany(next.size > 200)
    if (next.size <= 200) setSelected(next)
  }
  function clear() {
    setSelected(new Map())
    setMulti(false)
    setTooMany(false)
    anchor.current = ''
  }
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (
        e.defaultPrevented ||
        e.isComposing ||
        document.querySelector('dialog[open],:popover-open')
      )
        return
      if (e.key === 'Escape') {
        clear()
        return
      }
      if (
        (e.ctrlKey || e.metaKey) &&
        e.key.toLowerCase() === 'a' &&
        !(e.target as HTMLElement)?.closest(
          'input:not([type="checkbox"],[type="radio"],[type="button"],[type="submit"],[type="reset"]),textarea,select,[contenteditable]:not([contenteditable="false"])',
        )
      ) {
        e.preventDefault()
        select(items)
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  })
  return (
    <main className={'shell' + (selected.size ? ' with-selection' : '')}>
      <Heading kicker={t('browser.kicker')} title={t('browser.title')}>
        {t('browser.hint')}
      </Heading>
      <div className="catalog-layout">
        <CategoriesSidebar
          libraryId={library_id}
          role={role}
          search={q}
          active={active}
          select={(v) => update('category', v)}
        />
        <div className="catalog-results">
          <section className="filters">
            <label className="search-label" htmlFor="search">
              {t('search.label')}
            </label>
            <div className="filter-row">
              <LabelSearch
                q={q}
                libraryId={library_id}
                update={(s, r) => update('q', s, r)}
                submit={submitSearch}
              />
              <button className="primary" onClick={submitSearch}>
                {t('gallery.search')}
              </button>
              <button disabled={!filters} onClick={clearFilters}>
                {t('browser.clear')}
              </button>
              <select
                aria-label={t('browser.sortBy')}
                value={categoryOnly ? '' : sort}
                onChange={(e) => update('sort', e.target.value)}
              >
                {active && !text && !flags.length && (
                  <option value="">{t('browser.categoryOrder')}</option>
                )}
                {Object.entries(sorts).map(([v, label]) => (
                  <option key={v} value={v}>
                    {t(label)}
                  </option>
                ))}
              </select>
              <button
                aria-label={t('browser.toggleOrder')}
                disabled={categoryOnly}
                onClick={() => update('order', order === 'desc' ? 'asc' : 'desc')}
              >
                {order === 'desc' ? '↓' : '↑'}{' '}
                {t(order === 'desc' ? 'browser.descending' : 'browser.ascending')}
              </button>
            </div>
            <div className="search-options actions">
              <label className="check">
                <input
                  type="checkbox"
                  checked={newOnly}
                  onChange={(e) => update('newonly', e.target.checked ? '1' : '')}
                />
                {t('gallery.newOnly')}
              </label>
              <label className="check">
                <input
                  type="checkbox"
                  checked={untagged}
                  onChange={(e) => update('untaggedonly', e.target.checked ? '1' : '')}
                />
                {t('gallery.untaggedOnly')}
              </label>
              {(q.trim() || flags.length > 0) && (
                <button onClick={() => setCreating(true)}>{t('gallery.saveSearch')}</button>
              )}
            </div>
            <details className="syntax-help">
              <summary>{t('gallery.help')}</summary>
              <p>{t('search.syntax')}</p>
              <code>
                {
                  'artist:a, -rating:r18 · artist:ali* · artist:a? · "parody:touhou project"$ · pages:>20 AND (read:0 OR new:true)'
                }
              </code>
            </details>
            <DisplayControls
              settings={settings}
              change={change}
              limit={limit}
              resize={(n) => {
                change({ perPage: n })
                update('limit', String(n))
              }}
            />
          </section>
          {creating && (
            <CreateCategory
              role={role}
              libraryId={library_id}
              initialKind="dynamic"
              search={conjunction(q, flags)}
              close={() => setCreating(false)}
              created={() => {
                setCreating(false)
                void client.invalidateQueries({ queryKey: ['categories'] })
              }}
            />
          )}
          <div className="section-line gallery-section">
            <h2>{t('browser.collection')}</h2>
            <span>{books.data ? t('browser.count', { count }) : '···'}</span>
            <button aria-pressed={multi} onClick={() => setMulti(!multi)}>
              {t('gallery.multi')}
            </button>
            {multi && !selected.size && (
              <button onClick={() => select(items)}>{t('gallery.all')}</button>
            )}
            {categoryOnly && category && (
              <button onClick={() => setOrdering(true)}>{t('gallery.order')}</button>
            )}
          </div>
          {ordering && categoryOnly && category && (
            <Reorder key={category.id} id={category.id} close={() => setOrdering(false)} />
          )}
          {tooMany && <p role="alert">{t('gallery.limit')}</p>}
          {items.length > 0 && <Pager position="top" {...pager} />}
          {books.error ? (
            <ErrorBox error={books.error} retry={books.refetch} />
          ) : books.isPending ? (
            <Loading />
          ) : items.length ? (
            <div className={settings.viewMode === 'thumbnail' ? 'grid-books' : 'gallery-list'}>
              {items.map((a) => (
                <Gallery
                  key={a.id}
                  a={a}
                  settings={settings}
                  back={'/?' + params}
                  filter={(term) => update('q', toggleFilter(filterTerms(q), term))}
                  selected={selected.has(a.id)}
                  multi={multi}
                  pick={(shift) => {
                    if (shift && items.some((x) => x.id === anchor.current))
                      select(range(items, anchor.current, a.id))
                    else {
                      select([a], !shift)
                      anchor.current = a.id
                    }
                  }}
                />
              ))}
            </div>
          ) : (
            <div className="empty">
              <h2>{t('browser.empty')}</h2>
              <p>{t('browser.emptyHint')}</p>
            </div>
          )}
          {books.data && <Pager position="bottom" {...pager} />}
          {selected.size > 0 && (
            <BatchBar
              selected={selected}
              category={category}
              clear={clear}
              remove={(id) => {
                const next = new Map(selected)
                next.delete(id)
                setSelected(next)
                setTooMany(false)
              }}
              all={() => select(items)}
              invert={() => select(items, true)}
            />
          )}
        </div>
      </div>
    </main>
  )
}
