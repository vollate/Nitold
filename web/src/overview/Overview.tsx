import { useState } from 'react'
import ArchiveEditor, { SourceLink, type MetadataDraft } from '../archive/ArchiveEditor'
import { Bookmarks, PersonalNote } from '../reader/PersonalTabs'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { ArchiveDetail, Label, User } from '../api/types'
import { AddToCategory } from '../browser/MembershipPicker'
import { tagSearchHref } from '../browser/tagSearch'
import Favorite from '../Favorite'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { ArrowLeft, BookOpen, Download } from '../ui/Icons'
import { RunPluginButton } from '../plugins/RunPlugin'
import { catalogQueue } from '../reader/nextArchive'
import PageGrid from './PageGrid'
import { catalogBack } from './pages'

type Props = { role: User['role'] }

export default function Overview({ role }: Props) {
  const { archiveId = '' } = useParams()
  return <ArchiveOverview key={archiveId} archiveId={archiveId} role={role} />
}

const sections = ['overview.pages', 'overview.personal', 'overview.edit'] as const
function ArchiveOverview({ archiveId, role }: Props & { archiveId: string }) {
  const { state } = useLocation(),
    navigate = useNavigate()
  const [tab, setTab] = useState<(typeof sections)[number]>('overview.pages'),
    [draft, setDraft] = useState<MetadataDraft>({})
  const back = catalogBack(state?.back),
    queue = catalogQueue(state?.queue)
  const client = useQueryClient()
  const key = ['archive', archiveId]
  const detail = useQuery({ queryKey: key, queryFn: () => api.detail(archiveId) })
  const { t, locale } = useI18n()
  const a = detail.data,
    readPath = '/read/' + encodeURIComponent(archiveId),
    readerState = { back, queue, from: '/archives/' + encodeURIComponent(archiveId) },
    catalogLibrary = new URLSearchParams(back.slice(1)).get('library_id'),
    update = (next: ArchiveDetail) => client.setQueryData(key, next)
  const groups = new Map<string, Label[]>()
  for (const l of a?.labels ?? []) {
    if (!groups.has(l.namespace)) groups.set(l.namespace, [])
    groups.get(l.namespace)!.push(l)
  }
  return (
    <main className="shell stack overview-shell">
      <Link to={back} className="text-link inline-flex items-center gap-1">
        <ArrowLeft /> {t('console.back')}
      </Link>
      {detail.error ? (
        <ErrorBox error={detail.error} retry={detail.refetch} />
      ) : !a ? (
        <Loading />
      ) : (
        <>
          <section className="panel overview-hero">
            <Link
              className="hero-cover-link"
              to={readPath}
              state={readerState}
              aria-label={t('browser.read', { title: a.title })}
            >
              <img className="hero-cover" alt="" src={media.cover(a.id, a.cover_page_no ?? 1)} />
            </Link>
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
              <div className="actions overview-actions">
                <Link
                  className="button primary btn-compact"
                  to={readPath}
                  state={readerState}
                  aria-label={t(a.current_page ? 'overview.continue' : 'overview.read')}
                >
                  <BookOpen />{' '}
                  {t(a.current_page ? 'overview.continue.short' : 'overview.read.short')}
                </Link>
                <Favorite
                  iconOnly
                  id={a.id}
                  value={a.is_favorite}
                  update={(v) =>
                    client.setQueryData<ArchiveDetail>(
                      key,
                      (prev) => prev && { ...prev, is_favorite: v },
                    )
                  }
                />
                {a.can_manage && <RunPluginButton key={a.id} archive={a} role={role} />}
                <AddToCategory withIcon archiveId={a.id} libraryId={a.library_id} />
                <a className="button ghost btn-compact" href={media.download(a.id)} download>
                  <Download /> {t('drawer.download')}
                </a>
              </div>
              <SourceLink value={a.source_url} />
              {a.description && <p className="desc">{a.description}</p>}
              {groups.size > 0 && (
                <div>
                  {[...groups].map(([ns, labels]) => (
                    <div className="tag-group" key={ns}>
                      <strong>{ns || t('gallery.general')}</strong>
                      <div className="pills">
                        {labels.map((l) => (
                          <Link
                            className="pill tag-link"
                            key={l.id}
                            to={tagSearchHref(l, catalogLibrary || a.library_id)}
                            title={t('browser.filter', { label: l.normalized_key })}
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
          <section className="stack">
            <nav className="tabs" aria-label={t('browser.overview')}>
              {sections
                .filter((s) => s !== 'overview.edit' || a.can_manage)
                .map((s) => (
                  <button
                    key={s}
                    aria-label={t(s)}
                    aria-pressed={s === tab}
                    onClick={() => setTab(s)}
                  >
                    {t(`${s}.short`)}
                  </button>
                ))}
            </nav>
            {tab === 'overview.pages' && (
              <PageGrid a={a} back={back} queue={queue} update={update} />
            )}
            {tab === 'overview.personal' && (
              <>
                <Bookmarks
                  id={a.id}
                  rid={a.active_revision_id}
                  page={a.current_page || 1}
                  jump={(n) => navigate(`${readPath}?page=${n}`, { state: readerState })}
                />
                <PersonalNote id={a.id} />
              </>
            )}
            {tab === 'overview.edit' && a.can_manage && (
              <ArchiveEditor
                a={a}
                searchLibraryId={catalogLibrary || a.library_id}
                update={update}
                draft={draft}
                setDraft={setDraft}
              />
            )}
          </section>
        </>
      )}
    </main>
  )
}
