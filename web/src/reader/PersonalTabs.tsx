import { useState, useRef } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { api, ApiError } from '../api/client'
import type { NoteDTO } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
export function Bookmarks({
  id,
  rid,
  page,
  jump,
}: {
  id: string
  rid: string
  page: number
  jump: (n: number) => void
}) {
  const { t } = useI18n()
  const client = useQueryClient()
  const [note, setNote] = useState(''),
    [confirm, setConfirm] = useState<string>(),
    edits = useRef(0),
    marks = useQuery({ queryKey: ['bookmarks', id], queryFn: () => api.listBookmarks(id) })
  const change = useMutation({
    mutationFn: async (action: { remove: string } | { note: string; edit: number }) => {
      if ('remove' in action) await api.deleteBookmark(action.remove)
      else await api.addBookmark(id, { revision_id: rid, page_no: page, note: action.note })
    },
    onSuccess: async (_, action) => {
      if ('edit' in action && action.edit === edits.current) setNote('')
      setConfirm(undefined)
      void client.invalidateQueries({ queryKey: ['my-bookmarks'] })
      await marks.refetch()
    },
  })
  return (
    <section className="stack">
      <h3>{t('drawer.bookmarks')}</h3>
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (!change.isPending) change.mutate({ note, edit: edits.current })
        }}
      >
        <label>
          {t('personal.bookmarkNote')}
          <input
            value={note}
            onChange={(e) => {
              edits.current++
              setNote(e.target.value)
            }}
          />
        </label>
        <button disabled={change.isPending}>{t('personal.bookmarkPage', { page })}</button>
      </form>
      {change.error && <ErrorBox error={change.error} />}
      {marks.error ? (
        <ErrorBox error={marks.error} retry={marks.refetch} />
      ) : !marks.data ? (
        <Loading />
      ) : (
        <ul className="rows">
          {marks.data.items.map((b) => (
            <li key={b.id}>
              <button disabled={rid !== b.revision_id} onClick={() => jump(b.page_no)}>
                {t('reader.page', { page: b.page_no })} {b.note}{' '}
                {rid !== b.revision_id ? t('personal.oldRevision') : ''}
              </button>
              <button
                disabled={change.isPending}
                onClick={() =>
                  confirm === b.id ? change.mutate({ remove: b.id }) : setConfirm(b.id)
                }
              >
                {t(confirm === b.id ? 'common.confirmDelete' : 'common.delete')}
              </button>
              {confirm === b.id && (
                <button onClick={() => setConfirm(undefined)}>{t('common.cancel')}</button>
              )}
            </li>
          ))}
          {!marks.data.items.length && <li>{t('personal.noBookmarks')}</li>}
        </ul>
      )}
    </section>
  )
}
function Editor({ initial }: { initial: NoteDTO }) {
  const { t } = useI18n()
  const key = `nitold.note.draft.${initial.archive_id}`
  const [restored] = useState(() => {
    try {
      const saved = JSON.parse(sessionStorage.getItem(key) ?? 'null')
      if (
        typeof saved?.draft === 'string' &&
        typeof saved.base?.body === 'string' &&
        Number.isInteger(saved.base.row_version)
      )
        return saved as { draft: string; base: NoteDTO }
    } catch {
      /* Storage may be unavailable. */
    }
  })
  const [base, setBase] = useState(restored?.base ?? initial),
    [draft, setDraft] = useState(restored?.draft ?? initial.body),
    [remote, setRemote] = useState<NoteDTO>(),
    client = useQueryClient()
  function remember(value: string, against: NoteDTO) {
    setDraft(value)
    try {
      if (value === against.body) sessionStorage.removeItem(key)
      else sessionStorage.setItem(key, JSON.stringify({ draft: value, base: against }))
    } catch {
      /* Keep editing in memory when storage is unavailable. */
    }
  }
  const save = useMutation({
    mutationFn: async () => {
      try {
        return await api.saveNote(initial.archive_id, {
          body: draft,
          row_version: base.row_version,
        })
      } catch (e) {
        if (e instanceof ApiError && e.status === 409)
          setRemote(await api.getNote(initial.archive_id))
        throw e
      }
    },
    onSuccess: (n) => {
      setBase(n)
      setDraft(n.body)
      // The drawer may have reopened and started another draft during this PUT.
      try {
        if (sessionStorage.getItem(key) === JSON.stringify({ draft, base }))
          sessionStorage.removeItem(key)
      } catch {
        /* No journal available. */
      }
      client.setQueryData(['note', initial.archive_id], n)
    },
  })
  return (
    <section className="stack">
      <label>
        {t('drawer.note')}
        <textarea
          rows={10}
          value={draft}
          disabled={save.isPending}
          onChange={(e) => remember(e.target.value, base)}
        />
      </label>
      {draft !== base.body && <small className="badge">{t('personal.unsavedDraft')}</small>}
      <button
        disabled={save.isPending || !!remote || draft === base.body}
        onClick={() => save.mutate()}
      >
        {t('personal.saveNote')}
      </button>
      {!remote && draft !== base.body && (
        <button
          disabled={save.isPending}
          onClick={() => {
            const cloud = initial.row_version > base.row_version ? initial : base
            setBase(cloud)
            remember(cloud.body, cloud)
            save.reset()
          }}
        >
          {t('personal.discardDraft')}
        </button>
      )}
      {remote ? (
        <div className="alert" role="alert">
          <b>{t('personal.noteConflict')}</b>
          <p>{t('personal.cloudNote', { body: remote.body || t('personal.emptyNote') })}</p>
          <button
            onClick={() => {
              setBase(remote)
              remember(remote.body, remote)
              client.setQueryData(['note', initial.archive_id], remote)
              setRemote(undefined)
              save.reset()
            }}
          >
            {t('personal.useCloud')}
          </button>
          <button
            onClick={() => {
              setBase(remote)
              remember(draft, remote)
              setRemote(undefined)
              save.reset()
            }}
          >
            {t('personal.keepDraft')}
          </button>
        </div>
      ) : save.error ? (
        <ErrorBox error={save.error} />
      ) : save.isSuccess && draft === base.body ? (
        <small role="status">{t('personal.noteSaved')}</small>
      ) : null}
    </section>
  )
}
export function PersonalNote({ id }: { id: string }) {
  const note = useQuery({ queryKey: ['note', id], queryFn: () => api.getNote(id) })
  return note.error ? (
    <ErrorBox error={note.error} retry={note.refetch} />
  ) : !note.data ? (
    <Loading />
  ) : (
    <Editor initial={note.data} />
  )
}
