import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type CSSProperties,
} from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import type { Archive, Role } from './api/types'
import { useI18n } from './i18n'
import { ErrorBox, Loading } from './ui'
import { ArrowDown, ArrowUp, Help } from './ui/Icons'
import CategoriesSidebar, { CreateCategory, useCategories } from './CategoriesSidebar'
import LabelSearch from './LabelSearch'
import { filterTerms, toggleFilter } from './filters'
import { catalogSorts, validSort, type CatalogOrder, type DisplaySettings } from './browser/display'
import { conjunction, fetchCatalogPage, parseCatalogParams } from './reader/nextArchive'
import { DisplayControls, DisplayPanel, Pager } from './browser/Controls'
import {
  subscribeLocalProgress,
  isLocalProgressEnabled,
  readAllLocalProgress,
} from './reader/localProgress'
import { Gallery } from './browser/Gallery'
import { BatchBar } from './browser/BatchBar'
import { range, selectItems, selectionScope, type Selection } from './browser/selection'
import { Reorder } from './browser/Reorder'

const catalogApi = { fetchArchives: api.archives, fetchCategoryArchives: api.listCategoryArchives }

export default function Browser({
  userId,
  role,
  scrollPositions,
  catalogReady,
  settings,
  change,
}: {
  userId: string
  role: Role
  scrollPositions: Map<string, number>
  catalogReady: boolean
  settings: DisplaySettings
  change: (p: Partial<DisplaySettings>) => void
}) {
  const progress = useSyncExternalStore(subscribeLocalProgress, () =>
    isLocalProgressEnabled(userId) ? readAllLocalProgress(userId) : null,
  )
  const columns =
    settings.viewMode === 'thumbnail' && settings.columns > 0 ? settings.columns : undefined
  const { t, locale } = useI18n(),
    client = useQueryClient(),
    [params, setParams] = useSearchParams(),
    q = params.get('q') ?? ''
  function update(k: string, v: string, replace = false) {
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        p.delete('offset')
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
  function changeOrder(next: CatalogOrder | null) {
    const p = new URLSearchParams(params)
    p.delete('offset')
    if (next) {
      p.set('sort', next.sort)
      p.set('order', next.order)
      change(next)
    } else {
      // Category order is local to this shelf, never a display preference.
      p.delete('sort')
      p.delete('order')
    }
    setParams(p)
  }
  function selectCategory(id: string, createdLibrary?: string) {
    setParams((prev) => {
      const p = new URLSearchParams(prev)
      p.delete('offset')
      if (
        id &&
        id !== active &&
        !q &&
        !flags.length &&
        cats.data?.items.find((c) => c.id === id)?.kind !== 'dynamic'
      ) {
        // A sort chosen in the previous list isn't an override for a new shelf.
        p.delete('sort')
        p.delete('order')
      }
      if (id) p.set('category', id)
      else p.delete('category')
      if (createdLibrary && p.get('library_id')) p.set('library_id', createdLibrary)
      return p
    })
  }
  function clearFilters() {
    exitSelection()
    setJumpInput('')
    setText('')
    setParams((prev) => {
      const p = new URLSearchParams(prev)
      for (const key of ['q', 'category', 'newonly', 'untaggedonly', 'favonly', 'offset'])
        p.delete(key)
      return p
    })
  }
  // Snapshot the debounced query that actually produced these results.
  const effective = new URLSearchParams(params)
  if (text !== q) {
    if (text) effective.set('q', text)
    else effective.delete('q')
  }
  const location = useLocation()
  const url = location.pathname + location.search
  const back = text === q && location.search ? url : '/?' + effective
  const active = params.get('category') ?? ''
  const cats = useCategories(params.get('library_id') || undefined, !!active)
  const category = cats.data?.items.find((c) => c.id === active)
  const allowCategoryOrder = category?.kind !== 'dynamic'
  const catalog = parseCatalogParams(back, settings.perPage, settings, allowCategoryOrder)
  const {
    library_id,
    sort,
    order,
    newOnly,
    untagged,
    favoritesOnly,
    flags,
    limit,
    offset,
    categoryOnly,
  } = catalog
  const filters = !!(q || flags.length || active)
  const books = useQuery({
    queryKey: ['archives', catalog.searchParams, categoryOnly],
    enabled: catalogReady && (!categoryOnly || !cats.isPending),
    queryFn: ({ signal }) => fetchCatalogPage(catalog, catalogApi, signal),
  })
  const results = useRef<HTMLDivElement>(null)
  const pagerTarget = useRef<string | null>(null)
  const ready = !!books.data && text === q
  useLayoutEffect(() => {
    if (!ready) return
    if (pagerTarget.current === url) results.current?.scrollIntoView({ block: 'start' })
    else {
      const y = scrollPositions.get(url)
      if (y !== undefined) window.scrollTo(0, y)
    }
    pagerTarget.current = null
    const save = () => scrollPositions.set(url, window.scrollY)
    save()
    window.addEventListener('scroll', save, { passive: true })
    return () => window.removeEventListener('scroll', save)
  }, [url, ready, scrollPositions])
  function submitSearch() {
    if (text !== q) setText(q)
    else if (books.isEnabled) void books.refetch()
  }
  const editableCategory = category?.can_edit && category.kind === 'static' ? category : undefined
  const [jumpInput, setJumpInput] = useState('')
  const items = books.data?.items ?? [],
    count = books.data?.total ?? 0,
    queue = {
      back,
      ...(!categoryOnly && { ordering: { sort, order } }),
      items: items.map(({ id, title }) => ({ id, title })),
      offset,
      limit,
      total: count,
    },
    end = Math.max(1, Math.ceil(count / limit)),
    page = offset / limit + 1,
    pager = {
      page: Math.min(page, end),
      end,
      input: jumpInput,
      setInput: setJumpInput,
      go: (v: number) => {
        setJumpInput('')
        const next = new URLSearchParams(params)
        next.set('limit', String(limit))
        next.set('offset', String((v - 1) * limit))
        const target = location.pathname + '?' + next
        if (target === url) results.current?.scrollIntoView({ block: 'start' })
        else {
          pagerTarget.current = target
          setParams(next)
        }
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
    [selecting, setSelecting] = useState(false),
    [tooMany, setTooMany] = useState(false),
    anchor = useRef('')
  const scope = selectionScope(catalog, q)
  const [previousScope, setPreviousScope] = useState(scope)
  if (previousScope !== scope) {
    setPreviousScope(scope)
    exitSelection()
  }
  function select(rows: Archive[], toggle = false) {
    const next = selectItems(selected, rows, toggle)
    setSelecting(true)
    setTooMany(!next)
    if (next) setSelected(next)
  }
  function clearSelection() {
    setSelected(new Map())
    setTooMany(false)
    anchor.current = ''
  }
  function exitSelection() {
    clearSelection()
    setSelecting(false)
  }
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (
        e.defaultPrevented ||
        e.isComposing ||
        document.querySelector('dialog[open],:popover-open')
      )
        return
      if (e.key === 'Escape' && selecting) {
        exitSelection()
        return
      }
      if (
        (e.ctrlKey || e.metaKey) &&
        e.key.toLowerCase() === 'a' &&
        !window.getSelection()?.toString() &&
        e.target instanceof HTMLElement &&
        (e.target === document.body || e.target.closest('.catalog-layout')) &&
        !e.target.closest(
          'input,textarea,select,dialog,[contenteditable]:not([contenteditable="false"])',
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
    <main className="shell">
      <div className="catalog-layout">
        <CategoriesSidebar
          libraryId={library_id}
          role={role}
          search={q}
          active={active}
          select={selectCategory}
        />
        <div className="catalog-results" ref={results}>
          <h1 className="sr-only">{t('browser.title')}</h1>
          <section className="filters">
            <label className="sr-only" htmlFor="search">
              {t('search.label')}
            </label>
            <div className="search-entry">
              <LabelSearch
                q={q}
                libraryId={library_id}
                update={(s, r) => update('q', s, r)}
                submit={submitSearch}
                clear={() => {
                  setText('')
                  update('q', '')
                }}
              />
              <button className="primary" onClick={submitSearch}>
                {t('gallery.search')}
              </button>
              <button
                className="icon-btn"
                aria-label={t('gallery.help')}
                title={t('gallery.help')}
                popoverTarget="syntax-help"
              >
                <Help />
              </button>
            </div>
            <div className="filter-row [&>.check]:min-h-10">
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
              <label className="check">
                <input
                  type="checkbox"
                  checked={favoritesOnly}
                  onChange={(e) => update('favonly', e.target.checked ? '1' : '')}
                />
                {t('gallery.favoritesOnly')}
              </label>
              <button className="disabled:invisible" disabled={!filters} onClick={clearFilters}>
                {t('browser.clear')}
              </button>
              <button
                className="disabled:invisible"
                disabled={!q.trim() && !flags.length}
                aria-label={t('gallery.saveSearch')}
                title={t('gallery.saveSearch')}
                onClick={() => setCreating(true)}
              >
                {t('gallery.saveShort')}
              </button>
            </div>
            <div id="syntax-help" className="syntax-help display-panel panel" popover="auto">
              <h2>{t('gallery.help')}</h2>
              <p>{t('search.syntax')}</p>
              <code>
                {
                  'artist:a, -rating:r18 · artist:ali* · artist:a? · "parody:touhou project"$ · pages:>20 AND (read:0 OR new:true) · favorite:true'
                }
              </code>
            </div>
            <DisplayPanel
              settings={settings}
              change={change}
              limit={limit}
              resize={(n) => update('limit', String(n))}
            />
          </section>
          {selecting ? (
            <BatchBar
              userId={userId}
              selected={selected}
              visibleIds={new Set(items.map((a) => a.id))}
              category={editableCategory}
              clear={clearSelection}
              exit={exitSelection}
              remove={(id) => {
                const next = new Map(selected)
                next.delete(id)
                setSelected(next)
                setTooMany(false)
              }}
              all={() => select(items)}
              invert={() => select(items, true)}
            />
          ) : (
            <div className="utility-row">
              <span className="result-count">
                {books.data ? t('browser.count', { count: count.toLocaleString(locale) }) : '···'}
              </span>
              <select
                aria-label={t('browser.sortBy')}
                disabled={!catalogReady}
                value={categoryOnly ? '' : sort}
                onChange={(e) => {
                  const value = e.target.value
                  if (value === '') changeOrder(null)
                  else if (validSort(value)) changeOrder({ sort: value, order })
                }}
              >
                {allowCategoryOrder && active && !text && !flags.length && (
                  <option value="">{t('browser.categoryOrder')}</option>
                )}
                {catalogSorts.map((v) => (
                  <option key={v} value={v}>
                    {t(`browser.sort.${v}`)}
                  </option>
                ))}
              </select>
              <button
                aria-label={t('browser.toggleOrder')}
                title={t(order === 'desc' ? 'browser.descending' : 'browser.ascending')}
                disabled={!catalogReady || categoryOnly}
                onClick={() => changeOrder({ sort, order: order === 'desc' ? 'asc' : 'desc' })}
              >
                {order === 'desc' ? <ArrowDown size={15} /> : <ArrowUp size={15} />}
              </button>
              <DisplayControls settings={settings} change={change}>
                <button onClick={() => setSelecting(true)}>{t('gallery.multi')}</button>
                {categoryOnly && editableCategory && (
                  <button onClick={() => setOrdering(true)}>{t('gallery.order')}</button>
                )}
              </DisplayControls>
            </div>
          )}
          {creating && (
            <CreateCategory
              role={role}
              libraryId={library_id}
              initialKind="dynamic"
              search={conjunction(q, flags)}
              close={() => setCreating(false)}
              created={(id, library) => {
                selectCategory(id, library)
                setCreating(false)
                void client.invalidateQueries({ queryKey: ['categories'] })
              }}
            />
          )}
          {ordering && categoryOnly && editableCategory && (
            <Reorder
              key={editableCategory.id}
              id={editableCategory.id}
              close={() => setOrdering(false)}
            />
          )}
          {tooMany && (
            <p className="notice warning" role="alert">
              {t('gallery.limit')}
            </p>
          )}
          {items.length > 0 && <Pager position="top" {...pager} />}
          {books.error ? (
            <ErrorBox error={books.error} retry={books.refetch} />
          ) : books.isPending ? (
            <Loading />
          ) : items.length ? (
            <div
              className={settings.viewMode === 'thumbnail' ? 'grid-books' : 'gallery-list'}
              data-columns={columns}
              style={columns ? ({ '--grid-columns': columns } as CSSProperties) : undefined}
            >
              {items.map((a) => (
                <Gallery
                  key={a.id}
                  a={
                    progress
                      ? {
                          ...a,
                          current_page: progress[a.id]?.current_page ?? null,
                          furthest_page: progress[a.id]?.furthest_page ?? null,
                          read_status: progress[a.id]?.read_status ?? 'unread',
                        }
                      : a
                  }
                  settings={settings}
                  back={back}
                  queue={queue}
                  filter={(term) => update('q', toggleFilter(filterTerms(q), term))}
                  selected={selected.has(a.id)}
                  selecting={selecting}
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
          {count > 0 && end > 1 && <Pager position="bottom" {...pager} />}
        </div>
      </div>
    </main>
  )
}
