import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import type { CategoryDTO, CategoryInput, Role, Visibility } from './api/types'
import { useI18n } from './i18n'
import { ErrorBox, Loading, useRequiredFieldMessages } from './ui'

const groups = ['personal', 'shared', 'global'] as const
function useCategories(libraryId?: string, enabled = true) {
  return useQuery({
    queryKey: ['categories', libraryId],
    queryFn: ({ signal }) => api.listCategories(libraryId, signal),
    enabled,
  })
}
function CategoryDialog({
  title,
  close,
  busy,
  children,
}: {
  title: string
  close: () => void
  busy?: boolean
  children: ReactNode
}) {
  const heading = useId()
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = dialog.current!
    d.showModal()
    return () => d.close()
  }, [])
  return (
    <dialog
      ref={dialog}
      className="category-dialog panel"
      aria-labelledby={heading}
      onCancel={(e) => {
        if (busy) e.preventDefault()
        else close()
      }}
    >
      <h2 id={heading}>{title}</h2>
      {children}
    </dialog>
  )
}
function CreateCategory({
  libraryId,
  role,
  search,
  close,
  created,
}: {
  libraryId?: string
  role: Role
  search: string
  close: () => void
  created: (id: string) => void
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const libs = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  const [lib, setLib] = useState(libraryId ?? ''),
    [kind, setKind] = useState<CategoryInput['kind']>('static')
  const create = useMutation({ mutationFn: api.createCategory, onSuccess: (c) => created(c.id) })
  return (
    <CategoryDialog title={t('categories.new')} close={close} busy={create.isPending}>
      <form
        {...fieldMessages}
        className="stack"
        onSubmit={(e) => {
          e.preventDefault()
          const data = new FormData(e.currentTarget)
          create.mutate({
            library_id: lib,
            visibility: data.get('scope') as Visibility,
            kind,
            name: String(data.get('name')).trim(),
            query: kind === 'dynamic' ? String(data.get('query')) : undefined,
          })
        }}
      >
        <label>
          {t('categories.library')}
          <select required value={lib} onChange={(e) => setLib(e.target.value)}>
            <option value="">{t('categories.chooseLibrary')}</option>
            {libs.data?.items.map((l) => (
              <option key={l.id} value={l.id}>
                {l.name}
              </option>
            ))}
          </select>
        </label>
        {libs.error && <ErrorBox error={libs.error} retry={libs.refetch} />}
        <label>
          {t('common.name')}
          <input required maxLength={300} name="name" />
        </label>
        <label>
          {t('categories.visibility')}
          <select key={lib} name="scope">
            <option value="personal">{t('categories.personal')}</option>
            {(role === 'admin' ||
              (role === 'manager' && libs.data?.items.find((l) => l.id === lib)?.can_manage)) && (
              <option value="shared">{t('categories.shared')}</option>
            )}
            {role === 'admin' && <option value="global">{t('categories.global')}</option>}
          </select>
        </label>
        <label>
          {t('categories.kind')}
          <select value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>
            <option value="static">{t('categories.static')}</option>
            <option value="dynamic">{t('categories.dynamic')}</option>
          </select>
        </label>
        {kind === 'dynamic' && (
          <label>
            {t('categories.query')}
            <input name="query" defaultValue={search} required />
          </label>
        )}
        {create.error && <ErrorBox error={create.error} />}
        <div className="actions">
          <button className="primary" disabled={create.isPending}>
            {t('common.create')}
          </button>
          <button type="button" disabled={create.isPending} onClick={close}>
            {t('common.close')}
          </button>
        </div>
      </form>
    </CategoryDialog>
  )
}
function EditCategory({
  c,
  close,
  saved,
}: {
  c: CategoryDTO
  close: () => void
  saved: (deleted: boolean) => void
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const [name, setName] = useState(c.name)
  const [query, setQuery] = useState(c.query_text || '')
  const [enabled, setEnabled] = useState(c.enabled)
  const [confirming, setConfirming] = useState(false)
  const update = useMutation({
    mutationFn: () =>
      api.updateCategory(c.id, {
        name: name.trim(),
        enabled,
        query: c.kind === 'dynamic' ? query.trim() : undefined,
        row_version: c.row_version,
      }),
    onSuccess: () => saved(false),
  })
  const remove = useMutation({
    mutationFn: () => api.deleteCategory(c.id),
    onSuccess: () => saved(true),
  })
  const busy = update.isPending || remove.isPending
  return (
    <CategoryDialog title={t('categories.edit', { name: c.name })} close={close} busy={busy}>
      <form
        {...fieldMessages}
        onSubmit={(e) => {
          e.preventDefault()
          if (!confirming) update.mutate()
        }}
      >
        <fieldset className="stack" disabled={busy}>
          <label>
            {t('common.name')}
            <input
              required
              maxLength={300}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="check">
            <input
              type="checkbox"
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            {t('categories.enabled')}
          </label>
          {c.kind === 'dynamic' && (
            <label>
              {t('categories.query')}
              <input required value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
          )}
          {update.error && <ErrorBox error={update.error} />}
          {remove.error && <ErrorBox error={remove.error} />}
          <div className="actions">
            {!confirming && (
              <button
                className="primary"
                disabled={!name.trim() || (c.kind === 'dynamic' && !query.trim())}
              >
                {t('common.save')}
              </button>
            )}
            <button
              type="button"
              className="danger"
              onClick={() => (confirming ? remove.mutate() : setConfirming(true))}
            >
              {t(confirming ? 'common.confirmDelete' : 'common.delete')}
            </button>
            <button type="button" onClick={() => (confirming ? setConfirming(false) : close())}>
              {t('common.cancel')}
            </button>
          </div>
        </fieldset>
      </form>
    </CategoryDialog>
  )
}
export default function CategoriesSidebar({
  libraryId,
  role,
  search,
  active,
  select,
}: {
  libraryId?: string
  role: Role
  search: string
  active: string
  select: (id: string) => void
}) {
  const { t } = useI18n()
  const [open, setOpen] = useState(!!active),
    [creating, setCreating] = useState(false),
    [editing, setEditing] = useState<CategoryDTO>()
  const cats = useCategories(libraryId, open),
    client = useQueryClient()
  return (
    <aside className="category-side">
      <button aria-expanded={open} onClick={() => setOpen(!open)}>
        {t(active ? 'categories.filtered' : 'categories.title')} {open ? '▾' : '▸'}
      </button>
      {open && (
        <div className="panel stack">
          <button aria-pressed={!active} onClick={() => select('')}>
            {t('categories.all')}
          </button>
          {cats.error ? (
            <ErrorBox error={cats.error} retry={cats.refetch} />
          ) : cats.isPending ? (
            <Loading />
          ) : (
            groups.map((key) => (
              <section className="stack" key={key}>
                <h3>{t(`categories.${key}`)}</h3>
                {cats.data.items
                  .filter((c) => c.visibility === key)
                  .map((c) => (
                    <div className="category-row" key={c.id}>
                      <button
                        disabled={!c.enabled}
                        aria-pressed={active === c.id}
                        onClick={() => select(c.id)}
                      >
                        {c.name} <small>{c.archive_count}</small>
                      </button>
                      {c.can_edit && (
                        <button
                          aria-label={t('categories.edit', { name: c.name })}
                          onClick={() => setEditing(c)}
                        >
                          {t('common.edit')}
                        </button>
                      )}
                    </div>
                  ))}
              </section>
            ))
          )}
          <button onClick={() => setCreating(true)}>＋ {t('categories.new')}</button>
        </div>
      )}
      {editing && (
        <EditCategory
          c={editing}
          close={() => setEditing(undefined)}
          saved={(deleted) => {
            if (deleted && active === editing.id) select('')
            setEditing(undefined)
            void client.invalidateQueries({ queryKey: ['categories'] })
            void client.invalidateQueries({ queryKey: ['archives'] })
          }}
        />
      )}
      {creating && (
        <CreateCategory
          libraryId={libraryId}
          role={role}
          search={search}
          close={() => setCreating(false)}
          created={(id) => {
            void client.invalidateQueries({ queryKey: ['categories'] })
            setCreating(false)
            select(id)
          }}
        />
      )}
    </aside>
  )
}
export function AddToCategory({ archiveId, libraryId }: { archiveId: string; libraryId: string }) {
  const { t } = useI18n()
  const popoverId = useId(),
    popup = useRef<HTMLDivElement>(null)
  const [open, setOpen] = useState(false),
    cats = useCategories(libraryId, open),
    client = useQueryClient()
  const add = useMutation({
    mutationFn: (id: string) => api.addCategoryArchives(id, [archiveId]),
    onSuccess: () => {
      popup.current?.hidePopover()
      void client.invalidateQueries({ queryKey: ['categories'] })
      void client.invalidateQueries({ queryKey: ['archives'] })
    },
  })
  const editable = cats.data?.items.filter((c) => c.can_edit && c.kind === 'static')
  return (
    <div>
      <button popoverTarget={popoverId} aria-expanded={open} onClick={() => add.reset()}>
        {t('categories.add')}
      </button>
      <div
        ref={popup}
        popover="auto"
        id={popoverId}
        className="category-picker panel"
        onToggle={(e) => setOpen(e.newState === 'open')}
      >
        {open && (
          <div className="stack">
            {cats.error ? (
              <ErrorBox error={cats.error} retry={cats.refetch} />
            ) : !editable ? (
              <Loading />
            ) : editable.length ? (
              editable.map((c) => (
                <button key={c.id} disabled={add.isPending} onClick={() => add.mutate(c.id)}>
                  {c.name}
                </button>
              ))
            ) : (
              <small>{t('categories.noneEditable')}</small>
            )}
            {add.error && <ErrorBox error={add.error} />}
          </div>
        )}
      </div>
      {add.isSuccess && (
        <small role="status">
          {t(add.data.added ? 'categories.added' : 'categories.alreadyAdded')}
        </small>
      )}
    </div>
  )
}
