import { Link, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from './api/client'
import type { Archive, Role, Sort } from './api/types'
import { useI18n, type MessageKey } from './i18n'
import { ErrorBox, Heading, Loading, useDebounce } from './ui'

import CategoriesSidebar, { AddToCategory } from './CategoriesSidebar'
import Rename from './Rename'
import Favorite from './Favorite'
import { filterTerms, toggleFilter } from './filters'
import LabelSearch, { labelTerm as term } from './LabelSearch'

const limit = 24,
  sorts: Record<Sort, MessageKey> = {
    last_read_at: 'browser.sort.last_read_at',
    updated_at: 'browser.sort.updated_at',
    created_at: 'browser.sort.created_at',
    title: 'browser.sort.title',
    page_count: 'browser.sort.page_count',
  }
const chips = [
  ['favorite:true', 'browser.chip.favorite'],
  ['untag', 'browser.chip.untag'],
  ['new:true', 'browser.chip.new'],
  ['unread:true', 'browser.chip.unread'],
] as const
function Card({ a, filter, back }: { a: Archive; filter: (t: string) => void; back: string }) {
  const { t } = useI18n()
  const client = useQueryClient()
  const done = Math.min(a.current_page || 0, a.page_count),
    labels = a.labels || []
  return (
    <article className="book">
      <Link
        className="cover"
        to={'/read/' + encodeURIComponent(a.id)}
        state={{ back }}
        aria-label={t('browser.read', { title: a.title })}
      >
        <img loading="lazy" decoding="async" alt={a.title} src={media.cover(a.id)} />
        <span className="flags">
          {a.is_new && <b className="flag new">{t('browser.flag.new')}</b>}
          {labels.some((l) => l.normalized_key === ':untag') && (
            <b className="flag">{t('browser.flag.untag')}</b>
          )}
          {labels.some((l) => l.normalized_key === 'rating:r18') && (
            <b className="flag rating">{t('browser.flag.r18')}</b>
          )}
        </span>
      </Link>
      <div className="book-body">
        <Link className="book-title" to={'/read/' + encodeURIComponent(a.id)} state={{ back }}>
          {a.title}
        </Link>
        <div className="book-meta">
          <span className="badge">
            {a.format === 'seven_zip'
              ? t('browser.format.seven_zip')
              : a.format === 'folder'
                ? t('browser.format.folder')
                : a.format?.toUpperCase()}
          </span>
          <span>{t('browser.pages', { done, total: a.page_count })}</span>
        </div>
        <div className="actions card-tools">
          <Favorite id={a.id} value={a.is_favorite} />
          {a.can_manage && (
            <Rename
              value={a.title}
              label="common.title"
              save={async (title) => {
                await api.patch(a.id, { title })
                await client.invalidateQueries({ queryKey: ['archives'] })
              }}
            />
          )}
          <AddToCategory archiveId={a.id} libraryId={a.library_id} />
        </div>
        <progress aria-label={t('browser.progress')} value={done} max={a.page_count || 1} />
        <div className="pills">
          {labels.map((l) => (
            <span className="pill" key={l.id}>
              <button
                title={t('browser.filter', { label: l.normalized_key })}
                onContextMenu={(e) => {
                  e.preventDefault()
                  filter('-' + term(l))
                }}
                onClick={(e) => filter((e.altKey ? '-' : '') + term(l))}
              >
                {l.namespace ? l.normalized_key : l.name}
              </button>
              <button
                title={t('browser.exclude', { label: l.normalized_key })}
                onClick={() => filter('-' + term(l))}
              >
                −
              </button>
            </span>
          ))}
        </div>
      </div>
    </article>
  )
}
export default function Browser({ role }: { role: Role }) {
  const { t } = useI18n()
  const [params, setParams] = useSearchParams()
  const q = params.get('q') || '',
    active = params.get('category') || '',
    library_id = params.get('library_id') || undefined,
    sort = Object.hasOwn(sorts, params.get('sort') || '')
      ? (params.get('sort') as Sort)
      : 'updated_at',
    order = params.get('order') === 'asc' ? 'asc' : 'desc'
  const raw = Number(params.get('offset')),
    offset = Number.isSafeInteger(raw) && raw > 0 ? Math.floor(raw / limit) * limit : 0
  function update(k: string, v: string, replace = false) {
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (k !== 'offset') p.delete('offset')
        if (k === 'sort' && !v) p.delete('order')
        if (v) p.set(k, v)
        else p.delete(k)
        return p
      },
      { replace },
    )
  }
  const text = useDebounce(q, 240),
    categoryOnly = !!active && !text && !params.has('sort') && !params.has('order')
  const search = {
    q: active ? `category:${JSON.stringify(active)}${text ? ` AND (${text})` : ''}` : text,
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
  const terms = filterTerms(q)
  function toggle(t: string) {
    update('q', toggleFilter(terms, t))
  }
  const count = books.data?.total ?? 0
  return (
    <main className="shell">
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
                update={(text, replace) => update('q', text, replace)}
              />
              <select
                aria-label={t('browser.sortBy')}
                value={categoryOnly ? '' : sort}
                onChange={(e) => update('sort', e.target.value)}
              >
                {!!active && !text && <option value="">{t('browser.categoryOrder')}</option>}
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
            <small>{t('search.syntax')}</small>
            <div className="chips">
              {chips.map(([term, label]) => (
                <button key={term} aria-pressed={terms.includes(term)} onClick={() => toggle(term)}>
                  {t(label)} <code>{term}</code>
                </button>
              ))}
              {q && <button onClick={() => update('q', '')}>{t('browser.clear')}</button>}
            </div>
          </section>
          <div className="section-line">
            <h2>{t('browser.collection')}</h2>
            <span>{books.data ? t('browser.count', { count }) : '···'}</span>
          </div>
          {books.error ? (
            <ErrorBox error={books.error} retry={books.refetch} />
          ) : books.isPending ? (
            <Loading />
          ) : books.data.items.length ? (
            <div className="grid-books">
              {books.data.items.map((a) => (
                <Card key={a.id} a={a} filter={toggle} back={'/?' + params} />
              ))}
            </div>
          ) : (
            <div className="empty">
              <h2>{t('browser.empty')}</h2>
              <p>{t('browser.emptyHint')}</p>
            </div>
          )}
          <nav className="pager" aria-label={t('browser.pagination')}>
            <button
              disabled={!offset}
              onClick={() => update('offset', String(Math.max(0, offset - limit)))}
            >
              ← {t('common.previous')}
            </button>
            <span>
              {Math.floor(offset / limit) + 1} / {Math.max(1, Math.ceil(count / limit))}
            </span>
            <button
              disabled={offset + limit >= count}
              onClick={() => update('offset', String(offset + limit))}
            >
              {t('common.next')} →
            </button>
          </nav>
        </div>
      </div>
    </main>
  )
}
