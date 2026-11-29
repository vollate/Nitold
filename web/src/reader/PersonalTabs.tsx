import { useState } from 'react'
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
  const [note, setNote] = useState(''),
    marks = useQuery({ queryKey: ['bookmarks', id], queryFn: () => api.listBookmarks(id) })
  const change = useMutation({
    mutationFn: async (remove?: string) => {
      if (remove) await api.deleteBookmark(remove)
      else await api.addBookmark(id, { revision_id: rid, page_no: page, note })
    },
    onSuccess: async (_, remove) => {
      if (!remove) setNote('')
      await marks.refetch()
    },
  })
  return (
    <section className="stack">
      <h3>{t('drawer.bookmarks')}</h3>
      <label>
        {t('personal.bookmarkNote')}
        <input value={note} onChange={(e) => setNote(e.target.value)} />
      </label>
      <button disabled={change.isPending} onClick={() => change.mutate(undefined)}>
        {t('personal.bookmarkPage', { page })}
      </button>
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
              <button disabled={change.isPending} onClick={() => change.mutate(b.id)}>
                {t('common.delete')}
              </button>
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
  const [base, setBase] = useState(initial),
    [draft, setDraft] = useState(initial.body),
    [remote, setRemote] = useState<NoteDTO>(),
    client = useQueryClient()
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
          onChange={(e) => setDraft(e.target.value)}
        />
      </label>
      <button
        disabled={save.isPending || !!remote || draft === base.body}
        onClick={() => save.mutate()}
      >
        {t('personal.saveNote')}
      </button>
      {remote ? (
        <div className="alert" role="alert">
          <b>{t('personal.noteConflict')}</b>
          <p>{t('personal.cloudNote', { body: remote.body || t('personal.emptyNote') })}</p>
          <button
            onClick={() => {
              setBase(remote)
              setDraft(remote.body)
              setRemote(undefined)
              save.reset()
            }}
          >
            {t('personal.useCloud')}
          </button>
          <button
            onClick={() => {
              setBase(remote)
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
