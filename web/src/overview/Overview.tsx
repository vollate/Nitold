import { useState, useSyncExternalStore } from 'react'
import ArchiveEditor, { SourceLink } from '../archive/ArchiveEditor'
import { useMetadataEditor } from '../archive/useMetadataEditor'
import TrashButton from '../archive/TrashButton'
import { Link, useLocation, useParams, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, media } from '../api/client'
import type { ArchiveDetail, Label, User } from '../api/types'
import { ArchiveCategories } from '../browser/MembershipPicker'
import { isUserLabel, tagSearchHref } from '../browser/tagSearch'
import { useTagStyle } from '../browser/preferences'
import Favorite from '../Favorite'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { ArrowLeft, BookOpen, Download } from '../ui/Icons'
import { RunPluginButton } from '../plugins/RunPlugin'
import {
  clampLocalPage,
  isLocalProgressEnabled,
  readLocalProgress,
  subscribeLocalProgress,
} from '../reader/localProgress'
import { catalogQueue } from '../reader/nextArchive'
import PageGrid from './PageGrid'
import { catalogBack } from './pages'

type Props = { userId: string; role: User['role'] }

export default function Overview(props: Props) {
  const { archiveId = '' } = useParams()
  return <ArchiveOverview key={archiveId} archiveId={archiveId} {...props} />
}

const sections = ['overview.pages', 'overview.edit'] as const
function ArchiveOverview({ archiveId, userId, role }: Props & { archiveId: string }) {
  const { state } = useLocation()
  const [params, setParams] = useSearchParams(),
    [slice, setSlice] = useState(1)
  const back = catalogBack(state?.back),
    queue = catalogQueue(state?.queue)
  const client = useQueryClient()
  const key = ['archive', archiveId]
  const detail = useQuery({ queryKey: key, queryFn: () => api.detail(archiveId) })
  const { t, locale } = useI18n()
  const tagStyle = useTagStyle()
  const a = detail.data,
    tab = a?.can_manage && params.get('tab') === 'edit' ? 'overview.edit' : 'overview.pages',
    readPath = '/read/' + encodeURIComponent(archiveId),
    readerState = { back, queue, from: '/archives/' + encodeURIComponent(archiveId) },
    catalogLibrary = new URLSearchParams(back.slice(1)).get('library_id'),
    update = (next: ArchiveDetail) => client.setQueryData(key, next)
  const editor = useMetadataEditor(a, update)
  function setTab(section: (typeof sections)[number]) {
    if (section === tab) return
    const next = new URLSearchParams(params)
    if (section === 'overview.edit') next.set('tab', 'edit')
    else next.delete('tab')
    setParams(next, { state })
  }
  // undefined uses cloud progress; null is an unread work in local mode.
  const local = useSyncExternalStore(subscribeLocalProgress, () =>
    isLocalProgressEnabled(userId) ? readLocalProgress(userId, archiveId) : undefined,
  )
  const progress =
    local === undefined || !a
      ? a
      : {
          read_status: local?.read_status ?? 'unread',
          current_page: local ? clampLocalPage(local.current_page, a.page_count) : null,
        }
  const groups = new Map<string, Label[]>()
  for (const l of a?.labels ?? []) {
    if (!isUserLabel(l)) continue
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
      ) : !a || !progress ? (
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
                  <span className="badge">{t(`overview.status.${progress.read_status}`)}</span>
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
                  aria-label={t(progress.current_page ? 'overview.continue' : 'overview.read')}
                >
                  <BookOpen />{' '}
                  {t(progress.current_page ? 'overview.continue.short' : 'overview.read.short')}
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
                {a.can_manage && (
                  <RunPluginButton key={a.id} archive={a} role={role} userId={userId} />
                )}
                <a className="button btn-compact" href={media.download(a.id)} download>
                  <Download /> {t('gallery.download')}
                </a>
                {a.can_manage && <TrashButton archive={a} back={back} />}
              </div>
              <SourceLink value={a.source_url} />
              {a.description && <p className="desc">{a.description}</p>}
              <ArchiveCategories archiveId={a.id} libraryId={a.library_id} />
              {groups.size > 0 && (
                <div>
                  {[...groups].map(([ns, labels]) => (
                    <div className="tag-group" key={ns}>
                      <strong>{ns || t('gallery.general')}</strong>
                      <div className="pills">
                        {labels.map((l) => (
                          <Link
                            className="pill tag tag-link"
                            style={tagStyle(l)}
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
            {a.can_manage && (
              <nav className="tabs" aria-label={t('browser.overview')}>
                {sections.map((s) => (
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
            )}
            {tab === 'overview.edit' ? (
              <ArchiveEditor
                a={a}
                searchLibraryId={catalogLibrary || a.library_id}
                editor={editor}
              />
            ) : (
              <PageGrid
                a={a}
                back={back}
                queue={queue}
                update={update}
                slice={slice}
                onSliceChange={setSlice}
              />
            )}
          </section>
        </>
      )}
    </main>
  )
}
