import { useLayoutEffect, useRef } from 'react'
import { useMutation } from '@tanstack/react-query'
import { api } from '../api/client'
import type { ArchiveDetail, Role } from '../api/types'
import ArchiveEditor, { SourceLink } from '../archive/ArchiveEditor'
import type { MetadataEditor } from '../archive/useMetadataEditor'
import TrashButton from '../archive/TrashButton'
import { ArchiveCategories } from '../browser/MembershipPicker'
import Favorite from '../Favorite'
import { useI18n } from '../i18n'
import { useRunPlugin } from '../plugins/RunPlugin'
import { ErrorBox } from '../ui'
import { X } from '../ui/Icons'
import { parseCatalogParams } from './nextArchive'

export default function Drawer({
  a,
  userId,
  role,
  back,
  update,
  editor,
  close,
}: {
  a: ArchiveDetail
  userId: string
  role: Role
  back: string
  update: (a: ArchiveDetail) => void
  editor: MetadataEditor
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
  const plugin = useRunPlugin({
    archive: a,
    userId,
    role,
    iconOnly: true,
    onApplied: refresh.mutate,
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
            {plugin.button}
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
        {plugin.quickButton}
        {plugin.dialog}
        <ArchiveCategories archiveId={a.id} libraryId={a.library_id} />
        <ArchiveEditor
          a={a}
          editor={editor}
          searchLibraryId={parseCatalogParams(back).library_id ?? a.library_id}
        />
        {a.can_manage && (
          <div className="drawer-trash">
            <TrashButton archive={a} back={back} />
          </div>
        )}
      </aside>
    </>
  )
}
