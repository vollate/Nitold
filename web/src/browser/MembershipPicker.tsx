import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { FolderPlus } from '../ui/Icons'
import { byLibrary } from './selection'

type Member = { id: string; library_id: string }
export function MembershipPicker({
  items,
  batch = false,
  compact = false,
  withIcon = false,
}: {
  items: Member[]
  batch?: boolean
  compact?: boolean
  withIcon?: boolean
}) {
  const { t } = useI18n(),
    id = useId(),
    [open, setOpen] = useState(false)
  const title = t(batch ? 'gallery.batchCategories' : 'categories.add')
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
        {withIcon ? <FolderPlus /> : compact && '＋'}
        {!compact && title}
      </button>
      <div
        id={id}
        popover="auto"
        className="category-picker panel"
        onToggle={(e) => setOpen(e.newState === 'open')}
      >
        {open && <Picker items={items} />}
      </div>
    </div>
  )
}
function Picker({ items }: { items: Member[] }) {
  const { t } = useI18n(),
    client = useQueryClient(),
    groups = byLibrary(items),
    ids = items.map((a) => a.id).sort(),
    lib = groups.size === 1 ? items[0].library_id : undefined
  const [filter, setFilter] = useState(''),
    [names, setNames] = useState<Record<string, string>>({})
  const cats = useQuery({
    queryKey: ['categories', lib],
    queryFn: ({ signal }) => api.listCategories(lib, signal),
  })
  const libs = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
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
  if (cats.error || membership.error)
    return (
      <ErrorBox
        error={cats.error || membership.error}
        retry={() => {
          void membership.refetch()
          void cats.refetch()
        }}
      />
    )
  if (!cats.data || !membership.data) return <Loading />
  return (
    <div className="stack">
      <input
        aria-label={t('gallery.filterCategories')}
        placeholder={t('gallery.filterCategories')}
        value={filter}
        onChange={(e) => setFilter(e.target.value)}
      />
      {[...groups].map(([library, targets]) => (
        <fieldset key={library} disabled={edit.isPending} className="stack">
          <legend>{libs.data?.items.find((l) => l.id === library)?.name ?? library}</legend>
          {cats.data.items
            .filter(
              (c) =>
                c.library_id === library &&
                c.can_edit &&
                c.kind === 'static' &&
                c.name.toLowerCase().includes(filter.toLowerCase()),
            )
            .map((c) => {
              const n = membership.data.counts[c.id] ?? 0
              return (
                <label className="check" key={c.id}>
                  <input
                    type="checkbox"
                    checked={n === targets.length}
                    ref={(el) => {
                      if (el) el.indeterminate = n > 0 && n < targets.length
                    }}
                    onChange={() =>
                      edit.mutate({ library, category: c.id, remove: n === targets.length })
                    }
                  />
                  {c.name}
                </label>
              )
            })}
          <form
            onSubmit={(e) => {
              e.preventDefault()
              edit.mutate({ library })
            }}
          >
            <input
              aria-label={t('categories.new')}
              placeholder={t('categories.new')}
              maxLength={300}
              value={names[library] ?? ''}
              onChange={(e) => setNames({ ...names, [library]: e.target.value })}
            />
            <button disabled={!names[library]?.trim()}>{t('gallery.createJoin')}</button>
          </form>
        </fieldset>
      ))}
      {edit.error && <ErrorBox error={edit.error} />}
    </div>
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
