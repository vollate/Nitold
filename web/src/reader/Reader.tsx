import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import type { MetadataDraft } from '../archive/ArchiveEditor'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { api } from '../api/client'
import type { ArchiveDetail, ArchiveReaderSettings, Progress, Preferences } from '../api/types'
import { formatApiError, useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { useLocalProgressMode } from './LocalProgressToggle'
import {
  clampLocalPage,
  isLocalProgressEnabled,
  markLocalReadStatus,
  readLocalProgress,
  subscribeLocalProgress,
  updateLocalPage,
} from './localProgress'
import { spread } from './pages'
import PagedStage from './PagedStage'
import { catalogQueue, inQueueNext, resolveNextArchive, type NextTarget } from './nextArchive'
import { ProgressWriter } from './sync'
import { ArchivePreferences, type ReaderPreferences } from './preferences'
import { readerSettings, settingChange, validOverrides, type ReaderSettings } from './settings'
import {
  clearDeviceReaderSettings,
  readDeviceReaderSettings,
  writeDeviceReaderSettings,
} from './deviceSettings'
import SettingsPanel from './SettingsPanel'
import Drawer from './Drawer'
import OverviewDialog from '../overview/OverviewDialog'
import { catalogBack, requestedPage, returnTarget } from '../overview/pages'

import Webtoon, { type StripHandle } from './Webtoon'
type Session = {
  a: ArchiveDetail
  open: Progress
  prefs?: Preferences
  prefsError?: unknown
  archivePrefs: ArchiveReaderSettings
}

function useReaderExit() {
  const { state } = useLocation()
  const back = catalogBack(state?.back)
  const from = returnTarget(state?.from)
  return {
    back,
    from,
    options: { replace: !from, state: from ? { back, queue: state?.queue } : undefined },
  }
}

function ReturnLink() {
  const { from, back, options } = useReaderExit()
  const { t } = useI18n()
  return (
    <Link to={from ?? back} {...options} className="button">
      ← {t(from ? 'browser.overview' : 'reader.library')}
    </Link>
  )
}

type ReaderProps = { id: string; userId: string; preferences: ReaderPreferences }

export default function Reader(props: ReaderProps) {
  const local = useLocalProgressMode(props.userId)
  return <ReaderSession key={`${props.userId}:${local}`} {...props} local={local} />
}

function ReaderSession({ id, userId, preferences, local }: ReaderProps & { local: boolean }) {
  const { t } = useI18n()
  const [session, setSession] = useState<Session>(),
    [error, setError] = useState<unknown>(),
    [epoch, reload] = useState(0)
  useEffect(() => {
    let live = true
    setSession(undefined)
    setError(null)
    async function load() {
      let prefsError: unknown
      const capturePrefsError = (e: unknown) => {
        prefsError = e
        return undefined
      }
      const [cloud, a, archivePrefs, prefs] = await Promise.all([
        local ? null : api.open(id),
        api.detail(id),
        api.getArchiveReaderSettings(id).catch(() => ({ settings: {}, row_version: 0 })),
        // Flush pending saves before reading the cloud snapshot, not before opening the work.
        preferences
          .flush()
          .catch(capturePrefsError)
          .then(() => api.getPreferences())
          .catch(capturePrefsError),
      ])
      const saved = local ? readLocalProgress(userId, id) : null
      const open: Progress = cloud ?? {
        revision_id: a.active_revision_id,
        current_page: clampLocalPage(saved?.current_page ?? 1, a.page_count),
        furthest_page: clampLocalPage(saved?.furthest_page ?? 1, a.page_count),
        read_status: saved?.read_status ?? 'unread',
        row_version: 0,
      }
      if (a.active_revision_id !== open.revision_id) {
        if (live) setError('reader.revisionChanged')
        return
      }
      if (live) setSession({ open, a, prefs, prefsError, archivePrefs })
    }
    load().catch((e) => {
      if (live) setError(e)
    })
    return () => {
      live = false
    }
  }, [id, userId, local, epoch, preferences])
  const restart = useCallback(() => reload((n) => n + 1), [])
  return session && !error ? (
    <Viewport
      key={epoch}
      userId={userId}
      local={local}
      initial={session}
      preferences={preferences}
      restart={restart}
    />
  ) : (
    <main className="shell">
      <ReturnLink />
      {error ? (
        <ErrorBox error={error} retry={restart} />
      ) : (
        <Loading>{t('reader.restoring')}</Loading>
      )}
    </main>
  )
}
function Viewport({
  userId,
  local,
  initial,
  preferences,
  restart,
}: {
  userId: string
  local: boolean
  initial: Session
  preferences: ReaderPreferences
  restart: () => void
}) {
  const { t } = useI18n()
  const loc = useLocation()
  const { back } = useReaderExit()
  const [jump] = useState(() => requestedPage(loc.search, initial.a.page_count))
  const [a, setArchive] = useState(initial.a),
    [page, setPage] = useState(jump ?? (initial.open.current_page || 1)),
    [status, setStatus] = useState(initial.open.read_status)
  const client = useQueryClient()
  function updateArchive(next: ArchiveDetail) {
    setArchive(next)
    client.setQueryData(['archive', next.id], next)
  }
  const [defaults, setDefaults] = useState(
    () => preferences.pending ?? readerSettings(initial.prefs?.reader_settings),
  )
  const [deviceDefaults, setDeviceDefaults] = useState(() => readDeviceReaderSettings())
  const [overrides, setOverrides] = useState(initial.archivePrefs.settings ?? {})
  const [archivePrefs] = useState(() => new ArchivePreferences(a.id, initial.archivePrefs))
  const baseSettings = { ...defaults, ...validOverrides(deviceDefaults) }
  const settings = { ...baseSettings, ...validOverrides(overrides) }
  const saveVersion = useRef(0)
  const { mode, fit, preset, cover_offset: offset } = settings
  const rtl = settings.direction === 'rtl'
  const navRtl = mode !== 'webtoon' && rtl
  const [saveState, setSaveState] = useState<'idle' | 'saving' | 'saved' | 'deviceSaved'>('idle'),
    [settingsOpen, setSettingsOpen] = useState(false),
    settingsButton = useRef<HTMLButtonElement>(null),
    [archiveError, setArchiveError] = useState<unknown>(),
    [metadata, setMetadata] = useState<MetadataDraft>({}),
    [isFullscreen, setFullscreen] = useState(!!document.fullscreenElement),
    [scrubPage, setScrubPage] = useState<number | null>(null),
    dragging = useRef(false),
    [jumpInput, setJumpInput] = useState<string | null>(null),
    [dialog, setDialog] = useState<'info' | 'overview' | null>(null),
    [chromeHidden, setChromeHidden] = useState(false)
  const [syncError, setSyncError] = useState<unknown>(),
    [cloudPage, setCloudPage] = useState<number>(),
    currentPage = useRef(page),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(initial.prefsError)
  const double = mode === 'double',
    strip = useRef<StripHandle>(null)
  const mounted = useRef(true),
    nav = useNavigate()
  const id = a.id,
    rid = initial.open.revision_id,
    total = a.page_count
  const [writer] = useState(() => {
    if (local)
      return {
        turn: (n: number) => updateLocalPage(userId, id, rid, n, total),
        flush: async (leaving = false) => {
          // Turns and manual status changes are already durable. Only a first
          // visit without a turn needs a position saved on exit.
          if (leaving && isLocalProgressEnabled(userId) && !readLocalProgress(userId, id))
            updateLocalPage(userId, id, rid, currentPage.current, total)
        },
      }
    // A cloud debounce/409 retry may outlive the session which scheduled it.
    function requireCloud() {
      if (isLocalProgressEnabled(userId))
        throw new DOMException('Local progress enabled', 'AbortError')
    }
    return new ProgressWriter(
      initial.open,
      (data, keep) => {
        requireCloud()
        return api.progress(id, data, keep)
      },
      () => {
        requireCloud()
        return api.open(id)
      },
      (p, adopt) => {
        if (!mounted.current) return
        if (p.revision_id !== rid) {
          restart()
          return
        }
        const otherPage = p.current_page || 1
        setCloudPage(adopt && otherPage !== currentPage.current ? otherPage : undefined)
        setStatus(p.read_status)
        setSyncError(null)
      },
      (e) => {
        if (mounted.current) {
          setSyncError(e)
        }
      },
    )
  })
  useEffect(() => {
    if (!local) return
    return subscribeLocalProgress(() => {
      if (!isLocalProgressEnabled(userId)) return
      const saved = readLocalProgress(userId, id)
      const n = clampLocalPage(saved?.current_page ?? 1, total)
      if (n !== currentPage.current) {
        currentPage.current = n
        setPage(n)
        strip.current?.jump(n)
      }
      setStatus(saved?.read_status ?? 'unread')
    })
  }, [userId, id, total, local])
  useEffect(() => {
    const params = new URLSearchParams(loc.search)
    if (jump === null || !params.has('page')) return
    if (jump !== initial.open.current_page) {
      writer.turn(jump)
    }
    params.delete('page')
    nav(
      { pathname: loc.pathname, search: params.toString(), hash: loc.hash },
      { replace: true, state: loc.state },
    )
  }, [writer, jump, initial.open.current_page, nav, loc])
  useEffect(() => {
    mounted.current = true
    const flush = () => {
      void writer.flush(true).catch(() => {})
    }
    window.addEventListener('pagehide', flush)
    return () => {
      mounted.current = false
      window.removeEventListener('pagehide', flush)
      flush()
    }
  }, [writer])
  const pages = useMemo(() => spread(page, total, double, offset), [page, total, double, offset]),
    first = pages[0],
    last = pages[pages.length - 1]
  const [initialQueue] = useState(() => catalogQueue(loc.state?.queue))
  // undefined = not resolved; null = confirmed end of list.
  const [nextTarget, setNextTarget] = useState<NextTarget | null | undefined>(
    () => inQueueNext(initialQueue, id) ?? undefined,
  )
  const [navigating, setNavigating] = useState(false),
    navigatingRef = useRef(false)
  const pending = useRef<{
    controller: AbortController
    result: Promise<NextTarget | null>
  } | null>(null)
  const lookup = useCallback(() => {
    if (pending.current) return pending.current.result
    const controller = new AbortController()
    const result = resolveNextArchive({
      currentId: id,
      libraryId: a.library_id,
      back,
      queue: initialQueue,
      fetchArchives: api.archives,
      fetchCategoryArchives: api.listCategoryArchives,
      signal: controller.signal,
    })
      .then((target) => {
        controller.signal.throwIfAborted()
        setNextTarget(target)
        return target
      })
      .finally(() => {
        if (pending.current?.controller === controller) pending.current = null
      })
    pending.current = { controller, result }
    return result
  }, [id, a.library_id, back, initialQueue])
  const nearEnd = last >= Math.max(1, total - 1)
  useEffect(() => {
    if (nearEnd && nextTarget === undefined) void lookup().catch(() => {}) // retry on explicit advance
    return () => {
      pending.current?.controller.abort()
      pending.current = null
    }
  }, [nearEnd, nextTarget, lookup])
  async function goNextArchive() {
    if (busy || navigatingRef.current) return
    navigatingRef.current = true
    setNavigating(true)
    try {
      const target = nextTarget === undefined ? await lookup() : nextTarget
      if (!mounted.current) return
      if (!target) return
      if (page < total) writer.turn(total)
      await writer.flush(true).catch(() => {})
      if (mounted.current)
        nav('/read/' + encodeURIComponent(target.next.id), {
          state: { back: target.back, queue: target.queue },
        })
    } catch (e) {
      if (mounted.current && !(e instanceof DOMException && e.name === 'AbortError')) setError(e)
    } finally {
      navigatingRef.current = false
      if (mounted.current) setNavigating(false)
    }
  }
  const nextTitle =
    last === total && nextTarget
      ? t('reader.nextArchiveTitle', { title: nextTarget.next.title })
      : undefined
  function turn(n: number, scroll = true) {
    if (busy || navigatingRef.current || n < 1 || n > total) return
    if (scroll) strip.current?.jump(n)
    if (page === n) return
    currentPage.current = n
    setPage(n)
    if (cloudPage === undefined) writer.turn(n)
    else if (n === cloudPage) setCloudPage(undefined)
  }
  function move(forward: boolean) {
    if (forward) {
      if (last < total) turn(last + 1)
      else if (last === total) void goNextArchive()
    } else if (first > 1) turn(spread(first - 1, total, double, offset)[0])
  }
  async function fullscreen() {
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await document.documentElement.requestFullscreen()
    } catch (e) {
      setError(e)
    }
  }
  useEffect(() => {
    const update = () => setFullscreen(!!document.fullscreenElement)
    document.addEventListener('fullscreenchange', update)
    return () => document.removeEventListener('fullscreenchange', update)
  }, [])
  useEffect(() => {
    if (!settingsOpen) return
    function outside(e: Event) {
      if (!(
        e.target instanceof Element &&
        e.target.closest('.reader-settings-panel,[aria-controls="reader-settings"]')
      ))
        setSettingsOpen(false)
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
    }
  }, [settingsOpen])
  useEffect(() => {
    function key(e: KeyboardEvent) {
      if (settingsOpen) {
        if (e.key === 'Escape') {
          setSettingsOpen(false)
          settingsButton.current?.focus()
        }
        return
      }
      if (
        e.ctrlKey ||
        e.metaKey ||
        e.altKey ||
        (e.target instanceof HTMLElement &&
          e.target.closest('input,textarea,select,[contenteditable=true]'))
      )
        return
      if (dialog === 'info') return
      if (e.key.toLowerCase() === 'o') {
        e.preventDefault()
        if (!e.repeat) setDialog((open) => (open === 'overview' ? null : 'overview'))
        return
      }
      if (dialog === 'overview') return
      switch (e.key.toLowerCase()) {
        case 'home':
          turn(1)
          break
        case 'end':
          turn(total)
          break
        case 'arrowleft':
        case 'a':
          move(rtl)
          break
        case 'arrowright':
        case 'd':
          move(!rtl)
          break
        case ' ':
          if (!e.shiftKey && e.target instanceof HTMLElement && e.target.closest('button,a')) return
          if (mode === 'webtoon') strip.current?.scrollStep(e.shiftKey ? -1 : 1)
          else move(!e.shiftKey)
          break
        case 'f':
          void fullscreen()
          break
        case 'i':
          if (!e.repeat) setDialog('info')
          break
        case 'escape':
          if (!chromeHidden) return
          setChromeHidden(false)
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  })
  async function changeArchive(change: Partial<ReaderSettings> | null) {
    const version = ++saveVersion.current
    const patch = change && settingChange(settings, change)
    setOverrides((prev) => (patch ? { ...prev, ...patch } : {}))
    setSaveState((prev) => (prev === 'saving' ? prev : 'idle'))
    setArchiveError(null)
    try {
      const saved = await archivePrefs.save(patch)
      if (mounted.current && version === saveVersion.current) setOverrides(saved ?? {})
    } catch (e) {
      if (mounted.current && version === saveVersion.current) setArchiveError(e)
    }
  }
  function saveDevice() {
    setDeviceDefaults(writeDeviceReaderSettings(settings))
    setSaveState('deviceSaved')
  }
  function clearDevice() {
    clearDeviceReaderSettings()
    setDeviceDefaults({})
    setSaveState('idle')
  }
  async function saveDefaults() {
    const version = saveVersion.current
    setSaveState('saving')
    setError(null)
    try {
      await preferences.save(settings)
      if (mounted.current) {
        setDefaults(settings)
        setSaveState(version === saveVersion.current ? 'saved' : 'idle')
      }
    } catch (e) {
      if (mounted.current) {
        setError(e)
        setSaveState('idle')
      }
    }
  }
  function commitScrub(e: React.PointerEvent<HTMLInputElement>) {
    if (!dragging.current) return
    dragging.current = false
    turn(scrubPage ?? Number(e.currentTarget.value))
    setScrubPage(null)
  }
  async function mark() {
    setBusy(true)
    setError(null)
    try {
      await writer.flush()
      const next = status === 'read' ? 'unread' : 'read'
      if (!mounted.current) return
      const r = isLocalProgressEnabled(userId)
        ? markLocalReadStatus(userId, id, rid, next, total)
        : await api.status(id, next)
      setStatus(r.read_status)
      setSyncError(null)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="reader" data-immersive={chromeHidden}>
      <header className="reader-head" inert={chromeHidden}>
        <ReturnLink />
        <div className="reader-title">
          <h1>{a.title}</h1>
        </div>
        <button
          title={t(isFullscreen ? 'reader.exitFullscreen' : 'reader.fullscreenTitle')}
          onClick={fullscreen}
        >
          {t(isFullscreen ? 'reader.exitFullscreen' : 'reader.fullscreen')}
        </button>
        <button
          title={t('reader.overviewTitle')}
          aria-label={t('reader.overviewTitle')}
          onClick={() => setDialog('overview')}
        >
          <span aria-hidden="true">⊞</span> {t('browser.overview')}
        </button>
        <button title={t('reader.infoTitle')} onClick={() => setDialog('info')}>
          {t('reader.info')}
        </button>
        <button
          ref={settingsButton}
          aria-label={t('reader.settings')}
          title={t('reader.settings')}
          aria-controls="reader-settings"
          aria-expanded={settingsOpen}
          onClick={() => setSettingsOpen(!settingsOpen)}
        >
          ⚙
        </button>
        {settingsOpen && (
          <SettingsPanel
            userId={userId}
            settings={settings}
            change={changeArchive}
            reset={() => changeArchive(null)}
            hasOverrides={!!Object.keys(overrides).length}
            hasDeviceDefaults={Object.keys(validOverrides(deviceDefaults)).length > 0}
            saveDevice={saveDevice}
            clearDevice={clearDevice}
            deviceSaved={saveState === 'deviceSaved'}
            save={saveDefaults}
            saving={saveState === 'saving'}
            saved={saveState === 'saved'}
            mark={mark}
            read={status === 'read'}
            busy={busy}
          />
        )}
      </header>
      <div
        className="canvas"
        onClick={(e) => {
          if (
            e.target instanceof Element &&
            !e.target.closest('button,a,input,select,textarea,[role="button"]')
          )
            setChromeHidden((hidden) => !hidden)
        }}
      >
        <button
          className="chrome-toggle"
          aria-pressed={chromeHidden}
          onClick={() => setChromeHidden((hidden) => !hidden)}
        >
          {t('reader.immersive')}
        </button>
        {mode === 'webtoon' ? (
          <Webtoon
            archive={a}
            preset={preset}
            preload={settings.preload_pages}
            handle={strip}
            initialPage={page}
            back={back}
            maxWidth={settings.webtoon_width}
            nextState={
              nextTarget
                ? { title: nextTarget.next.title, open: goNextArchive, busy: busy || navigating }
                : nextTarget === null
                  ? 'none'
                  : 'loading'
            }
            fit={fit}
            onPage={(n) => turn(n, false)}
          />
        ) : (
          <PagedStage
            key={JSON.stringify([id, rid, preset])}
            id={id}
            rid={rid}
            pages={pages}
            total={total}
            rtl={rtl}
            fit={fit}
            preset={preset}
            preload={settings.preload_pages}
            previous={!busy && !navigating && first > 1}
            next={!busy && !navigating && (last < total || nextTarget !== null)}
            move={move}
          />
        )}
      </div>
      <footer className="reader-foot" inert={chromeHidden}>
        {error ? <ErrorBox error={error} /> : null}
        {archiveError ? <ErrorBox error={archiveError} retry={() => changeArchive({})} /> : null}
        <div className="reader-nav" dir={navRtl ? 'rtl' : 'ltr'}>
          <button
            aria-label={t('reader.firstPage')}
            title={t('reader.firstPageTitle')}
            disabled={busy || navigating || first === 1}
            onClick={() => turn(1)}
          >
            <span aria-hidden="true" dir="ltr">
              {navRtl ? '»' : '«'}
            </span>
          </button>
          <button disabled={busy || navigating || first === 1} onClick={() => move(false)}>
            {t('common.previous')}
          </button>
          <input
            type="range"
            dir={navRtl ? 'rtl' : 'ltr'}
            aria-label={t('reader.jump')}
            min={1}
            max={total}
            value={scrubPage ?? page}
            disabled={busy}
            onPointerDown={(e) => {
              dragging.current = true
              e.currentTarget.setPointerCapture(e.pointerId)
            }}
            onChange={(e) =>
              dragging.current ? setScrubPage(+e.target.value) : turn(+e.target.value)
            }
            onPointerUp={commitScrub}
            onPointerCancel={commitScrub}
          />
          {jumpInput === null ? (
            <button
              className="page-readout"
              dir="ltr"
              title={t('reader.jump')}
              onClick={() => setJumpInput(String(page))}
            >
              {scrubPage ?? first}
              {scrubPage === null && last !== first ? '–' + last : ''} / {total}
            </button>
          ) : (
            <form
              dir="ltr"
              onSubmit={(e) => {
                e.preventDefault()
                turn(Number(jumpInput))
                setJumpInput(null)
              }}
            >
              <input
                type="number"
                aria-label={t('reader.jump')}
                autoFocus
                required
                min={1}
                max={total}
                value={jumpInput}
                onFocus={(e) => e.target.select()}
                onChange={(e) => setJumpInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') {
                    e.stopPropagation()
                    setJumpInput(null)
                  }
                }}
              />
            </form>
          )}
          <button
            disabled={busy || navigating || (last === total && nextTarget === null)}
            title={nextTitle}
            aria-label={nextTitle}
            onClick={() => move(true)}
          >
            {nextTitle ? (
              <bdi dir="ltr">
                {navRtl ? '← ' + t('reader.nextArchive') : t('reader.nextArchive') + ' →'}
              </bdi>
            ) : (
              t('common.next')
            )}
          </button>
          <button
            aria-label={t('reader.lastPage')}
            title={t('reader.lastPageTitle')}
            disabled={busy || navigating || last === total}
            onClick={() => turn(total)}
          >
            <span aria-hidden="true" dir="ltr">
              {navRtl ? '«' : '»'}
            </span>
          </button>
        </div>
        <div role="status" className="sync">
          {mode !== 'webtoon' && last === total && nextTarget === null && (
            <span>{t('reader.endOfList')} </span>
          )}
          {syncError != null && (
            <>
              {formatApiError(syncError, t)}{' '}
              <button onClick={() => void writer.flush().catch(() => {})}>
                {t('reader.sync.retry')}
              </button>
            </>
          )}
          {cloudPage !== undefined && (
            <>
              {t('reader.cloudPage', { page: cloudPage })}{' '}
              <button
                onClick={() => {
                  setPage(cloudPage)
                  currentPage.current = cloudPage
                  strip.current?.jump(cloudPage)
                  setCloudPage(undefined)
                }}
              >
                {t('reader.jumpCloud', { page: cloudPage })}
              </button>{' '}
              <button
                onClick={() => {
                  writer.turn(page)
                  setCloudPage(undefined)
                }}
              >
                {t('reader.stay')}
              </button>
            </>
          )}
        </div>
      </footer>
      {dialog === 'overview' && (
        <OverviewDialog
          a={a}
          update={updateArchive}
          page={page}
          turn={turn}
          close={() => setDialog(null)}
        />
      )}
      {dialog === 'info' && (
        <Drawer
          draft={metadata}
          setDraft={setMetadata}
          page={page}
          jump={turn}
          a={a}
          update={updateArchive}
          openOverview={() => setDialog('overview')}
          close={() => setDialog(null)}
        />
      )}
    </main>
  )
}
