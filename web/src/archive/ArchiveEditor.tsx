import { useId, useState, type FocusEvent } from 'react'
import { Link } from 'react-router-dom'
import { externalSource } from '../api/links'
import type { ArchiveDetail } from '../api/types'
import { isUserLabel, tagSearchHref } from '../browser/tagSearch'
import { useTagStyle } from '../browser/preferences'
import LabelSearch from '../LabelSearch'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox } from '../ui'
import { X } from '../ui/Icons'
import { editLabel, labelKey } from './metadataDraft'
import type { MetadataEditor } from './useMetadataEditor'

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
  editor,
  searchLibraryId,
}: {
  a: ArchiveDetail
  editor: MetadataEditor
  searchLibraryId?: string
}) {
  const { t } = useI18n()
  const tagStyle = useTagStyle()
  const { confirm, dialog } = useConfirmation()
  const headingId = useId(),
    tagId = useId()
  const [label, setLabel] = useState('')
  const [labelError, setLabelError] = useState<string>()
  const {
    draft,
    title,
    description,
    showDescription,
    dirty,
    autoSave,
    busy,
    saved,
    error,
    change,
    save,
  } = editor
  const labels = a.labels ?? []
  const removed = new Set(draft.removeLabels?.map(labelKey))
  const visible = labels.filter((l) => isUserLabel(l) && !removed.has(labelKey(l.normalized_key)))
  function edit(value: string, add: boolean) {
    const next = editLabel(labels, draft, value, add)
    if (typeof next === 'string') {
      setLabelError(next)
      return
    }
    setLabelError(undefined)
    if (next !== draft) change(next)
    if (add) setLabel('')
  }
  function removeButton(value: string) {
    const name = t('drawer.removeTag', { label: value })
    return (
      <button
        type="button"
        className="pill-remove"
        aria-label={name}
        title={name}
        onClick={() => edit(value, false)}
      >
        <X size={12} />
      </button>
    )
  }
  function blur(e: FocusEvent) {
    if (autoSave && !e.relatedTarget?.closest('.autosave-toggle')) editor.flush()
  }
  return (
    <section className="stack metadata-editor" aria-labelledby={headingId}>
      <div className="section-line">
        <h3 id={headingId}>{t(a.can_manage ? 'drawer.edit' : 'drawer.tags')}</h3>
        {a.can_manage && (
          <label className="autosave-toggle" onMouseDown={(e) => e.preventDefault()}>
            <input
              type="checkbox"
              checked={autoSave}
              onChange={(e) => editor.toggle(e.target.checked)}
            />
            <span>{t('drawer.autoSave')}</span>
          </label>
        )}
      </div>
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (dirty && title.trim()) void save()
        }}
      >
        {a.can_manage && (
          <>
            <label>
              {t('common.title')}
              <input
                required
                value={title}
                aria-invalid={!title.trim()}
                onChange={(e) => change({ ...draft, title: e.target.value }, true)}
                onBlur={blur}
              />
            </label>
            {showDescription && (
              <label>
                {t('drawer.description')}
                <textarea
                  rows={5}
                  value={description}
                  onChange={(e) => change({ ...draft, description: e.target.value }, true)}
                  onBlur={blur}
                />
              </label>
            )}
          </>
        )}
        <fieldset>
          {a.can_manage && <legend>{t('drawer.tags')}</legend>}
          <div className="pills">
            {visible.map((l) => (
              <span key={l.id} className="pill tag" style={tagStyle(l)}>
                <Link
                  className="tag-link"
                  to={tagSearchHref(l, searchLibraryId || a.library_id)}
                  title={t('browser.filter', { label: l.normalized_key })}
                >
                  {l.normalized_key}
                </Link>
                {a.can_manage && removeButton(l.normalized_key)}
              </span>
            ))}
            {a.can_manage &&
              draft.addLabels?.map((value) => (
                <span
                  key={value}
                  className="pill tag pending"
                  style={tagStyle({ normalized_key: labelKey(value) })}
                >
                  <span className="tag-link">{value}</span>
                  {removeButton(value)}
                </span>
              ))}
          </div>
          {a.can_manage && (
            <>
              <label className="sr-only" htmlFor={tagId}>
                {t('drawer.addTag')}
              </label>
              <div className="inline-form">
                <LabelSearch
                  id={tagId}
                  libraryId={a.library_id}
                  q={label}
                  update={(text) => {
                    setLabelError(undefined)
                    setLabel(text)
                  }}
                  acceptLabel={(l, enter) =>
                    enter ? edit(l.normalized_key, true) : setLabel(l.normalized_key)
                  }
                  submit={() => edit(label, true)}
                />
                <button type="button" disabled={!label.trim()} onClick={() => edit(label, true)}>
                  {t('common.add')}
                </button>
              </div>
            </>
          )}
        </fieldset>
        {a.can_manage && (
          <>
            <div className="actions metadata-actions">
              {!autoSave && (
                <>
                  <button
                    className="primary"
                    type="submit"
                    disabled={busy || !dirty || !title.trim()}
                  >
                    {t('drawer.save')}
                  </button>
                  {dirty && (
                    <button
                      type="button"
                      className="danger"
                      disabled={busy}
                      onClick={async () => {
                        if (
                          !(await confirm(t('drawer.discardChanges'), t('drawer.confirmDiscard')))
                        )
                          return
                        editor.discard()
                        setLabel('')
                        setLabelError(undefined)
                      }}
                    >
                      {t('drawer.discardChanges')}
                    </button>
                  )}
                </>
              )}
              {autoSave && error != null && (
                <button type="button" disabled={busy} onClick={() => void save()}>
                  {t('drawer.retrySave')}
                </button>
              )}
              {!title.trim() && (
                <small className="diff-remove" role="alert">
                  {t('drawer.titleRequired')}
                </small>
              )}
              {!autoSave && dirty && !busy && (
                <small className="badge">{t('personal.unsavedDraft')}</small>
              )}
              <small role="status">
                {busy
                  ? t('drawer.saving')
                  : saved && !dirty && !labelError
                    ? t('console.saved')
                    : null}
              </small>
            </div>
            {labelError && <ErrorBox error={{ code: labelError }} />}
            {error != null && <ErrorBox error={error} />}
          </>
        )}
      </form>
      {dialog}
    </section>
  )
}
