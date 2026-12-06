import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import type { Visibility } from '../api/types'
import { admin } from '../api/client'
import { useLibraries } from './shared'
import { useI18n } from '../i18n'
import { Loading, ErrorBox } from '../ui'
export default function Importer() {
  const { t } = useI18n()
  const libs = useLibraries(),
    [library, setLibrary] = useState(''),
    [file, setFile] = useState<File>(),
    [categories, setCategories] = useState(false),
    [visibility, setVisibility] = useState<Visibility>('personal'),
    [enabled, setEnabled] = useState(false)
  const preview = useMutation({ mutationFn: () => admin.previewLRRImport(library, file!) }),
    p = preview.data
  const apply = useMutation({
      mutationFn: () =>
        admin.applyLRRImport(p!.run_id, {
          import_categories: categories,
          category_visibility: visibility,
          enable_categories: categories && enabled,
        }),
    }),
    a = apply.data
  function reset() {
    preview.reset()
    apply.reset()
    setCategories(false)
    setVisibility('personal')
    setEnabled(false)
  }
  if (libs.error) return <ErrorBox error={libs.error} retry={libs.refetch} />
  if (!libs.data) return <Loading />
  return (
    <section className="panel">
      <div className="eyebrow">{t('importer.kicker')}</div>
      <h2>{t('importer.title')}</h2>
      <p>{t('importer.hint')}</p>
      <fieldset className="stack" disabled={preview.isPending || apply.isPending}>
        <label>
          {t('categories.library')}
          <select
            value={library}
            onChange={(e) => {
              reset()
              setLibrary(e.target.value)
            }}
          >
            <option value="">{t('importer.select')}</option>
            {libs.data.items.map((l) => (
              <option key={l.id} value={l.id}>
                {l.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          {t('importer.file')}
          <input
            type="file"
            accept="application/json,.json"
            onChange={(e) => {
              reset()
              setFile(e.target.files?.[0])
            }}
          />
        </label>
        <button
          disabled={!file || !library}
          onClick={() => {
            reset()
            preview.mutate()
          }}
        >
          {t('importer.preview')}
        </button>
        {preview.isPending && <Loading>{t('importer.uploading')}</Loading>}
        {preview.error && <ErrorBox error={preview.error} />}
        {p && (
          <>
            <div className="notice">
              <b>{t('importer.summary', { total: p.summary.total_archives })}</b>
              <p>
                {t('importer.matches', {
                  sha1: p.summary.matched_by_sha1,
                  filename: p.summary.matched_by_filename,
                  unmatched: p.summary.unmatched,
                  ambiguous: p.summary.ambiguous,
                })}
              </p>
              <p>
                {t('importer.totals', {
                  labels: p.summary.total_labels,
                  categories: p.summary.total_categories,
                })}
              </p>
            </div>
            {(
              [
                ['importer.matchedSamples', p.matched_samples],
                ['importer.unmatchedSamples', p.unmatched_samples],
                ['importer.categoryPreviews', p.category_previews],
              ] as const
            ).map(([label, items]) => (
              <details key={label}>
                <summary>
                  {t(label)} ({items?.length ?? 0})
                </summary>
                <pre className="sample-json">{JSON.stringify(items ?? [], null, 2)}</pre>
              </details>
            ))}
            <label className="check">
              <input
                type="checkbox"
                checked={categories}
                disabled={!!a}
                onChange={(e) => setCategories(e.target.checked)}
              />
              {t('importer.importCategories')}
            </label>
            {categories && (
              <>
                <label>
                  {t('importer.visibility')}
                  <select
                    value={visibility}
                    disabled={!!a}
                    onChange={(e) => setVisibility(e.target.value as typeof visibility)}
                  >
                    <option value="personal">{t('categories.personal')}</option>
                    <option value="shared">{t('categories.shared')}</option>
                    <option value="global">{t('categories.global')}</option>
                  </select>
                </label>
                <label className="check">
                  <input
                    type="checkbox"
                    disabled={!!a}
                    checked={enabled}
                    onChange={(e) => setEnabled(e.target.checked)}
                  />
                  {t('importer.enable')}
                </label>
              </>
            )}
            <button className="primary" disabled={!!a} onClick={() => apply.mutate()}>
              {t('importer.apply')}
            </button>
          </>
        )}
        {apply.isPending && <Loading>{t('importer.applying')}</Loading>}
        {apply.error && <ErrorBox error={apply.error} />}
        {a && (
          <div className="notice" role="status">
            {t('importer.complete', {
              tagged: a.archives_tagged,
              labels: a.labels_added,
              imported: a.categories_imported,
              skipped: a.categories_skipped,
              removed: a.untag_removed,
            })}
          </div>
        )}
      </fieldset>
    </section>
  )
}
