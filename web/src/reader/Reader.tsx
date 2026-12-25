import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useMetadataEditor } from '../archive/useMetadataEditor'
import { displaySettings } from '../browser/display'
import { useCompletedReopen } from '../browser/preferences'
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
  Check,
  Copy,
  ChevronLeft,
  ChevronRight,
  ChevronsLeft,
  ChevronsLeftToLine,
  ChevronsRight,
  ChevronsRightToLine,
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
import {
  buildSpreadPlan,
  detectWidePages,
  nextSpreadAt,
  prevSpreadAt,
  spreadAt,
  type PageSize,
} from './pages'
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
  pendingDefaults?: ReaderSettings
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
  startAtEnd = false,
) {
  const item = 'prev' in target ? target.prev : target.next
  return nav('/read/' + encodeURIComponent(item.id), {
    replace: true,
    state: { ...exit, queue: target.queue, ...(startAtEnd && { startAt: 'end' }) },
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

async function copyText(text: string) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Insecure origins and blocked clipboard permissions may still allow legacy copy.
  }
  const active = document.activeElement
  const field = document.createElement('textarea')
  field.value = text
  field.readOnly = true
  field.style.cssText = 'position:fixed;inset:0;opacity:0;pointer-events:none'
  document.body.append(field)
  try {
    field.select()
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    field.remove()
    if (active instanceof HTMLElement) active.focus({ preventScroll: true })
  }
}

function CopyTitle({ title }: { title: string }) {
  const { t } = useI18n()
  const [copied, setCopied] = useState(false)
  const timer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  const label = t(copied ? 'reader.titleCopied' : 'reader.copyTitle')
  return (
    <>
      <button
        type="button"
        className="icon-btn ghost"
        aria-label={label}
        title={label}
        onClick={async (e) => {
          const button = e.currentTarget
          if (!(await copyText(title)) || !button.isConnected) return
          setCopied(true)
          window.clearTimeout(timer.current)
          timer.current = window.setTimeout(() => setCopied(false), 1500)
        }}
      >
        {copied ? <Check /> : <Copy />}
      </button>
      <span className="sr-only" role="status">
        {copied && label}
      </span>
    </>
  )
}

function FinishedDialog({ close, restart }: { close: () => void; restart: () => void }) {
  const { t } = useI18n()
  const { setCompletedReopen } = useCompletedReopen()
  const remember = useRef<HTMLInputElement>(null)
  function decide(yes: boolean) {
    if (remember.current?.checked) setCompletedReopen(yes ? 'restart' : 'stay')
    close()
    if (yes) restart()
  }
  return (
    <Dialog title={t('reader.finished')} close={close}>
      <div className="stack">
        <p>{t('reader.restartQuestion')}</p>
        <div>
          <label className="check">
            <input type="checkbox" ref={remember} />
            {t('reader.dontAskAgain')}
          </label>
          <small>{t('reader.reopenHint')}</small>
        </div>
        <div className="actions dialog-actions">
          <button className="ghost" onClick={() => decide(false)}>
            {t('common.no')}
          </button>
          <button className="primary" onClick={() => decide(true)}>
            {t('common.yes')}
          </button>
        </div>
      </div>
    </Dialog>
  )
}

type Panel = 'info' | 'overview' | 'settings' | 'finished' | null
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
      // The journal is newer than a concurrent GET, even if the PUT finishes
      // before /open. Never gate the reader on that background write.
      const pendingDefaults = preferences.pending
      const [cloud, a, archivePrefs, prefs] = await Promise.all([
        local ? null : api.open(id),
        api.detail(id),
        api.getArchiveReaderSettings(id).catch(() => ({ settings: {}, row_version: 0 })),
        api.getPreferences().catch(capturePrefsError),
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
      if (live) setSession({ open, a, prefs, pendingDefaults, prefsError, archivePrefs })
    }
    load().catch((e) => {
      if (live) setError(e)
    })
    return () => {
      live = false
    }
  }, [id, userId, local, epoch, preferences])
  const restart = useCallback(() => {
    // Don't remount a restarting viewport with the superseded revision.
    setSession(undefined)
    reload((n) => n + 1)
  }, [])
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
  prefetch: boolean,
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
    if (prefetch && target === undefined) void lookup().catch(() => {})
    return () => {
      pending.current?.controller.abort()
      pending.current = null
    }
  }, [prefetch, target, lookup])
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
    [status, setStatus] = useState(initial.open.read_status)
  const client = useQueryClient()
  function updateArchive(next: ArchiveDetail) {
    setArchive(next)
    client.setQueryData(['archive', next.id], next)
  }
  const metadata = useMetadataEditor(a, updateArchive, false)
  const [defaults, setDefaults] = useState(
    () =>
      preferences.pending ??
      initial.pendingDefaults ??
      readerSettings(initial.prefs?.reader_settings),
  )
  const [deviceDefaults, setDeviceDefaults] = useState(() => readDeviceReaderSettings())
  const [overrides, setOverrides] = useState(initial.archivePrefs.settings ?? {})
  const [archivePrefs] = useState(() => new ArchivePreferences(a.id, initial.archivePrefs))
  const baseSettings = { ...defaults, ...validOverrides(deviceDefaults) }
  const settings = { ...baseSettings, ...validOverrides(overrides) }
  const saveVersion = useRef(0)
  const { mode, fit, preset, cover_offset: offset } = settings
  const double = mode === 'double',
    total = a.page_count
  const id = a.id,
    rid = initial.open.revision_id
  // Scope natural dimensions to the same source as PagedStage's image cache.
  // A desktop rendition can have a different orientation from its original.
  const source = JSON.stringify([id, rid, preset])
  const [sizes, setSizes] = useState(() => ({ source, map: new Map<number, PageSize>() }))
  if (sizes.source !== source) setSizes({ source, map: new Map() })
  const measure = useCallback(
    (n: number, width: number, height: number) => {
      if (width <= 0 || height <= 0) return
      setSizes((current) => {
        if (current.source !== source) return current
        const previous = current.map.get(n) ?? a.pages[n - 1]
        if (previous?.width === width && previous.height === height) return current
        return { source, map: new Map(current.map).set(n, { width, height }) }
      })
    },
    [source, a.pages],
  )
  const wide = useMemo(
    () => (double ? detectWidePages(total, a.pages, sizes.map) : undefined),
    [double, total, a.pages, sizes.map],
  )
  const plan = useMemo(
    () => buildSpreadPlan(total, double, offset, wide),
    [total, double, offset, wide],
  )
  const { completedReopen, pending, rowVersion } = useCompletedReopen()
  const savedPage = initial.open.current_page || 1
  const [reopen] = useState(() => {
    const finishedAtEnd =
      jump === null &&
      total > 1 &&
      savedPage > 1 &&
      initial.open.read_status !== 'unread' &&
      nextSpreadAt(plan, savedPage) === null
    if (!finishedAtEnd) return null
    // A direct link can resolve before the browser preferences finish hydrating.
    // A pending choice may have been acknowledged while /open was in flight.
    const prefs = initial.prefs
    const browser = prefs?.ui_settings?.browser
    return browser && !pending && prefs.row_version >= rowVersion
      ? displaySettings(browser).completedReopen
      : completedReopen
  })
  const [page, setPage] = useState(reopen === 'restart' ? 1 : (jump ?? savedPage))
  const rtl = settings.direction === 'rtl'
  const navRtl = mode !== 'webtoon' && rtl
  const [saveState, setSaveState] = useState<'idle' | 'saving' | 'saved' | 'deviceSaved'>('idle'),
    settingsButton = useRef<HTMLButtonElement>(null),
    infoButton = useRef<HTMLButtonElement>(null),
    [archiveError, setArchiveError] = useState<unknown>(),
    [scrubPage, setScrubPage] = useState<number | null>(null),
    [scrubbing, setScrubbing] = useState(false),
    [jumpInput, setJumpInput] = useState<string | null>(null),
    jumpField = useRef<HTMLInputElement>(null),
    [dialog, setDialog] = useState<Panel>(reopen === 'ask' ? 'finished' : null),
    [pendingPanel, setPendingPanel] = useState<Panel>()
  const settingsOpen = dialog === 'settings'
  function showPanel(next: Panel) {
    setPendingPanel(undefined)
    if (dialog === 'info' && next === null) infoButton.current?.focus()
    setDialog(next)
  }
  function requestPanel(next: Panel) {
    if (dialog === 'info' && metadata.dirty) {
      if (metadata.autoSave && metadata.title.trim() && !metadata.error) metadata.flush()
      else if (!metadata.busy) {
        setPendingPanel(next)
        return
      }
    }
    showPanel(next)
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
  const strip = useRef<StripHandle>(null)
  const mounted = useRef(true),
    nav = useNavigate()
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
    if (!initial.pendingDefaults) return
    void preferences.flush().catch((e) => {
      if (mounted.current) setError(e)
    })
  }, [preferences, initial.pendingDefaults])
  useEffect(() => {
    if (reopen === 'restart') writer.turn(1)
  }, [reopen, writer])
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
  const pages = spreadAt(plan, page),
    nextPage = nextSpreadAt(plan, page),
    prevPage = prevSpreadAt(plan, page),
    first = pages[0],
    last = pages[pages.length - 1],
    pageRange = scrubPage ?? (first === last ? first : `${first}–${last}`)
  const [catalog] = useState(() => ({
    currentId: id,
    libraryId: a.library_id,
    back,
    queue: catalogQueue(loc.state?.queue),
    settings: displaySettings(initial.prefs?.ui_settings?.browser),
    fetchArchives: api.archives,
    fetchCategoryArchives: api.listCategoryArchives,
  }))
  const [prevTarget, lookupPrev] = useArchiveTarget(
    catalog,
    Boolean(catalog.queue),
    inQueuePrev,
    resolvePrevArchive,
  )
  const [nextTarget, lookupNext] = useArchiveTarget(
    catalog,
    Boolean(catalog.queue) || mode === 'webtoon',
    inQueueNext,
    resolveNextArchive,
  )
  const [navigating, setNavigating] = useState(false),
    navigatingRef = useRef(false)
  async function goArchive(forward: boolean, pageTurn = false) {
    if (navigatingRef.current) return
    navigatingRef.current = true
    setNavigating(true)
    try {
      const target = await (forward ? lookupNext() : lookupPrev())
      if (!mounted.current || !target) return
      // Start the keepalive write before opening the next work, but never hold
      // the navigation lock while a restart PUT (or its conflict GET) is pending.
      if (pageTurn) {
        if (forward && page < total) writer.turn(total)
        void writer.flush(true).catch(() => {})
      }
      navigateArchive(nav, target, exit, pageTurn && !forward)
    } catch (e) {
      if (mounted.current && !(e instanceof DOMException && e.name === 'AbortError')) setError(e)
    } finally {
      navigatingRef.current = false
      if (mounted.current) setNavigating(false)
    }
  }
  const prevTitle = prevTarget
    ? t('reader.prevArchiveTitle', { title: prevTarget.prev.title })
    : t('reader.prevArchive')
  const nextTitle = nextTarget
    ? t('reader.nextArchiveTitle', { title: nextTarget.next.title })
    : t('reader.nextArchive')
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
    if (busy || navigatingRef.current) return
    const target = forward ? nextPage : prevPage
    if (target !== null) turn(target)
    else if ((forward ? nextTarget : prevTarget) !== null) void goArchive(forward, true)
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
      if (dialog === 'finished' || e.defaultPrevented || e.isComposing) return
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
    // Release pointer focus so arrow keys and shortcuts keep controlling spreads.
    e.currentTarget.blur()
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
          <CopyTitle key={a.title} title={a.title} />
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
                ? { title: nextTarget.next.title, open: () => goArchive(true), busy: navigating }
                : nextTarget === null
                  ? 'none'
                  : 'loading'
            }
            fit={fit}
            onPage={(n) => turn(n, false)}
          />
        ) : (
          <PagedStage
            key={source}
            id={id}
            rid={rid}
            pages={pages}
            total={total}
            manifest={a.pages}
            onMeasure={double ? measure : undefined}
            rtl={rtl}
            settingsOpen={settingsOpen}
            fit={fit}
            preset={preset}
            preload={settings.preload_pages}
            previous={!busy && !navigating && (prevPage !== null || prevTarget !== null)}
            next={!busy && !navigating && (nextPage !== null || nextTarget !== null)}
            move={move}
          />
        )}
      </div>
      <footer
        className="reader-foot"
        dir="ltr"
        inert={!display.barsVisible || dialog === 'info'}
        {...display.barHoverHandlers}
      >
        {error ? <ErrorBox error={error} /> : null}
        {archiveError ? <ErrorBox error={archiveError} retry={() => changeArchive({})} /> : null}
        <div className="reader-nav" dir={navRtl ? 'rtl' : 'ltr'}>
          <button
            className="icon-btn"
            aria-label={prevTitle}
            title={prevTitle}
            disabled={navigating || prevTarget === null}
            onClick={() => goArchive(false)}
          >
            {navRtl ? <ChevronsRightToLine /> : <ChevronsLeftToLine />}
          </button>
          <button
            className="icon-btn"
            aria-label={t('reader.firstPage')}
            title={t('reader.firstPageTitle')}
            disabled={busy || navigating || prevPage === null}
            onClick={() => turn(1)}
          >
            {navRtl ? <ChevronsRight /> : <ChevronsLeft />}
          </button>
          <button
            className="icon-btn"
            aria-label={t('common.previous')}
            title={t('common.previous')}
            disabled={busy || navigating || prevPage === null}
            onClick={() => move(false)}
          >
            {navRtl ? <ChevronRight /> : <ChevronLeft />}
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
            onKeyDown={(e) => {
              if (!double || busy || scrubbing || e.ctrlKey || e.metaKey || e.altKey) return
              let forward: boolean | null = null
              if (e.key === 'ArrowLeft') forward = navRtl
              else if (e.key === 'ArrowRight') forward = !navRtl
              else if (e.key === 'ArrowUp') forward = true
              else if (e.key === 'ArrowDown') forward = false
              if (forward === null) return
              e.preventDefault()
              const target = forward ? nextPage : prevPage
              if (target !== null) turn(target)
            }}
            onPointerUp={commitScrub}
            onPointerCancel={commitScrub}
            onLostPointerCapture={commitScrub}
          />
          {jumpInput === null ? (
            <button
              className="page-readout"
              dir="ltr"
              title={t('reader.jump')}
              onClick={() => setJumpInput(String(page))}
            >
              <span className="truncate">{`${pageRange} / ${total}`}</span>
            </button>
          ) : (
            <form
              className="page-readout page-jump-form"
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
            aria-label={t('common.next')}
            title={t('common.next')}
            disabled={busy || navigating || nextPage === null}
            onClick={() => move(true)}
          >
            {navRtl ? <ChevronLeft /> : <ChevronRight />}
          </button>
          <button
            className="icon-btn"
            aria-label={t('reader.lastPage')}
            title={t('reader.lastPageTitle')}
            disabled={busy || navigating || nextPage === null}
            onClick={() => turn(total)}
          >
            {navRtl ? <ChevronsLeft /> : <ChevronsRight />}
          </button>
          <button
            className="icon-btn"
            aria-label={nextTitle}
            title={nextTitle}
            disabled={navigating || nextTarget === null}
            onClick={() => goArchive(true)}
          >
            {navRtl ? <ChevronsLeftToLine /> : <ChevronsRightToLine />}
          </button>
        </div>
        <a
          className="button icon-btn reader-download"
          href={media.download(a.id)}
          download
          title={t('gallery.download')}
          aria-label={t('gallery.download')}
        >
          <Download />
        </a>
        <div role="status" className="sync">
          {mode !== 'webtoon' && nextPage === null && nextTarget === null && (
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
      {dialog === 'finished' && (
        <FinishedDialog close={() => setDialog(null)} restart={() => turn(1)} />
      )}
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
          userId={userId}
          back={back}
          editor={metadata}
          role={role}
          a={a}
          update={updateArchive}
          close={() => requestPanel(null)}
        />
      )}
      {pendingPanel !== undefined && (
        <Dialog title={t('drawer.confirmDiscard')} close={() => setPendingPanel(undefined)}>
          <div className="actions dialog-actions">
            <button className="ghost" autoFocus onClick={() => setPendingPanel(undefined)}>
              {t('common.cancel')}
            </button>
            <button onClick={() => showPanel(pendingPanel)}>{t('drawer.keepDraft')}</button>
            <button
              className="danger"
              onClick={() => {
                metadata.discard()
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
