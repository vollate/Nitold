import { useLayoutEffect, useRef } from 'react'
import { useMutation } from '@tanstack/react-query'
import { api } from '../api/client'
import type { ArchiveDetail, Role } from '../api/types'
import ArchiveEditor, { SourceLink, type MetadataDraft } from '../archive/ArchiveEditor'
import { ArchiveCategories } from '../browser/MembershipPicker'
import Favorite from '../Favorite'
import { useI18n } from '../i18n'
import { RunPluginButton } from '../plugins/RunPlugin'
import { ErrorBox } from '../ui'
import { X } from '../ui/Icons'
import { parseCatalogParams } from './nextArchive'

export default function Drawer({
  a,
  role,
  back,
  update,
  draft,
  setDraft,
  close,
}: {
  a: ArchiveDetail
  role: Role
  back: string
  update: (a: ArchiveDetail) => void
  draft: MetadataDraft
  setDraft: React.Dispatch<React.SetStateAction<MetadataDraft>>
  close: () => void
}) {
  const { t } = useI18n()
  const panel = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    panel.current?.focus({ preventScroll: true })
  }, [])
  const refresh = useMutation({
    mutationFn: async () => update(await api.detail(a.id)),
  })
  return (
    <>
      <div className="drawer-backdrop" aria-hidden="true" onClick={close} />
      <aside
        ref={panel}
        role="dialog"
        aria-modal="false"
        className="drawer"
        tabIndex={-1}
        aria-labelledby="info-title"
      >
        <div className="section-line">
          <div className="eyebrow">{t('drawer.kicker')}</div>
          <div className="actions">
            <Favorite
              iconOnly
              id={a.id}
              value={a.is_favorite}
              update={(value) => update({ ...a, is_favorite: value })}
            />
            {a.can_manage && (
              <RunPluginButton archive={a} role={role} iconOnly onApplied={refresh.mutate} />
            )}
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
        </div>
        {refresh.error && <ErrorBox error={refresh.error} retry={() => refresh.mutate()} />}
        <h2 id="info-title">{a.title}</h2>
        <p className="mono">
          {a.format === 'folder' || a.format === 'seven_zip'
            ? t(`browser.format.${a.format}`)
            : a.format.toUpperCase()}{' '}
          · {t('drawer.pages', { count: a.page_count })}
        </p>
        <SourceLink value={a.source_url} />
        <ArchiveCategories archiveId={a.id} libraryId={a.library_id} />
        <ArchiveEditor
          a={a}
          showDescription={false}
          update={update}
          draft={draft}
          setDraft={setDraft}
          searchLibraryId={parseCatalogParams(back).library_id ?? a.library_id}
        />
      </aside>
    </>
  )
}
