import { useEffect, useRef } from 'react'
import type { ArchiveDetail } from '../api/types'
import { useI18n } from '../i18n'
import { backdropClick } from '../backdrop'
import { X } from '../ui/Icons'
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
    if (!dialog.contains(document.activeElement)) dialog.focus()
    dialog.querySelector('.page-thumb[aria-current="page"]')?.scrollIntoView({ block: 'center' })
    return () => dialog.close()
  }, [])
  return (
    <dialog
      ref={ref}
      tabIndex={-1}
      className="overview-dialog"
      aria-labelledby="overview-title"
      onClick={(e) => {
        if (backdropClick(e)) close()
      }}
      onCancel={close}
    >
      <div className="section-line">
        <h2 id="overview-title">{t('browser.overview')}</h2>
        <button
          type="button"
          className="icon-btn"
          title={t('common.close')}
          aria-label={t('common.close')}
          onClick={close}
        >
          <X />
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
