import { Link, useLocation, useParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { ArchiveDetail, Label } from '../api/types'
import { AddToCategory } from '../browser/MembershipPicker'
import Favorite from '../Favorite'
import { labelTerm } from '../LabelSearch'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { RunPluginButton } from '../plugins/RunPlugin'
import { catalogQueue } from '../reader/nextArchive'
import PageGrid from './PageGrid'
import { catalogBack } from './pages'

export default function Overview() {
  const { archiveId = '' } = useParams()
  const { state } = useLocation()
  const back = catalogBack(state?.back),
    queue = catalogQueue(state?.queue)
  const client = useQueryClient()
  const key = ['archive', archiveId]
  const detail = useQuery({ queryKey: key, queryFn: () => api.detail(archiveId) })
  const { t, locale } = useI18n()
  const a = detail.data
  const groups = new Map<string, Label[]>()
  for (const l of a?.labels ?? []) {
    if (!groups.has(l.namespace)) groups.set(l.namespace, [])
    groups.get(l.namespace)!.push(l)
  }
  return (
    <main className="shell stack overview-shell">
      <Link to={back} className="text-link">
        ← {t('console.back')}
      </Link>
      {detail.error ? (
        <ErrorBox error={detail.error} retry={detail.refetch} />
      ) : !a ? (
        <Loading />
      ) : (
        <>
          <section className="panel overview-hero">
            <img className="hero-cover" alt="" src={media.cover(a.id, a.cover_page_no ?? 1)} />
            <div className="stack">
              <div>
                <div className="eyebrow">{t('browser.overview')}</div>
                <h1>{a.title}</h1>
                <div className="actions">
                  <span className="badge">
                    {a.format === 'folder' || a.format === 'seven_zip'
                      ? t(`browser.format.${a.format}`)
                      : a.format.toUpperCase()}
                  </span>
                  <span>{t('drawer.pages', { count: a.page_count })}</span>
                  <span className="badge">{t(`overview.status.${a.read_status}`)}</span>
                </div>
                <small>
                  {t('browser.sort.created_at')} ·{' '}
                  <time dateTime={a.created_at}>
                    {new Date(a.created_at).toLocaleDateString(locale)}
                  </time>
                </small>
              </div>
              <div className="actions">
                <Link
                  className="button primary"
                  to={'/read/' + encodeURIComponent(a.id)}
                  state={{ back, queue, from: '/archives/' + encodeURIComponent(a.id) }}
                >
                  {t(a.current_page ? 'overview.continue' : 'overview.read')}
                </Link>
                <Favorite
                  id={a.id}
                  value={a.is_favorite}
                  update={(v) =>
                    client.setQueryData<ArchiveDetail>(
                      key,
                      (prev) => prev && { ...prev, is_favorite: v },
                    )
                  }
                />
                {a.can_manage && <RunPluginButton key={a.id} archive={a} />}
                <AddToCategory archiveId={a.id} libraryId={a.library_id} />
                <a className="button ghost" href={media.download(a.id)} download>
                  ↓ {t('drawer.download')}
                </a>
              </div>
              {a.description && <p className="desc">{a.description}</p>}
              {groups.size > 0 && (
                <div>
                  {[...groups].map(([ns, labels]) => (
                    <div className="tag-group" key={ns}>
                      <strong>{ns || t('gallery.general')}</strong>
                      <div className="pills">
                        {labels.map((l) => (
                          <Link
                            className="pill"
                            key={l.id}
                            to={'/?' + new URLSearchParams({ q: labelTerm(l) })}
                          >
                            {l.name}
                          </Link>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </section>
          <section>
            <h2>{t('overview.pages')}</h2>
            <PageGrid
              key={a.id}
              a={a}
              back={back}
              queue={queue}
              update={(next) => client.setQueryData(key, next)}
            />
          </section>
        </>
      )}
    </main>
  )
}
