import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { ArchiveDetail, ArchivePatch } from '../api/types'
import { LocaleSwitcher, useI18n } from '../i18n'
import { backdropClick } from '../backdrop'
import { ErrorBox, useRequiredFieldMessages } from '../ui'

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
  close,
}: {
  a: ArchiveDetail
  page: number
  jump: (n: number) => void
  update: (a: ArchiveDetail) => void
  openOverview: () => void
  close: () => void
}) {
  const { t } = useI18n()
  const client = useQueryClient()
  const fieldMessages = useRequiredFieldMessages()
  const dialog = useRef<HTMLDialogElement>(null),
    [tab, setTab] = useState<(typeof tabs)[number]>('drawer.work'),
    [title, setTitle] = useState(a.title),
    [desc, setDesc] = useState(a.description || ''),
    [label, setLabel] = useState(''),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>()
  useEffect(() => {
    const d = dialog.current!
    d.showModal()
    return () => d.close()
  }, [])
  useEffect(() => {
    setTitle(a.title)
    setDesc(a.description || '')
  }, [a.id, a.title, a.description])
  async function patch(data: ArchivePatch) {
    setError(null)
    setBusy(true)
    try {
      update(await api.patch(a.id, data))
      void client.invalidateQueries({ queryKey: ['archives'] })
      if (data.add_labels) setLabel('')
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  function add(e: FormEvent) {
    e.preventDefault()
    const tag = label.trim()
    if (!tag) return
    if (['untag', ':untag'].includes(tag.normalize('NFKC').toLowerCase())) {
      setError({ code: 'system_label_immutable' })
      return
    }
    void patch({ add_labels: [tag] })
  }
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
        <button onClick={close} autoFocus>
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
          <button key={key} aria-pressed={key === tab} onClick={() => setTab(key)}>
            {t(key)}
          </button>
        ))}
      </nav>
      {tab === 'drawer.bookmarks' ? (
        <Bookmarks
          id={a.id}
          rid={a.active_revision_id}
          page={page}
          jump={(n) => {
            jump(n)
            close()
          }}
        />
      ) : tab === 'drawer.note' ? (
        <PersonalNote id={a.id} />
      ) : (
        <>
          <p className="desc">{a.description || t('drawer.noDescription')}</p>
          <p className="mono">
            {a.format === 'folder' || a.format === 'seven_zip'
              ? t(`browser.format.${a.format}`)
              : a.format.toUpperCase()}{' '}
            · {t('drawer.pages', { count: a.page_count })}
          </p>
          <a className="button" href={media.download(a.id)} download>
            ↓ {t('drawer.download')}
          </a>
          <h3>{t('drawer.tags')}</h3>
          <div className="pills">
            {(a.labels || []).map((l) => (
              <span key={l.id} className="pill">
                {l.normalized_key}
                {a.can_manage && !l.is_system && l.normalized_key !== ':untag' && (
                  <button
                    title={t('drawer.removeTag', { label: l.normalized_key })}
                    disabled={busy}
                    onClick={() => patch({ remove_labels: [l.normalized_key] })}
                  >
                    ×
                  </button>
                )}
              </span>
            ))}
          </div>
          {a.can_manage && (
            <>
              <form {...fieldMessages} className="inline-form" onSubmit={add}>
                <label>
                  {t('drawer.addTag')}
                  <input
                    value={label}
                    onChange={(e) => setLabel(e.target.value)}
                    placeholder={t('drawer.tagPlaceholder')}
                    required
                  />
                </label>
                <button disabled={busy}>{t('common.add')}</button>
              </form>
              <hr />
              <form
                {...fieldMessages}
                className="stack"
                onSubmit={(e) => {
                  e.preventDefault()
                  void patch({ title: title.trim(), description: desc })
                }}
              >
                <h3>{t('drawer.edit')}</h3>
                <label>
                  {t('common.title')}
                  <input required value={title} onChange={(e) => setTitle(e.target.value)} />
                </label>
                <label>
                  {t('drawer.description')}
                  <textarea rows={5} value={desc} onChange={(e) => setDesc(e.target.value)} />
                </label>
                <button
                  className="primary"
                  disabled={
                    busy ||
                    !title.trim() ||
                    (title.trim() === a.title && desc === (a.description || ''))
                  }
                >
                  {t('drawer.save')}
                </button>
              </form>
            </>
          )}
        </>
      )}
      {error ? <ErrorBox error={error} /> : null}
    </dialog>
  )
}
