import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { ScopedArchiveList, useArchiveList, type ListScope } from './ArchiveList'

function MissingList(scope: ListScope) {
  const { t, locale } = useI18n()
  const client = useQueryClient()
  const list = useArchiveList(scope, 'missing', api.listMissingArchives)
  const { total, selected } = list
  const removal = useMutation({
    mutationFn: (ids: string[] | null) =>
      ids ? api.deleteMissingArchives(ids) : api.clearMissingArchives(scope.library?.id),
    onSuccess: async () => {
      list.go(0)
      await Promise.all(
        [['missing-archives'], ['libraries'], ['admin', 'libraries']].map((queryKey) =>
          client.invalidateQueries({ queryKey }),
        ),
      )
    },
  })
  const deleteLabel = t('common.deletePermanently', { count: selected.length })
  async function remove(all: boolean) {
    if (all ? !total : !selected.length) return
    const ok = await list.confirm(
      all ? t('missing.clear') : deleteLabel,
      all
        ? t('missing.confirmClear', { scope: scope.library?.name ?? t('shell.allLibraries') })
        : t('missing.confirmDelete', { count: selected.length }),
    )
    if (ok) removal.mutate(all ? null : selected)
  }
  return (
    <section className="panel stack">
      {list.heading}
      <fieldset className="stack missing-controls" disabled={removal.isPending}>
        {list.toolbar}
        <div className="actions archive-actions">
          {list.selection}
          <button className="danger" disabled={!selected.length} onClick={() => remove(false)}>
            {deleteLabel}
          </button>
          <button className="danger" disabled={!total} onClick={() => remove(true)}>
            {t('missing.clear')}
          </button>
        </div>
        {list.renderRows((item) => (
          <small>
            {t('missing.details', {
              pages: item.page_count,
              labels: item.label_count,
              date: new Date(item.updated_at).toLocaleDateString(locale),
            })}
          </small>
        ))}
      </fieldset>
      {removal.error && <ErrorBox error={removal.error} />}
      {removal.data && (
        <div className="notice" role="status">
          {t('missing.deleted', { count: removal.data.deleted })}
        </div>
      )}
      {list.dialog}
    </section>
  )
}

export default function MissingGalleries({ isAdmin }: { isAdmin: boolean }) {
  return <ScopedArchiveList isAdmin={isAdmin} List={MissingList} />
}
