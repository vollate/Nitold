import { useEffect, useId, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import type { CategoryDTO, CategoryInput, Role, Visibility } from './api/types'
import { useI18n } from './i18n'
import { Dialog, ErrorBox, Loading, useRequiredFieldMessages } from './ui'
import { ChevronDown, ChevronRight, Pencil, Plus, Sparkle } from './ui/Icons'

const groups = ['personal', 'shared', 'global'] as const
export function useCategories(libraryId?: string, enabled = true) {
  return useQuery({
    queryKey: ['categories', libraryId],
    queryFn: ({ signal }) => api.listCategories(libraryId, signal),
    enabled,
  })
}
export function CreateCategory({
  initialKind = 'static',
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
  initialKind?: CategoryInput['kind']
  created: (id: string, libraryId: string) => void
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const libs = useQuery({ queryKey: ['libraries'], queryFn: api.libraries })
  const [lib, setLib] = useState(libraryId ?? ''),
    [kind, setKind] = useState<CategoryInput['kind']>(initialKind)
  const create = useMutation({
    mutationFn: api.createCategory,
    onSuccess: (c) => created(c.id, c.library_id),
  })
  return (
    <Dialog title={t('categories.new')} close={close} busy={create.isPending}>
      <form
        {...fieldMessages}
        className="category-form stack"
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
          {t('common.name')}
          <input required maxLength={300} name="name" />
        </label>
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
          <select
            aria-label={t('categories.kind')}
            value={kind}
            onChange={(e) => setKind(e.target.value as typeof kind)}
          >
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
        </div>
      </form>
    </Dialog>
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
  const cancel = useRef<HTMLButtonElement>(null)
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
    <Dialog title={t('categories.edit', { name: c.name })} close={close} busy={busy}>
      <form
        {...fieldMessages}
        className="category-form stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (!busy && !confirming) update.mutate()
        }}
      >
        <label>
          {t('common.name')}
          <input
            required
            disabled={busy}
            maxLength={300}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        {c.kind === 'dynamic' && (
          <label>
            {t('categories.query')}
            <input
              required
              disabled={busy}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </label>
        )}
        <label className="check">
          <input
            type="checkbox"
            disabled={busy}
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
          {t('categories.enabled')}
        </label>
        {update.error && <ErrorBox error={update.error} />}
        {remove.error && <ErrorBox error={remove.error} />}
        {confirming && <p role="alert">{t('categories.confirmDelete', { name: c.name })}</p>}
        <div className="actions dialog-actions category-edit-actions">
          <button
            type="button"
            className="danger"
            disabled={busy || confirming}
            onClick={() => {
              setConfirming(true)
              cancel.current?.focus()
            }}
          >
            {t('common.delete')}
          </button>
          <button
            ref={cancel}
            type="button"
            className="ghost"
            disabled={busy}
            onClick={() => (confirming ? setConfirming(false) : close())}
          >
            {t('common.cancel')}
          </button>
          <div className="grid min-w-0 *:col-start-1 *:row-start-1">
            <button
              className={confirming ? 'primary invisible' : 'primary'}
              disabled={
                busy || confirming || !name.trim() || (c.kind === 'dynamic' && !query.trim())
              }
            >
              {t('common.save')}
            </button>
            <button
              type="button"
              className={confirming ? 'danger' : 'danger invisible'}
              disabled={busy || !confirming}
              onClick={() => remove.mutate()}
            >
              {t('common.confirmDelete')}
            </button>
          </div>
        </div>
      </form>
    </Dialog>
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
  select: (id: string, createdLibrary?: string) => void
}) {
  const { t } = useI18n()
  const panelId = useId(),
    toggle = useRef<HTMLButtonElement>(null)
  const [mobile] = useState(() => window.matchMedia('(max-width: 800px)'))
  const [open, setOpen] = useState(() => !mobile.matches),
    [creating, setCreating] = useState(false),
    [editing, setEditing] = useState<CategoryDTO>()
  useEffect(() => {
    const resize = () => setOpen(!mobile.matches)
    mobile.addEventListener('change', resize)
    return () => mobile.removeEventListener('change', resize)
  }, [mobile])
  function choose(id: string, createdLibrary?: string) {
    select(id, createdLibrary)
    if (mobile.matches) {
      setOpen(false)
      toggle.current?.focus()
    }
  }
  const libs = useQuery({
    queryKey: ['libraries'],
    queryFn: api.libraries,
    enabled: open,
  })
  const cats = useCategories(libraryId, open || !!active),
    activeName = cats.data?.items.find((c) => c.id === active)?.name,
    client = useQueryClient()
  return (
    <aside className="category-side">
      <div className="category-head">
        <button
          ref={toggle}
          className="[&>svg]:inline-block"
          aria-controls={panelId}
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {activeName ? t('categories.filtered', { name: activeName }) : t('categories.title')}{' '}
          {open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
        </button>
        <button
          aria-label={t('categories.new')}
          title={t('categories.new')}
          onClick={() => setCreating(true)}
        >
          <Plus size={15} />
        </button>
      </div>
      <div className="category-fold" id={panelId} inert={!open}>
        <div className="stack category-groups">
          <button aria-pressed={!active} onClick={() => choose('')}>
            {t('categories.all')}
          </button>
          {cats.error ? (
            <ErrorBox error={cats.error} retry={cats.refetch} />
          ) : cats.isPending ? (
            <Loading />
          ) : (
            groups.map((key) => {
              const categories = cats.data.items.filter((c) => c.visibility === key)
              return (
                categories.length > 0 && (
                  <section className="stack" key={key}>
                    <h3>{t(`categories.${key}`)}</h3>
                    {categories.map((c) => {
                      const source =
                        libs.data?.items.find((l) => l.id === c.library_id)?.name ?? c.library_id
                      return (
                        <div className="category-row" key={c.id}>
                          <button
                            title={`${c.name} · ${t(`categories.${c.kind}`)} · ${source}`}
                            disabled={!c.enabled}
                            aria-pressed={active === c.id}
                            onClick={() => choose(c.id)}
                          >
                            {c.kind === 'dynamic' && (
                              <small aria-label={t('categories.dynamic')}>
                                <Sparkle size={14} />
                              </small>
                            )}
                            <span className="category-name">{c.name}</span>
                            {!libraryId && (libs.data?.items.length ?? 0) > 1 && (
                              <small className="category-source">{source}</small>
                            )}
                            <small className="category-count">{c.archive_count}</small>
                          </button>
                          {c.can_edit && (
                            <button
                              aria-label={t('categories.edit', { name: c.name })}
                              onClick={() => setEditing(c)}
                            >
                              <Pencil size={14} />
                            </button>
                          )}
                        </div>
                      )
                    })}
                  </section>
                )
              )
            })
          )}
        </div>
      </div>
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
          created={(id, library) => {
            void client.invalidateQueries({ queryKey: ['categories'] })
            setCreating(false)
            choose(id, library)
          }}
        />
      )}
    </aside>
  )
}
