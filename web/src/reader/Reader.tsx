import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { api, ApiError, media } from '../api/client'
import type { ArchiveDetail, Open, Preferences } from '../api/types'
import { formatApiError, useI18n, type MessageKey } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { lookahead, spread } from './pages'
import { ProgressWriter } from './sync'
import Drawer from './Drawer'

import Webtoon, { type StripHandle } from './Webtoon'
type Session = { a: ArchiveDetail; open: Open; prefs?: Preferences; prefsError?: unknown }
export default function Reader({ id }: { id: string }) {
  const { t } = useI18n()
  const [session, setSession] = useState<Session>(),
    [error, setError] = useState<unknown>(),
    [epoch, reload] = useState(0)
  useEffect(() => {
    let live = true
    setSession(undefined)
    setError(null)
    async function load() {
      const open = await api.open(id)
      if (!live) return
      const a = await api.detail(id)
      if (a.active_revision_id !== open.revision_id) {
        if (live) setError('reader.revisionChanged')
        return
      }
      let prefs: Preferences | undefined, prefsError: unknown
      // The favorite flag is part of every M2 archive summary, but absent in M1.
      if (typeof a.is_favorite === 'boolean') {
        try {
          prefs = await api.getPreferences()
        } catch (e) {
          prefsError = e
        }
      }
      if (live) setSession({ open, a, prefs, prefsError })
    }
    load().catch((e) => {
      if (live) setError(e)
    })
    return () => {
      live = false
    }
  }, [id, epoch])
  const restart = useCallback(() => reload((n) => n + 1), [])
  if (error)
    return (
      <main className="shell">
        <Link to="/">← {t('reader.library')}</Link>
        <ErrorBox error={error} retry={restart} />
      </main>
    )
  return session ? (
    <Viewport key={epoch} initial={session} restart={restart} />
  ) : (
    <Loading>{t('reader.restoring')}</Loading>
  )
}
function Viewport({ initial, restart }: { initial: Session; restart: () => void }) {
  const { t } = useI18n()
  const [a, setArchive] = useState(initial.a),
    [page, setPage] = useState(initial.open.current_page || 1),
    [status, setStatus] = useState(initial.open.read_status)
  const defaults = initial.prefs?.reader_settings ?? {}
  const [saving, setSaving] = useState(false),
    [saved, setSaved] = useState(false)
  const [mode, setMode] = useState(
      defaults.mode === 'double' || defaults.mode === 'webtoon' ? defaults.mode : 'single',
    ),
    [offset, setOffset] = useState(true),
    [rtl, setRTL] = useState(defaults.direction !== 'ltr'),
    [fit, setFit] = useState<'height' | 'width' | 'original'>(
      defaults.fit === 'width' || defaults.fit === 'original' ? defaults.fit : 'height',
    ),
    [preset, setPreset] = useState<'original' | 'desktop'>(
      defaults.preset === 'desktop' ? 'desktop' : 'original',
    ),
    [info, setInfo] = useState(false)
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
    loc = useLocation(),
    nav = useNavigate()
  const back =
    typeof loc.state?.back === 'string' && loc.state.back.startsWith('/?') ? loc.state.back : '/'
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
    if (busy || n < 1 || n > total) return
    if (scroll) strip.current?.jump(n)
    if (page === n) return
    setPage(n)
    setSync('reader.sync.waiting')
    writer.turn(n)
  }
  function move(forward: boolean) {
    if (forward) {
      if (last < total) turn(last + 1)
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
      if (info) {
        if (e.key.toLowerCase() === 'i') {
          e.preventDefault()
          setInfo(false)
        }
        return
      }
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
          setInfo(true)
          break
        case 'escape':
          nav(back, { replace: true })
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  })
  async function saveDefaults() {
    setSaving(true)
    setError(null)
    setSaved(false)
    try {
      // Read the latest UI settings: the drawer may have changed the cloud locale.
      for (let attempt = 0; ; attempt++) {
        const base = await api.getPreferences()
        try {
          await api.savePreferences({
            ui_settings: base.ui_settings,
            row_version: base.row_version,
            reader_settings: {
              ...base.reader_settings,
              mode,
              direction: rtl ? 'rtl' : 'ltr',
              fit,
              preset,
            },
          })
          break
        } catch (e) {
          if (attempt !== 0 || !(e instanceof ApiError && e.status === 409)) throw e
        }
      }
      setSaved(true)
    } catch (e) {
      setError(e)
    } finally {
      setSaving(false)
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
    <main className="reader">
      <header className="reader-head">
        <Link to={back} replace className="button">
          ← {t('reader.library')}
        </Link>
        <div className="reader-title">
          <div className="eyebrow">{t('reader.kicker')}</div>
          <h1>{a.title}</h1>
        </div>
        <button title={t('reader.fullscreenTitle')} onClick={fullscreen}>
          {t('reader.fullscreen')}
        </button>
        <button title={t('reader.infoTitle')} onClick={() => setInfo(true)}>
          {t('reader.info')}
        </button>
      </header>
      <div className="reader-options">
        <select
          disabled={saving}
          aria-label={t('reader.mode')}
          value={mode}
          onChange={(e) => {
            setMode(e.target.value)
            setSaved(false)
          }}
        >
          <option value="single">{t('reader.mode.single')}</option>
          <option value="double">{t('reader.mode.double')}</option>
          <option value="webtoon">{t('reader.mode.webtoon')}</option>
        </select>
        {double && (
          <button aria-pressed={offset} onClick={() => setOffset(!offset)}>
            {t('reader.coverAlone')}
          </button>
        )}
        <button
          disabled={saving}
          onClick={() => {
            setRTL(!rtl)
            setSaved(false)
          }}
        >
          {t(rtl ? 'reader.rtl' : 'reader.ltr')}
        </button>
        <select
          disabled={saving}
          aria-label={t('reader.fit')}
          value={fit}
          onChange={(e) => {
            setFit(e.target.value as typeof fit)
            setSaved(false)
          }}
        >
          <option value="height">{t('reader.fit.height')}</option>
          <option value="width">{t('reader.fit.width')}</option>
          <option value="original">{t('reader.fit.original')}</option>
        </select>
        <select
          disabled={saving}
          aria-label={t('reader.preset')}
          value={preset}
          onChange={(e) => {
            setPreset(e.target.value as typeof preset)
            setSaved(false)
          }}
        >
          <option value="original">{t('reader.preset.original')}</option>
          <option value="desktop">{t('reader.preset.desktop')}</option>
        </select>
        <button disabled={saving} onClick={saveDefaults}>
          {t(saving ? 'reader.saving' : saved ? 'reader.saved' : 'reader.saveDefaults')}
        </button>
        <button disabled={busy} onClick={mark}>
          {t(status === 'read' ? 'reader.markUnread' : 'reader.markRead')}
        </button>
      </div>
      <div className="canvas">
        {mode === 'webtoon' ? (
          <Webtoon
            archive={a}
            preset={preset}
            handle={strip}
            initialPage={page}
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
          <button disabled={busy || last === total} onClick={() => move(true)}>
            {t('common.next')}
          </button>
        </div>
        <div role="status" className="sync">
          {typeof sync === 'string' ? t(sync) : formatApiError(sync.error, t)}{' '}
          {typeof sync !== 'string' && (
            <button onClick={() => void writer.flush().catch(() => {})}>
              {t('reader.sync.retry')}
            </button>
          )}
        </div>
      </footer>
      {info && (
        <Drawer page={page} jump={turn} a={a} update={setArchive} close={() => setInfo(false)} />
      )}
    </main>
  )
}
