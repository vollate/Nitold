import { useEffect, useRef, useState } from 'react'
import { media } from '../api/client'
import type { ArchiveDetail } from '../api/types'
import ArchiveEditor, { SourceLink, type MetadataDraft } from '../archive/ArchiveEditor'
import { LocaleSwitcher, useI18n } from '../i18n'
import { backdropClick } from '../backdrop'
import { AddToCategory } from '../browser/MembershipPicker'
import Favorite from '../Favorite'
import { Bookmarks, PersonalNote } from './PersonalTabs'

const tabs = ['drawer.work', 'drawer.bookmarks', 'drawer.note'] as const

export default function Drawer({
  a,
  page,
  jump,
  update,
  openOverview,
  draft,
  setDraft,
  close,
}: {
  a: ArchiveDetail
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
    closeButton = useRef<HTMLButtonElement>(null),
    [tab, setTab] = useState<(typeof tabs)[number]>('drawer.work'),
    [visitedNote, setVisitedNote] = useState(false)
  useEffect(() => {
    const d = dialog.current!
    d.showModal()
    closeButton.current?.focus()
    return () => d.close()
  }, [])
  return (
    <dialog
      ref={dialog}
      className="drawer"
      onClick={(e) => {
        if (backdropClick(e)) close()
      }}
      onCancel={close}
      aria-labelledby="info-title"
    >
      <div className="section-line">
        <div className="eyebrow">{t('drawer.kicker')}</div>
        <LocaleSwitcher />
        <button ref={closeButton} onClick={close}>
          {t('common.close')} ×
        </button>
      </div>
      <h2 id="info-title">{a.title}</h2>
      <div className="actions">
        <Favorite
          id={a.id}
          value={a.is_favorite}
          update={(value) => update({ ...a, is_favorite: value })}
        />
        <AddToCategory archiveId={a.id} libraryId={a.library_id} />
        <button type="button" title={t('reader.overviewTitle')} onClick={openOverview}>
          <span aria-hidden="true">⊞</span> {t('overview.pages')}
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
          <a className="button" href={media.download(a.id)} download>
            ↓ {t('drawer.download')}
          </a>
          <ArchiveEditor a={a} update={update} draft={draft} setDraft={setDraft} />
        </>
      )}
    </dialog>
  )
}
