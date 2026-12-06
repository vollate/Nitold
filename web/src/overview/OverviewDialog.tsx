import { useEffect, useRef } from 'react'
import type { ArchiveDetail } from '../api/types'
import { useI18n } from '../i18n'
import { backdropClick } from '../backdrop'
import PageGrid from './PageGrid'

export default function OverviewDialog({
  a,
  update,
  page,
  turn,
  close,
}: {
  a: ArchiveDetail
  update: (a: ArchiveDetail) => void
  page: number
  turn: (page: number) => void
  close: () => void
}) {
  const { t } = useI18n()
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    dialog.querySelector('.page-thumb[aria-current="page"]')?.scrollIntoView({ block: 'center' })
    return () => dialog.close()
  }, [])
  return (
    <dialog
      ref={ref}
      className="overview-dialog"
      aria-labelledby="overview-title"
      onClick={(e) => {
        if (backdropClick(e)) close()
      }}
      onCancel={close}
    >
      <div className="section-line">
        <h2 id="overview-title">{t('browser.overview')}</h2>
        <button autoFocus onClick={close}>
          {t('common.close')} ×
        </button>
      </div>
      <PageGrid
        a={a}
        update={update}
        current={page}
        choose={(n) => {
          turn(n)
          close()
        }}
      />
    </dialog>
  )
}
