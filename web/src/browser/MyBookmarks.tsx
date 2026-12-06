import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import { useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'

const pageSize = 24
export default function MyBookmarks({ close }: { close: () => void }) {
  const { t } = useI18n()
  const [offset, setOffset] = useState(0)
  const marks = useQuery({
    queryKey: ['my-bookmarks', offset],
    queryFn: () => api.listMyBookmarks({ offset, limit: pageSize + 1 }),
  })
  return (
    <Dialog title={t('shell.myBookmarks')} close={close}>
      {marks.error ? (
        <ErrorBox error={marks.error} retry={marks.refetch} />
      ) : !marks.data ? (
        <Loading />
      ) : (
        <ul className="rows">
          {marks.data.items.slice(0, pageSize).map((b) => (
            <li key={b.id}>
              <Link
                className="text-link"
                to={`/read/${encodeURIComponent(b.archive_id)}?page=${b.page_no}`}
                onClick={close}
              >
                {b.archive.title} · {t('reader.page', { page: b.page_no })}
              </Link>
              {b.note && <span>{b.note}</span>}
            </li>
          ))}
          {!marks.data.items.length && <li>{t('personal.noBookmarks')}</li>}
        </ul>
      )}
      <div className="actions">
        {offset > 0 && (
          <button onClick={() => setOffset(offset - pageSize)}>{t('common.previous')}</button>
        )}
        {(marks.data?.items.length ?? 0) > pageSize && (
          <button onClick={() => setOffset(offset + pageSize)}>{t('common.next')}</button>
        )}
        <button onClick={close}>{t('common.close')}</button>
      </div>
    </Dialog>
  )
}
