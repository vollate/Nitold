import { useEffect, useRef, useState } from 'react'
import { media } from '../api/client'
import type { ArchiveDetail } from '../api/types'
import ArchiveEditor, { SourceLink, type MetadataDraft } from '../archive/ArchiveEditor'
import { LocaleSwitcher, useI18n } from '../i18n'
import { backdropClick } from '../backdrop'
import { Dialog } from '../ui'
import { Download, Grid, X } from '../ui/Icons'
import { parseCatalogParams } from './nextArchive'
import { AddToCategory } from '../browser/MembershipPicker'
import Favorite from '../Favorite'
import { Bookmarks, PersonalNote } from './PersonalTabs'

const tabs = ['drawer.work', 'drawer.bookmarks', 'drawer.note'] as const

export default function Drawer({
  a,
  back,
  page,
  jump,
  update,
  openOverview,
  draft,
  setDraft,
  close,
}: {
  a: ArchiveDetail
  back: string
  page: number
  jump: (n: number) => void
  update: (a: ArchiveDetail) => void
  draft: MetadataDraft
  setDraft: React.Dispatch<React.SetStateAction<MetadataDraft>>
  openOverview: () => void
  close: () => void
}) {
  const { t } = useI18n()
  const dialog = useRef<HTMLDialogElement>(null),
    [confirmClose, setConfirmClose] = useState(false),
    [tab, setTab] = useState<(typeof tabs)[number]>('drawer.work'),
    [visitedNote, setVisitedNote] = useState(false)
  useEffect(() => {
    const d = dialog.current!
    d.showModal()
    d.focus()
    return () => d.close()
  }, [])
  function requestClose() {
    if (
      (draft.title !== undefined && draft.title !== a.title) ||
      (draft.description !== undefined && draft.description !== (a.description || ''))
    ) {
      setConfirmClose(true)
    } else close()
  }
  return (
    <dialog
      ref={dialog}
      className="drawer"
      tabIndex={-1}
      onClick={(e) => {
        if (backdropClick(e)) requestClose()
      }}
      onCancel={(e) => {
        if (e.target !== e.currentTarget) return
        e.preventDefault()
        requestClose()
      }}
      onKeyDown={(e) => {
        if (
          e.key.toLowerCase() === 'i' &&
          !e.ctrlKey &&
          !e.altKey &&
          !e.metaKey &&
          !confirmClose &&
          !(
            e.target instanceof HTMLElement &&
            e.target.closest('input,textarea,select,[contenteditable=true]')
          )
        ) {
          e.preventDefault()
          e.stopPropagation()
          if (!e.repeat) requestClose()
        }
      }}
      aria-labelledby="info-title"
    >
      <div className="section-line">
        <div className="eyebrow">{t('drawer.kicker')}</div>
        <LocaleSwitcher />
        <button
          type="button"
          className="icon-btn"
          title={t('common.close')}
          aria-label={t('common.close')}
          onClick={requestClose}
        >
          <X />
        </button>
      </div>
      <h2 id="info-title">{a.title}</h2>
      <div className="actions">
        <Favorite
          iconOnly
          id={a.id}
          value={a.is_favorite}
          update={(value) => update({ ...a, is_favorite: value })}
        />
        <AddToCategory withIcon compact archiveId={a.id} libraryId={a.library_id} />
        <button
          type="button"
          className="icon-btn"
          title={t('reader.overviewTitle')}
          aria-label={t('overview.pages')}
          onClick={openOverview}
        >
          <Grid />
        </button>
      </div>
      <nav className="tabs" aria-label={t('drawer.tabs')}>
        {tabs.map((key) => (
          <button
            key={key}
            aria-pressed={key === tab}
            onClick={() => {
              setTab(key)
              if (key === 'drawer.note') setVisitedNote(true)
            }}
          >
            {t(key)}
          </button>
        ))}
      </nav>
      {visitedNote && (
        <div hidden={tab !== 'drawer.note'}>
          <PersonalNote id={a.id} />
        </div>
      )}
      {tab === 'drawer.bookmarks' && (
        <Bookmarks
          id={a.id}
          rid={a.active_revision_id}
          page={page}
          jump={(n) => {
            jump(n)
            close()
          }}
        />
      )}
      {tab === 'drawer.work' && (
        <>
          <p className="desc">{a.description || t('drawer.noDescription')}</p>
          <SourceLink value={a.source_url} />
          <p className="mono">
            {a.format === 'folder' || a.format === 'seven_zip'
              ? t(`browser.format.${a.format}`)
              : a.format.toUpperCase()}{' '}
            · {t('drawer.pages', { count: a.page_count })}
          </p>
          <a
            className="button icon-btn"
            href={media.download(a.id)}
            download
            title={t('drawer.download')}
            aria-label={t('drawer.download')}
          >
            <Download />
          </a>
          <ArchiveEditor
            a={a}
            update={update}
            draft={draft}
            setDraft={setDraft}
            searchLibraryId={parseCatalogParams(back).library_id ?? a.library_id}
          />
        </>
      )}
      {confirmClose && (
        <Dialog title={t('drawer.discardChanges')} close={() => setConfirmClose(false)}>
          <div className="actions">
            <button autoFocus onClick={() => setConfirmClose(false)}>
              {t('common.cancel')}
            </button>
            <button onClick={close}>{t('drawer.keepDraft')}</button>
            <button
              onClick={() => {
                setDraft({})
                close()
              }}
            >
              {t('personal.discardDraft')}
            </button>
          </div>
        </Dialog>
      )}
    </dialog>
  )
}
