import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from 'react-router-dom'
import { api } from '../api/client'
import type { ArchiveDetail } from '../api/types'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { Trash2 } from '../ui/Icons'

export default function TrashButton({ archive, back }: { archive: ArchiveDetail; back: string }) {
  const { t } = useI18n()
  const navigate = useNavigate()
  const client = useQueryClient()
  const { confirm, dialog } = useConfirmation()
  const trash = useMutation({
    mutationFn: api.trashArchive,
    onSuccess: (_, id) => {
      client.removeQueries({ queryKey: ['archive', id] })
      for (const key of ['archives', 'libraries', 'categories', 'trash-archives'])
        void client.invalidateQueries({ queryKey: [key] })
      navigate(back, { replace: true })
    },
  })
  const label = t('common.delete')
  async function move() {
    if (await confirm(t('common.confirmDelete'), t('trash.confirmMove', { title: archive.title })))
      trash.mutate(archive.id)
  }
  return (
    <>
      <button
        type="button"
        className="danger btn-compact"
        aria-label={label}
        title={label}
        disabled={trash.isPending}
        onClick={move}
      >
        <Trash2 /> {label}
      </button>
      {trash.error && <ErrorBox error={trash.error} />}
      {dialog}
    </>
  )
}
