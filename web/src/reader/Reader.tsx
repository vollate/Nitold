import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { api, media } from '../api/client'
import type { ArchiveDetail, Open, Preferences } from '../api/types'
import { formatApiError, useI18n, type MessageKey } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { lookahead, spread } from './pages'
import { catalogQueue, inQueueNext, resolveNextArchive, type NextTarget } from './nextArchive'
import { ProgressWriter } from './sync'
import { readerSettings, type ReaderPreferences, type ReaderSettings } from './preferences'
import Drawer from './Drawer'
import OverviewDialog from '../overview/OverviewDialog'
import { catalogBack, requestedPage, returnTarget } from '../overview/pages'

import Webtoon, { type StripHandle } from './Webtoon'
type Session = { a: ArchiveDetail; open: Open; prefs?: Preferences; prefsError?: unknown }
const saveLabels = {
  idle: 'reader.saveDefaults',
  saving: 'reader.saving',
  saved: 'reader.saved',
  error: 'common.retry',
} as const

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

export default function Reader({
  id,
  preferences,
}: {
  id: string
  preferences: ReaderPreferences
}) {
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
      const [open, a, prefs] = await Promise.all([
        api.open(id),
        api.detail(id),
        // Flush pending saves before reading the cloud snapshot, not before opening the work.
        preferences
          .flush()
          .catch(capturePrefsError)
          .then(() => api.getPreferences())
          .catch(capturePrefsError),
      ])
      if (a.active_revision_id !== open.revision_id) {
        if (live) setError('reader.revisionChanged')
        return
      }
      if (live) setSession({ open, a, prefs, prefsError })
    }
    load().catch((e) => {
      if (live) setError(e)
    })
    return () => {
      live = false
    }
  }, [id, epoch, preferences])
  const restart = useCallback(() => reload((n) => n + 1), [])
  return session && !error ? (
    <Viewport key={epoch} initial={session} preferences={preferences} restart={restart} />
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
  initial,
  preferences,
  restart,
}: {
  initial: Session
  preferences: ReaderPreferences
  restart: () => void
}) {
  const { t } = useI18n()
  const loc = useLocation()
  const { from, back, options } = useReaderExit()
  const [jump] = useState(() => requestedPage(loc.search, initial.a.page_count))
  const [a, setArchive] = useState(initial.a),
    [page, setPage] = useState(jump ?? (initial.open.current_page || 1)),
    [status, setStatus] = useState(initial.open.read_status)
  const [settings, setSettings] = useState(
    () => preferences.pending ?? readerSettings(initial.prefs?.reader_settings),
  )
  const latest = useRef(settings)
  const { mode, fit, preset, cover_offset: offset } = settings
  const rtl = settings.direction === 'rtl'
  const [saveState, setSaveState] = useState<keyof typeof saveLabels>(
      preferences.pending ? 'error' : 'idle',
    ),
    [dialog, setDialog] = useState<'info' | 'overview' | null>(null),
    [chromeHidden, setChromeHidden] = useState(false)
  const [sync, setSync] = useState<
      Extract<MessageKey, `reader.sync.${string}`> | { error: unknown }
    >('reader.sync.restored'),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(initial.prefsError),
    [broken, setBroken] = useState(''),
    [retry, setRetry] = useState(0)
  const double = mode === 'double',
    strip = useRef<StripHandle>(null)
  const mounted = useRef(true),
    stage = useRef<HTMLDivElement>(null),
    nav = useNavigate()
  const id = a.id,
    rid = initial.open.revision_id,
    total = a.page_count
  const [writer] = useState(
    () =>
      new ProgressWriter(
        initial.open,
        (data, keep) => api.progress(id, data, keep),
        () => api.open(id),
        (p, adopt) => {
          if (!mounted.current) return
          if (p.revision_id !== rid) {
            restart()
            return
          }
          if (adopt) {
            setPage(p.current_page || 1)
            strip.current?.jump(p.current_page || 1)
          }
          setStatus(p.read_status)
          setSync(adopt ? 'reader.sync.adopted' : 'reader.sync.done')
        },
        (e) => {
          if (mounted.current) {
            setSync({ error: e })
          }
        },
      ),
  )
  useEffect(() => {
    const params = new URLSearchParams(loc.search)
    if (jump === null || !params.has('page')) return
    if (jump !== initial.open.current_page) {
      setSync('reader.sync.waiting')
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
  const pages = spread(page, total, double, offset),
    first = pages[0],
    last = pages[pages.length - 1]
  const [initialQueue] = useState(() => catalogQueue(loc.state?.queue))
  // undefined = not resolved; null = confirmed end of list.
  const [nextTarget, setNextTarget] = useState<NextTarget | null | undefined>(
    () => inQueueNext(initialQueue, id) ?? undefined,
  )
  const [endNotice, setEndNotice] = useState(false)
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
  useEffect(() => {
    if (last !== total) setEndNotice(false)
  }, [last, total])
  async function goNextArchive() {
    if (busy || navigatingRef.current) return
    navigatingRef.current = true
    setNavigating(true)
    try {
      const target = nextTarget === undefined ? await lookup() : nextTarget
      if (!mounted.current) return
      if (!target) {
        setEndNotice(true)
        return
      }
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
  useEffect(() => {
    if (mode === 'webtoon') return
    stage.current?.scrollTo(0, 0)
    const imgs = lookahead(first, last, total).map((n) => {
      const img = new Image()
      img.decoding = 'async'
      img.src = media.page(id, rid, n, preset)
      return img
    })
    return () => {
      imgs.forEach((img) => img.removeAttribute('src'))
    }
  }, [first, last, total, id, rid, preset, mode])
  function turn(n: number, scroll = true) {
    if (busy || navigatingRef.current || n < 1 || n > total) return
    if (scroll) strip.current?.jump(n)
    if (page === n) return
    setPage(n)
    setSync('reader.sync.waiting')
    writer.turn(n)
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
    function key(e: KeyboardEvent) {
      if (
        e.ctrlKey ||
        e.metaKey ||
        e.altKey ||
        (e.target instanceof HTMLElement &&
          e.target.closest('input,textarea,select,[contenteditable=true]'))
      )
        return
      if (dialog === 'info') {
        if (e.key.toLowerCase() === 'i') {
          e.preventDefault()
          setDialog(null)
        }
        return
      }
      if (e.key.toLowerCase() === 'o') {
        e.preventDefault()
        if (!e.repeat) setDialog((open) => (open === 'overview' ? null : 'overview'))
        return
      }
      if (dialog === 'overview') return
      switch (e.key.toLowerCase()) {
        case 'arrowleft':
        case 'a':
          move(rtl)
          break
        case 'arrowright':
        case 'd':
          move(!rtl)
          break
        case ' ':
          if (e.target instanceof HTMLElement && e.target.closest('button,a')) return
          move(true)
          break
        case 'f':
          void fullscreen()
          break
        case 'i':
          setDialog('info')
          break
        case 'escape':
          if (chromeHidden) setChromeHidden(false)
          else nav(from ?? back, options)
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  })
  async function saveDefaults(change: Partial<ReaderSettings> = {}) {
    const next = { ...latest.current, ...change }
    latest.current = next
    setSettings(next)
    setSaveState('saving')
    setError(null)
    try {
      await preferences.save(next)
      if (mounted.current && latest.current === next) setSaveState('saved')
    } catch (e) {
      if (mounted.current && latest.current === next) {
        setError(e)
        setSaveState('error')
      }
    }
  }
  async function mark() {
    setBusy(true)
    setError(null)
    try {
      await writer.flush()
      const r = await api.status(id, status === 'read' ? 'unread' : 'read')
      setStatus(r.read_status)
      setSync('reader.sync.statusSaved')
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="reader" data-immersive={chromeHidden}>
      <header className="reader-head">
        <ReturnLink />
        <div className="reader-title">
          <h1>{a.title}</h1>
        </div>
        <button title={t('reader.fullscreenTitle')} onClick={fullscreen}>
          {t('reader.fullscreen')}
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
      </header>
      <div className="reader-options">
        <select
          aria-label={t('reader.mode')}
          value={mode}
          onChange={(e) => void saveDefaults({ mode: e.target.value as typeof mode })}
        >
          <option value="single">{t('reader.mode.single')}</option>
          <option value="double">{t('reader.mode.double')}</option>
          <option value="webtoon">{t('reader.mode.webtoon')}</option>
        </select>
        {double && (
          <button
            aria-pressed={offset}
            onClick={() => void saveDefaults({ cover_offset: !offset })}
          >
            {t('reader.coverAlone')}
          </button>
        )}
        <button onClick={() => void saveDefaults({ direction: rtl ? 'ltr' : 'rtl' })}>
          {t(rtl ? 'reader.rtl' : 'reader.ltr')}
        </button>
        <select
          aria-label={t('reader.fit')}
          value={fit}
          onChange={(e) => void saveDefaults({ fit: e.target.value as typeof fit })}
        >
          <option value="height">{t('reader.fit.height')}</option>
          <option value="width">{t('reader.fit.width')}</option>
          <option value="original">{t('reader.fit.original')}</option>
        </select>
        <select
          aria-label={t('reader.preset')}
          value={preset}
          onChange={(e) => void saveDefaults({ preset: e.target.value as typeof preset })}
        >
          <option value="original">{t('reader.preset.original')}</option>
          <option value="desktop">{t('reader.preset.desktop')}</option>
        </select>
        <button
          className="reader-save"
          disabled={saveState === 'saving'}
          onClick={() => void saveDefaults()}
        >
          {t(saveLabels[saveState])}
        </button>
        <button disabled={busy} onClick={mark}>
          {t(status === 'read' ? 'reader.markUnread' : 'reader.markRead')}
        </button>
      </div>
      <div
        className="canvas"
        onClick={(e) => {
          if (
            e.target instanceof Element &&
            !e.target.closest('button,a,input,select,textarea,[role="button"]')
          )
            setChromeHidden((hidden) => !hidden)
        }}
        onPointerMove={(e) => {
          // Reveal controls at either edge without cancelling a second click in the center.
          if (
            chromeHidden &&
            e.pointerType === 'mouse' &&
            (e.movementX || e.movementY) &&
            (e.clientY < 64 || e.clientY > innerHeight - 64)
          )
            setChromeHidden(false)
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
            handle={strip}
            initialPage={page}
            back={back}
            nextArchive={
              nextTarget
                ? { title: nextTarget.next.title, open: goNextArchive, busy: busy || navigating }
                : undefined
            }
            fit={fit}
            onPage={(n) => turn(n, false)}
          />
        ) : (
          <>
            <div ref={stage} className={'stage fit-' + fit}>
              <div className="sheets" style={{ flexDirection: rtl ? 'row-reverse' : 'row' }}>
                {pages.map((n) => {
                  const url = media.page(id, rid, n, preset)
                  return (
                    <img
                      key={url + ':' + retry}
                      alt={t('reader.page', { page: n })}
                      decoding="async"
                      src={url}
                      style={{ '--share': 100 / pages.length + '%' } as React.CSSProperties}
                      onError={() => setBroken(url)}
                    />
                  )
                })}
              </div>
            </div>
            <button
              className="zone left"
              aria-label={t(rtl ? 'common.next' : 'common.previous')}
              onClick={() => move(rtl)}
            ></button>
            <button
              className="zone right"
              aria-label={t(rtl ? 'common.previous' : 'common.next')}
              onClick={() => move(!rtl)}
            ></button>
            {pages.some((n) => media.page(id, rid, n, preset) === broken) && (
              <div className="image-error">
                {t('reader.imageError')}{' '}
                <button
                  onClick={() => {
                    setBroken('')
                    setRetry((n) => n + 1)
                  }}
                >
                  {t('common.retry')}
                </button>
              </div>
            )}
          </>
        )}
      </div>
      {error ? <ErrorBox error={error} /> : null}
      <footer className="reader-foot">
        <div className="reader-nav">
          <button disabled={busy || first === 1} onClick={() => move(false)}>
            {t('common.previous')}
          </button>
          <input
            type="range"
            aria-label={t('reader.jump')}
            min={1}
            max={total}
            value={page}
            disabled={busy}
            onChange={(e) => turn(+e.target.value)}
          />
          <b>
            {first}
            {last !== first ? '–' + last : ''} / {total}
          </b>
          <button
            disabled={busy || navigating || (last === total && nextTarget === null)}
            title={nextTitle}
            aria-label={nextTitle}
            onClick={() => move(true)}
          >
            {nextTitle ? t('reader.nextArchive') + ' →' : t('common.next')}
          </button>
        </div>
        <div role="status" className="sync">
          {last === total && endNotice && <span>{t('reader.endOfList')} · </span>}
          {typeof sync === 'string' ? t(sync) : formatApiError(sync.error, t)}{' '}
          {typeof sync !== 'string' && (
            <button onClick={() => void writer.flush().catch(() => {})}>
              {t('reader.sync.retry')}
            </button>
          )}
        </div>
      </footer>
      {dialog === 'overview' && (
        <OverviewDialog
          a={a}
          update={setArchive}
          page={page}
          turn={turn}
          close={() => setDialog(null)}
        />
      )}
      {dialog === 'info' && (
        <Drawer
          page={page}
          jump={turn}
          a={a}
          update={setArchive}
          openOverview={() => setDialog('overview')}
          close={() => setDialog(null)}
        />
      )}
    </main>
  )
}
