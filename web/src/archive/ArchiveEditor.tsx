import { useId, useState, type Dispatch, type SetStateAction } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import { externalSource } from '../api/links'
import type { ArchiveDetail, ArchivePatch } from '../api/types'
import { isUserLabel, tagSearchHref } from '../browser/tagSearch'
import { useTagStyle } from '../browser/preferences'
import LabelSearch from '../LabelSearch'
import { useI18n } from '../i18n'
import { ErrorBox, useRequiredFieldMessages } from '../ui'
import { X } from '../ui/Icons'

export type MetadataDraft = { title?: string; description?: string }

export function SourceLink({ value }: { value: ArchiveDetail['source_url'] }) {
  const { t } = useI18n()
  const href = externalSource(value)
  return (
    href && (
      <a className="text-link source-link" href={href} target="_blank" rel="noopener noreferrer">
        {t('plugin.sourceUrl')}: {href}
      </a>
    )
  )
}

export default function ArchiveEditor({
  a,
  update,
  draft,
  setDraft,
  searchLibraryId,
  onTagClick,
  showDescription = true,
}: {
  a: ArchiveDetail
  searchLibraryId?: string
  onTagClick?: () => void
  showDescription?: boolean
  update: (next: ArchiveDetail) => void
  draft: MetadataDraft
  setDraft: Dispatch<SetStateAction<MetadataDraft>>
}) {
  const { t } = useI18n()
  const tagStyle = useTagStyle()
  const client = useQueryClient(),
    tagId = useId(),
    fieldMessages = useRequiredFieldMessages()
  const [label, setLabel] = useState(''),
    [busy, setBusy] = useState(false),
    [saved, setSaved] = useState(false),
    [error, setError] = useState<unknown>()
  const title = draft.title ?? a.title,
    description = draft.description ?? (a.description || '')
  const dirty = title !== a.title || (showDescription && description !== (a.description || ''))
  async function patch(data: ArchivePatch) {
    if (busy || !a.can_manage) return
    setError(null)
    setSaved(false)
    setBusy(true)
    try {
      update(await api.patch(a.id, data))
      void client.invalidateQueries({ queryKey: ['archives'] })
      if (data.title !== undefined) setDraft((current) => (current === draft ? {} : current))
      if (data.add_labels) setLabel('')
      setSaved(true)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  function add() {
    const tag = label.trim()
    if (!tag) return
    if (/^(?::\s*)?untag$/i.test(tag.normalize('NFKC'))) {
      setSaved(false)
      setError({ code: 'system_label_immutable' })
      return
    }
    void patch({ add_labels: [tag] })
  }
  return (
    <section>
      <h3>{t('drawer.tags')}</h3>
      <div className="pills">
        {(a.labels ?? []).filter(isUserLabel).map((l) => (
          <span key={l.id} className="pill tag" style={tagStyle(l)}>
            <Link
              className="tag-link"
              to={tagSearchHref(l, searchLibraryId || a.library_id)}
              onClick={onTagClick}
              title={t('browser.filter', { label: l.normalized_key })}
            >
              {l.normalized_key}
            </Link>
            {a.can_manage && (
              <button
                type="button"
                className="pill-remove"
                aria-label={t('drawer.removeTag', { label: l.normalized_key })}
                title={t('drawer.removeTag', { label: l.normalized_key })}
                disabled={busy}
                onClick={() => patch({ remove_labels: [l.normalized_key] })}
              >
                <X size={12} />
              </button>
            )}
          </span>
        ))}
      </div>
      {a.can_manage && (
        <>
          <label htmlFor={tagId}>{t('drawer.addTag')}</label>
          <fieldset className="inline-form" disabled={busy}>
            <LabelSearch
              id={tagId}
              libraryId={a.library_id}
              q={label}
              update={setLabel}
              acceptLabel={(l) => setLabel(l.normalized_key)}
              submit={add}
            />
            <button disabled={!label.trim()} onClick={add}>
              {t('common.add')}
            </button>
          </fieldset>
          <hr />
          <form
            {...fieldMessages}
            className="stack"
            onSubmit={(e) => {
              e.preventDefault()
              void patch({ title: title.trim(), ...(showDescription ? { description } : {}) })
            }}
          >
            <h3>{t('drawer.edit')}</h3>
            <label>
              {t('common.title')}
              <input
                required
                disabled={busy}
                value={title}
                onChange={(e) => {
                  setSaved(false)
                  setDraft({ ...draft, title: e.target.value })
                }}
              />
            </label>
            {showDescription && (
              <label>
                {t('drawer.description')}
                <textarea
                  rows={5}
                  disabled={busy}
                  value={description}
                  onChange={(e) => {
                    setSaved(false)
                    setDraft({ ...draft, description: e.target.value })
                  }}
                />
              </label>
            )}
            {dirty && <small className="badge">{t('personal.unsavedDraft')}</small>}
            <button className="primary" disabled={busy || !title.trim() || !dirty}>
              {t('drawer.save')}
            </button>
          </form>
          {saved && !dirty && <small role="status">{t('console.saved')}</small>}
        </>
      )}
      {error ? <ErrorBox error={error} /> : null}
    </section>
  )
}
