import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import { useCategories } from '../CategoriesSidebar'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { FolderPlus, X } from '../ui/Icons'
import { byLibrary } from './selection'

type Member = { id: string; library_id: string }
function MembershipPicker({
  items,
  compact = false,
  withIcon = false,
}: {
  items: Member[]
  compact?: boolean
  withIcon?: boolean
}) {
  const { t } = useI18n(),
    id = useId(),
    [open, setOpen] = useState(false)
  const title = t('categories.add')
  return (
    <div>
      <button
        type="button"
        title={title}
        aria-label={title}
        aria-expanded={open}
        popoverTarget={id}
        className={withIcon ? (compact ? 'icon-btn' : 'btn-compact') : undefined}
      >
        {withIcon ? <FolderPlus size={15} /> : compact && '＋'}
        {!compact && title}
      </button>
      <div
        id={id}
        popover="auto"
        role="dialog"
        aria-label={title}
        className="category-picker panel"
        onToggle={(e) => setOpen(e.newState === 'open')}
      >
        {open && <MembershipFields items={items} popoverId={id} />}
      </div>
    </div>
  )
}
export function MembershipFields({ items, popoverId }: { items: Member[]; popoverId?: string }) {
  const { t } = useI18n()
  const count = items.length > 1 && (
    <span className="membership-count" title={t('gallery.selected', { n: items.length })}>
      {items.length}
    </span>
  )
  return (
    <>
      {popoverId ? (
        <div className="membership-header">
          <h2>{t('categories.add')}</h2>
          {count}
          <button
            type="button"
            className="ghost"
            aria-label={t('common.close')}
            title={t('common.close')}
            popoverTarget={popoverId}
            popoverTargetAction="hide"
          >
            <X size={16} />
          </button>
        </div>
      ) : (
        count
      )}
      <div className="membership-fields">
        <MembershipOptions items={items} />
      </div>
    </>
  )
}

function useMemberships(items: Member[]) {
  const client = useQueryClient(),
    groups = byLibrary(items),
    ids = items.map((a) => a.id).sort(),
    lib = groups.size === 1 ? items[0].library_id : undefined
  const [names, setNames] = useState<Record<string, string>>({})
  const cats = useCategories(lib)
  const membership = useQuery({
    queryKey: ['memberships', ids],
    queryFn: ({ signal }) => api.categoryMemberships(ids, signal),
  })
  const edit = useMutation({
    mutationFn: async ({
      library,
      category,
      remove,
    }: {
      library: string
      category?: string
      remove?: boolean
    }) => {
      if (!category) {
        const c = await api.createCategory({
          name: names[library].trim(),
          library_id: library,
          kind: 'static',
          visibility: 'personal',
        })
        category = c.id
        setNames((n) => ({ ...n, [library]: '' }))
      }
      const targets = groups.get(library)!
      if (remove) await api.removeCategoryArchives(category, targets)
      else await api.addCategoryArchives(category, targets)
    },
    onSettled: () =>
      Promise.all(
        ['memberships', 'categories', 'archives'].map((key) =>
          client.invalidateQueries({ queryKey: [key] }),
        ),
      ),
  })
  const error = cats.error || membership.error
  const retry = () => {
    void membership.refetch()
    void cats.refetch()
  }
  return {
    groups,
    lib,
    names,
    setNames,
    edit,
    categories: cats.data?.items,
    counts: membership.data?.counts,
    error,
    retry,
  }
}

export function ArchiveCategories({
  archiveId,
  libraryId,
}: {
  archiveId: string
  libraryId: string
}) {
  const { t } = useI18n()
  const items = [{ id: archiveId, library_id: libraryId }]
  const { categories, counts, edit, error, retry } = useMemberships(items)
  return (
    <div className="archive-categories" role="group" aria-label={t('categories.title')}>
      <strong>{t('categories.title')}</strong>
      {categories?.map((c) => {
        if (c.library_id !== libraryId || !counts?.[c.id]) return null
        const remove = t('categories.removeFrom', { name: c.name })
        return (
          <span className="pill category-pill" key={c.id}>
            <Link to={'/?' + new URLSearchParams({ library_id: libraryId, category: c.id })}>
              {c.name}
            </Link>
            {c.kind === 'static' && c.can_edit && (
              <button
                type="button"
                className="pill-remove"
                aria-label={remove}
                title={remove}
                disabled={edit.isPending}
                onClick={() => edit.mutate({ library: libraryId, category: c.id, remove: true })}
              >
                <X size={12} />
              </button>
            )}
          </span>
        )
      })}
      <MembershipPicker compact withIcon items={items} />
      {error && <ErrorBox error={error} retry={retry} />}
      {edit.error && <ErrorBox error={edit.error} />}
    </div>
  )
}

function MembershipOptions({ items }: { items: Member[] }) {
  const { t } = useI18n()
  const [filter, setFilter] = useState('')
  const { groups, lib, names, setNames, edit, categories, counts, error, retry } =
    useMemberships(items)
  const libs = useQuery({
    queryKey: ['libraries'],
    queryFn: api.libraries,
    enabled: groups.size > 1,
  })
  if (error) return <ErrorBox error={error} retry={retry} />
  if (!categories || !counts) return <Loading />
  const editable = categories.filter(
    (c) => groups.has(c.library_id) && c.can_edit && c.kind === 'static',
  )
  const query = filter.trim().toLowerCase()
  return (
    <>
      {editable.length > 0 && (
        <div className="membership-search">
          <svg
            viewBox="0 0 24 24"
            width="16"
            height="16"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            aria-hidden="true"
          >
            <circle cx="10.5" cy="10.5" r="6.5" />
            <path d="m16 16 5 5" strokeLinecap="round" />
          </svg>
          <input
            type="search"
            aria-label={t('gallery.filterCategories')}
            placeholder={t('gallery.filterCategories')}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
        </div>
      )}
      <div className="membership-list" aria-busy={edit.isPending}>
        {[...groups].map(([library, targets]) => {
          const source = libs.data?.items.find((l) => l.id === library)?.name ?? library
          const categories = editable.filter((c) => c.library_id === library)
          const matches = categories.filter((c) => c.name.toLowerCase().includes(query))
          return (
            <div
              className="membership-group"
              key={library}
              role="group"
              aria-label={lib ? undefined : source}
            >
              {!lib && (
                <div className="eyebrow" title={source}>
                  {source}
                </div>
              )}
              <div className="membership-options">
                {!categories.length ? (
                  <div className="membership-empty">
                    <FolderPlus size={22} />
                    <strong>{t('categories.noneEditable')}</strong>
                    <span>{t('categories.createHint')}</span>
                  </div>
                ) : !matches.length ? (
                  <div className="membership-empty" role="status">
                    {t('categories.noMatches')}
                  </div>
                ) : (
                  matches.map((c) => {
                    const n = counts[c.id] ?? 0
                    const checked = n === targets.length
                    return (
                      <label className="membership-option" key={c.id} title={c.name}>
                        <input
                          type="checkbox"
                          disabled={edit.isPending}
                          checked={checked}
                          ref={(el) => {
                            if (el) el.indeterminate = n > 0 && !checked
                          }}
                          onChange={() => edit.mutate({ library, category: c.id, remove: checked })}
                        />
                        <span className="category-name">{c.name}</span>
                        {items.length > 1 && (
                          <span className="membership-ratio">
                            {n}/{targets.length}
                          </span>
                        )}
                      </label>
                    )
                  })
                )}
              </div>
              <form
                className="membership-create"
                onSubmit={(e) => {
                  e.preventDefault()
                  if (!edit.isPending && names[library]?.trim()) edit.mutate({ library })
                }}
              >
                <input
                  aria-label={t('categories.new')}
                  placeholder={t('categories.new')}
                  maxLength={300}
                  disabled={edit.isPending}
                  value={names[library] ?? ''}
                  onChange={(e) => setNames({ ...names, [library]: e.target.value })}
                />
                <button className="primary" disabled={edit.isPending || !names[library]?.trim()}>
                  {t('gallery.createJoin')}
                </button>
              </form>
            </div>
          )
        })}
      </div>
      {edit.error && <ErrorBox error={edit.error} />}
    </>
  )
}
export function AddToCategory({
  archiveId,
  libraryId,
  compact,
  withIcon,
}: {
  archiveId: string
  libraryId: string
  compact?: boolean
  withIcon?: boolean
}) {
  return (
    <MembershipPicker
      compact={compact}
      withIcon={withIcon}
      items={[{ id: archiveId, library_id: libraryId }]}
    />
  )
}
