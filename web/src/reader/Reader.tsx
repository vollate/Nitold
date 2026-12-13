import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import type { MetadataDraft } from '../archive/ArchiveEditor'
import { Link, useLocation, useNavigate, type NavigateFunction } from 'react-router-dom'
import { api, media } from '../api/client'
import type {
  ArchiveDetail,
  ArchiveReaderSettings,
  Progress,
  Preferences,
  Role,
} from '../api/types'
import { formatApiError, useI18n } from '../i18n'
import { Dialog, ErrorBox, Loading } from '../ui'
import {
  ArrowLeft,
  BookNext,
  ChevronLeft,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
  Download,
  ExitNativeFullscreen,
  ExitWebFullscreen,
  Grid,
  Info,
  NativeFullscreen,
  Settings,
  WebFullscreen,
} from '../ui/Icons'
import { useReaderDisplay } from './useReaderDisplay'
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
import {
  catalogQueue,
  inQueueNext,
  inQueuePrev,
  resolveNextArchive,
  resolvePrevArchive,
  type ArchiveLookup,
  type NextTarget,
  type PrevTarget,
} from './nextArchive'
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
  // The fallback '/' is a destination, not evidence of a catalog history entry.
  return { ...(state?.back === back && { back }), from }
}

export function navigateArchive(
  nav: NavigateFunction,
  target: NextTarget | PrevTarget,
  exit: ReturnType<typeof useReaderExit>,
) {
  const previous = 'prev' in target
  const item = previous ? target.prev : target.next
  return nav('/read/' + encodeURIComponent(item.id), {
    replace: true,
    state: { ...exit, queue: target.queue, ...(previous && { startAt: 'end' }) },
  })
}

function ReturnLink() {
  const { from, back } = useReaderExit()
  const nav = useNavigate()
  const { t } = useI18n()
  const label = t(from ? 'browser.overview' : 'reader.library')
  return (
    <Link
      to={from ?? back ?? '/'}
      replace
      onClick={(e) => {
        // Catalog and overview links pushed the one reader entry. Pop it rather
        // than pushing a duplicate overview that would lead back to the reader.
        if ((!from && !back) || !(window.history.state?.idx > 0)) return
        if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        nav(-1)
      }}
      className="button icon-btn"
      aria-label={label}
      title={label}
    >
      <ArrowLeft />
    </Link>
  )
}

// Only the hidden width sample sizes the grid, not the page text or input.
const readoutClass =
  'page-readout grid grid-cols-1 items-center before:col-start-1 before:row-start-1'
const readoutCell = 'col-start-1 row-start-1 [contain:inline-size]'

type Panel = 'info' | 'overview' | 'settings' | null
type ReaderProps = { id: string; userId: string; role: Role; preferences: ReaderPreferences }

export default function Reader(props: ReaderProps) {
  const local = useLocalProgressMode(props.userId)
  return <ReaderSession key={`${props.userId}:${local}`} {...props} local={local} />
}

function ReaderSession({ id, userId, role, preferences, local }: ReaderProps & { local: boolean }) {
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
      role={role}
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
function useArchiveTarget<T>(
  opts: ArchiveLookup,
  near: boolean,
  inQueue: (queue: ArchiveLookup['queue'], id: string) => T | null,
  resolve: (opts: ArchiveLookup) => Promise<T | null>,
) {
  // undefined = unresolved (including failed prefetch); null = confirmed boundary.
  const [target, setTarget] = useState<T | null | undefined>(
    () => inQueue(opts.queue, opts.currentId) ?? undefined,
  )
  const pending = useRef<{
    controller: AbortController
    result: Promise<T | null>
  } | null>(null)
  const lookup = useCallback(() => {
    if (target !== undefined) return Promise.resolve(target)
    if (pending.current) return pending.current.result
    const controller = new AbortController()
    const result = resolve({ ...opts, signal: controller.signal })
      .then((found) => {
        controller.signal.throwIfAborted()
        setTarget(found)
        return found
      })
      .finally(() => {
        if (pending.current?.controller === controller) pending.current = null
      })
    pending.current = { controller, result }
    return result
  }, [opts, resolve, target])
  useEffect(() => {
    if (near && target === undefined) void lookup().catch(() => {})
    return () => {
      pending.current?.controller.abort()
      pending.current = null
    }
  }, [near, target, lookup])
  return [target, lookup] as const
}

export function Viewport({
  userId,
  role,
  local,
  initial,
  preferences,
  restart,
}: {
  userId: string
  role: Role
  local: boolean
  initial: Session
  preferences: ReaderPreferences
  restart: () => void
}) {
  const { t } = useI18n()
  const loc = useLocation()
  const exit = useReaderExit()
  const { back = '/' } = exit
  const [jump] = useState(() =>
    loc.state?.startAt === 'end'
      ? initial.a.page_count
      : requestedPage(loc.search, initial.a.page_count),
  )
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
    settingsButton = useRef<HTMLButtonElement>(null),
    infoButton = useRef<HTMLButtonElement>(null),
    [archiveError, setArchiveError] = useState<unknown>(),
    [metadata, setMetadata] = useState<MetadataDraft>({}),
    [scrubPage, setScrubPage] = useState<number | null>(null),
    [scrubbing, setScrubbing] = useState(false),
    [jumpInput, setJumpInput] = useState<string | null>(null),
    jumpField = useRef<HTMLInputElement>(null),
    [dialog, setDialog] = useState<Panel>(null),
    [pendingPanel, setPendingPanel] = useState<Panel>()
  const settingsOpen = dialog === 'settings'
  function showPanel(next: Panel) {
    setPendingPanel(undefined)
    if (dialog === 'info' && next === null) infoButton.current?.focus()
    setDialog(next)
  }
  function requestPanel(next: Panel) {
    if (dialog === 'info' && metadata.title !== undefined && metadata.title !== a.title)
      setPendingPanel(next)
    else showPanel(next)
  }
  const toggleInfo = () => requestPanel(dialog === 'info' ? null : 'info')
  const [syncError, setSyncError] = useState<unknown>(),
    [cloudPage, setCloudPage] = useState<number>(),
    currentPage = useRef(page),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(initial.prefsError)
  const readerRef = useRef<HTMLElement>(null)
  const headRef = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    const reader = readerRef.current!
    const head = headRef.current!
    const syncHeight = () =>
      reader.style.setProperty('--reader-head-height', `${head.getBoundingClientRect().height}px`)
    syncHeight()
    const observer = new ResizeObserver(syncHeight)
    observer.observe(head, { box: 'border-box' })
    return () => observer.disconnect()
  }, [])
  const display = useReaderDisplay({
    readerRef,
    locked: dialog !== null || jumpInput !== null || scrubbing,
    onError: setError,
  })
  const web = display.mode === 'web-fullscreen'
  const native = display.mode === 'native-fullscreen'
  const webLabel = t(web ? 'reader.exitWebFullscreen' : 'reader.webFullscreen')
  const nativeLabel = t(native ? 'reader.exitNativeFullscreen' : 'reader.nativeFullscreen')
  const double = mode === 'double',
    strip = useRef<StripHandle>(null)
  const mounted = useRef(true),
    nav = useNavigate()
  const id = a.id,
    rid = initial.open.revision_id,
    total = a.page_count,
    widthSample = double ? `${total}–${total} / ${total}` : `${total} / ${total}`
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
    const atEnd = loc.state?.startAt === 'end'
    if (jump === null || (!atEnd && !params.has('page'))) return
    if (jump !== initial.open.current_page) {
      writer.turn(jump)
    }
    params.delete('page')
    const state = atEnd ? { ...loc.state } : loc.state
    if (atEnd) delete state.startAt
    nav(
      { pathname: loc.pathname, search: params.toString(), hash: loc.hash },
      { replace: true, state },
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
    last = pages[pages.length - 1],
    pageRange = scrubPage ?? (first === last ? first : `${first}–${last}`)
  const [catalog] = useState(() => ({
    currentId: id,
    libraryId: a.library_id,
    back,
    queue: catalogQueue(loc.state?.queue),
    fetchArchives: api.archives,
    fetchCategoryArchives: api.listCategoryArchives,
  }))
  const [prevTarget, lookupPrev] = useArchiveTarget(
    catalog,
    Boolean(catalog.queue) && first <= 2,
    inQueuePrev,
    resolvePrevArchive,
  )
  const [nextTarget, lookupNext] = useArchiveTarget(
    catalog,
    last >= total - 1,
    inQueueNext,
    resolveNextArchive,
  )
  const [navigating, setNavigating] = useState(false),
    navigatingRef = useRef(false)
  async function goArchive(forward: boolean) {
    if (busy || navigatingRef.current) return
    navigatingRef.current = true
    setNavigating(true)
    try {
      const target = await (forward ? lookupNext() : lookupPrev())
      if (!mounted.current || !target) return
      if (forward && page < total) writer.turn(total)
      await writer.flush(true).catch(() => {})
      if (mounted.current) navigateArchive(nav, target, exit)
    } catch (e) {
      if (mounted.current && !(e instanceof DOMException && e.name === 'AbortError')) setError(e)
    } finally {
      navigatingRef.current = false
      if (mounted.current) setNavigating(false)
    }
  }
  const goNextArchive = () => goArchive(true)
  const goPrevArchive = () => goArchive(false)
  const prevTitle =
    first === 1 && prevTarget
      ? t('reader.prevArchiveTitle', { title: prevTarget.prev.title })
      : undefined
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
      else if (last === total && nextTarget !== null) void goNextArchive()
    } else if (first > 1) turn(spread(first - 1, total, double, offset)[0])
    else if (first === 1 && prevTarget !== null) void goPrevArchive()
  }
  useEffect(() => {
    if (!settingsOpen) return
    function outside(e: Event) {
      if (
        e.target instanceof Element &&
        e.target.closest('.reader-settings-panel,[aria-controls="reader-settings"]')
      )
        return
      // Keep the zones inert through pointerup and consume the dismissing click itself.
      if (e.type === 'click' && e.target instanceof Element && e.target.closest('.canvas')) {
        e.preventDefault()
        e.stopPropagation()
      }
      // Release the header's focus lock before unmounting a focused setting.
      const active = document.activeElement
      if (active instanceof HTMLElement && active.closest('.reader-settings-panel')) active.blur()
      setDialog(null)
    }
    document.addEventListener('click', outside, true)
    document.addEventListener('focusin', outside)
    return () => {
      document.removeEventListener('click', outside, true)
      document.removeEventListener('focusin', outside)
    }
  }, [settingsOpen])
  function closeJump() {
    // Removing a focused input may not deliver blur to the footer.
    jumpField.current?.blur()
    setJumpInput(null)
  }
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.defaultPrevented || e.isComposing) return
      // Native popovers and nested dialogs own their shortcuts and Escape.
      if (dialog === 'info' && readerRef.current?.querySelector(':modal, :popover-open')) return
      if (e.key === 'Tab' && !display.barsVisible && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault()
        display.revealForTab(e.shiftKey)
        return
      }
      if (e.key === 'Escape') {
        if (dialog === 'overview') return
        if (dialog === 'info') requestPanel(null)
        else if (jumpInput !== null) closeJump()
        else if (settingsOpen) {
          setDialog(null)
          settingsButton.current?.focus()
        } else if (web) display.exitWebFullscreen()
        else return
        e.preventDefault()
        return
      }
      if (settingsOpen || e.ctrlKey || e.metaKey || e.altKey) return
      const key = e.key.toLowerCase()
      if (
        e.target instanceof HTMLElement &&
        e.target.closest('input,textarea,select,[contenteditable=true]') &&
        !(key === 'f' && e.target.matches('input[type=range]'))
      )
        return
      if (key === 'o') {
        e.preventDefault()
        if (!e.repeat) requestPanel(dialog === 'overview' ? null : 'overview')
        return
      }
      if (dialog === 'overview') return
      if (key === 'i') {
        e.preventDefault()
        if (!e.repeat) toggleInfo()
        return
      }
      if (dialog === 'info') return
      switch (key) {
        case 'home':
          turn(1)
          break
        case 'end':
          turn(total)
          break
        case 'arrowleft':
        case 'a':
          move(navRtl)
          break
        case 'arrowright':
        case 'd':
          move(!navRtl)
          break
        case ' ':
          if (!e.shiftKey && e.target instanceof HTMLElement && e.target.closest('button,a')) return
          if (mode !== 'webtoon' || !strip.current?.scrollStep(e.shiftKey ? -1 : 1))
            move(!e.shiftKey)
          break
        case 'f':
          if (!e.shiftKey && !display.nativeSupported) return
          if (!e.repeat) {
            if (e.shiftKey) void display.toggleWebFullscreen()
            else void display.toggleNativeFullscreen()
          }
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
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
    if (!scrubbing) return
    setScrubbing(false)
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
    <main
      ref={readerRef}
      className="reader"
      data-display-mode={display.mode}
      data-bars-visible={display.barsVisible}
      onPointerDownCapture={display.onPointerDownCapture}
      onPointerMove={display.onPointerMove}
      onPointerLeave={display.onPointerLeave}
    >
      <header
        ref={headRef}
        className="reader-head"
        inert={!display.barsVisible}
        {...display.barHoverHandlers}
      >
        <ReturnLink />
        <div className="reader-title">
          <h1 title={a.title}>{a.title}</h1>
        </div>
        <button
          className="icon-btn"
          aria-label={webLabel}
          title={`${webLabel} (Shift+F)`}
          aria-keyshortcuts="Shift+F"
          aria-pressed={web}
          onClick={display.toggleWebFullscreen}
        >
          {web ? <ExitWebFullscreen /> : <WebFullscreen />}
        </button>
        {display.nativeSupported && (
          <button
            className="icon-btn"
            aria-label={nativeLabel}
            title={`${nativeLabel} (F)`}
            aria-keyshortcuts="F"
            aria-pressed={native}
            onClick={display.toggleNativeFullscreen}
          >
            {native ? <ExitNativeFullscreen /> : <NativeFullscreen />}
          </button>
        )}
        <button
          className="icon-btn"
          title={t('reader.overviewTitle')}
          aria-label={t('reader.overviewTitle')}
          onClick={() => requestPanel('overview')}
        >
          <Grid />
        </button>
        <button
          ref={infoButton}
          className="icon-btn"
          title={t('reader.infoTitle')}
          aria-label={t('reader.infoTitle')}
          aria-pressed={dialog === 'info'}
          onClick={toggleInfo}
        >
          <Info />
        </button>
        <button
          className="icon-btn"
          ref={settingsButton}
          aria-label={t('reader.settings')}
          title={t('reader.settings')}
          aria-controls="reader-settings"
          aria-expanded={settingsOpen}
          onClick={() => requestPanel(settingsOpen ? null : 'settings')}
        >
          <Settings />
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
      <div className="canvas" inert={dialog === 'info'}>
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
            manifest={a.pages}
            rtl={rtl}
            settingsOpen={settingsOpen}
            fit={fit}
            preset={preset}
            preload={settings.preload_pages}
            previous={!busy && !navigating && (first > 1 || prevTarget !== null)}
            next={!busy && !navigating && (last < total || nextTarget !== null)}
            move={move}
          />
        )}
      </div>
      <footer
        className="reader-foot"
        inert={!display.barsVisible || dialog === 'info'}
        {...display.barHoverHandlers}
      >
        {error ? <ErrorBox error={error} /> : null}
        {archiveError ? <ErrorBox error={archiveError} retry={() => changeArchive({})} /> : null}
        <div className="reader-nav" dir={navRtl ? 'rtl' : 'ltr'}>
          <button
            className="icon-btn"
            aria-label={t('reader.firstPage')}
            title={t('reader.firstPageTitle')}
            disabled={busy || navigating || first === 1}
            onClick={() => turn(1)}
          >
            {navRtl ? <ChevronsRight /> : <ChevronsLeft />}
          </button>
          <button
            className="icon-btn"
            data-work-step={prevTitle ? 'prev' : undefined}
            aria-label={prevTitle ?? t('common.previous')}
            title={prevTitle ?? t('common.previous')}
            disabled={busy || navigating || (first === 1 && prevTarget === null)}
            onClick={() => move(false)}
          >
            {prevTitle ? (
              <BookNext className={navRtl ? undefined : '-scale-x-100'} />
            ) : navRtl ? (
              <ChevronRight />
            ) : (
              <ChevronLeft />
            )}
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
              setScrubbing(true)
              e.currentTarget.setPointerCapture(e.pointerId)
            }}
            onChange={(e) => (scrubbing ? setScrubPage(+e.target.value) : turn(+e.target.value))}
            onPointerUp={commitScrub}
            onPointerCancel={commitScrub}
            onLostPointerCapture={commitScrub}
          />
          {jumpInput === null ? (
            <button
              className={readoutClass}
              data-width-sample={widthSample}
              dir="ltr"
              title={t('reader.jump')}
              onClick={() => setJumpInput(String(page))}
            >
              <span className={`${readoutCell} truncate`}>{`${pageRange} / ${total}`}</span>
            </button>
          ) : (
            <form
              className={`${readoutClass} page-jump-form border-x border-transparent`}
              data-width-sample={widthSample}
              style={{ width: 'auto', overflow: 'visible' }}
              dir="ltr"
              onSubmit={(e) => {
                e.preventDefault()
                const n = Number(jumpInput)
                if (/^\d+$/.test(jumpInput) && n >= 1 && n <= total) turn(n)
                closeJump()
              }}
            >
              <input
                ref={jumpField}
                className={`${readoutCell} text-center [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none`}
                style={{ paddingInline: '0.2rem' }}
                type="number"
                inputMode="numeric"
                aria-label={t('reader.jump')}
                autoFocus
                required
                min={1}
                max={total}
                value={jumpInput}
                onFocus={(e) => e.target.select()}
                onBlur={() => setJumpInput(null)}
                onChange={(e) => setJumpInput(e.target.value)}
              />
            </form>
          )}
          <button
            className="icon-btn"
            data-work-step={nextTitle ? 'next' : undefined}
            disabled={busy || navigating || (last === total && nextTarget === null)}
            title={nextTitle ?? t('common.next')}
            aria-label={nextTitle ?? t('common.next')}
            onClick={() => move(true)}
          >
            {nextTitle ? (
              <BookNext className={navRtl ? '-scale-x-100' : undefined} />
            ) : navRtl ? (
              <ChevronLeft />
            ) : (
              <ChevronRight />
            )}
          </button>
          <button
            className="icon-btn"
            aria-label={t('reader.lastPage')}
            title={t('reader.lastPageTitle')}
            disabled={busy || navigating || last === total}
            onClick={() => turn(total)}
          >
            {navRtl ? <ChevronsLeft /> : <ChevronsRight />}
          </button>
        </div>
        <a
          className="button icon-btn"
          href={media.download(a.id)}
          download
          title={t('drawer.download')}
          aria-label={t('drawer.download')}
        >
          <Download />
        </a>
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
          back={back}
          draft={metadata}
          setDraft={setMetadata}
          role={role}
          a={a}
          update={updateArchive}
          close={() => requestPanel(null)}
        />
      )}
      {pendingPanel !== undefined && (
        <Dialog title={t('drawer.discardChanges')} close={() => setPendingPanel(undefined)}>
          <div className="actions dialog-actions">
            <button className="ghost" autoFocus onClick={() => setPendingPanel(undefined)}>
              {t('common.cancel')}
            </button>
            <button onClick={() => showPanel(pendingPanel)}>{t('drawer.keepDraft')}</button>
            <button
              className="danger"
              onClick={() => {
                setMetadata({})
                showPanel(pendingPanel)
              }}
            >
              {t('personal.discardDraft')}
            </button>
          </div>
        </Dialog>
      )}
    </main>
  )
}
