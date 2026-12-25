import { createContext, useContext, useEffect, useRef, useState, type CSSProperties } from 'react'
import { api, ApiError } from '../api/client'
import {
  defaults,
  displaySettings,
  validOrder,
  validSort,
  type CompletedReopen,
  type DisplaySettings,
} from './display'
import { normalizeTagColors, resolveTagColor, type TagColors } from './tagColors'

export const TagColorsContext = createContext<TagColors>({})
export const MetadataAutoSaveContext = createContext({
  autoSave: false,
  setAutoSave: (_value: boolean) => {},
})

export const CompletedReopenContext = createContext({
  completedReopen: defaults.completedReopen,
  setCompletedReopen: (_value: CompletedReopen) => {},
  pending: false,
  rowVersion: 0,
})

export function useCompletedReopen() {
  return useContext(CompletedReopenContext)
}

export function useMetadataAutoSave() {
  return useContext(MetadataAutoSaveContext)
}

export function useTagStyle() {
  const colors = useContext(TagColorsContext)
  return (label: { normalized_key: string }) =>
    ({ '--tag-color': resolveTagColor(label, colors) }) as CSSProperties
}

type Patch = Partial<DisplaySettings>

async function persist(
  patch: Patch,
  signal: AbortSignal,
  fallbackView: DisplaySettings['viewMode'],
) {
  for (let attempt = 0; ; attempt++) {
    signal.throwIfAborted()
    const base = await api.getPreferences()
    signal.throwIfAborted()
    const browser = base.ui_settings.browser
    const previous =
      browser && typeof browser === 'object' && !Array.isArray(browser) ? browser : {}
    const next = { ...displaySettings({ viewMode: fallbackView, ...previous }), ...patch }
    try {
      const saved = await api.savePreferences(
        {
          row_version: base.row_version,
          reader_settings: base.reader_settings,
          ui_settings: { ...base.ui_settings, browser: { ...previous, ...next } },
        },
        true,
      )
      return { settings: next, rowVersion: saved.row_version }
    } catch (e) {
      if (attempt >= 2 || !(e instanceof ApiError && e.status === 409)) throw e
    }
  }
}

function cached(key: string): { settings: DisplaySettings; pending: Patch; hasOrder: boolean } {
  try {
    const v = JSON.parse(localStorage.getItem(key) || '{}')
    const settings = displaySettings(v.settings)
    const pending = Object.fromEntries(
      Object.entries(settings).filter(([k]) => v.pending?.includes(k)),
    )
    const hasOrder = validSort(v.settings?.sort) && validOrder(v.settings?.order)
    return { settings, pending, hasOrder }
  } catch {
    return { settings: displaySettings(null), pending: {}, hasOrder: false }
  }
}

// Mounted once per signed-in session. Cache both the usable offline snapshot
// and which fields still need merging (not a stale copy of all preferences).
export function useBrowserPreferences(userId: string) {
  const key = `nitold.browser.${userId}`
  const [initial] = useState(() => cached(key))
  const [settings, setSettings] = useState(initial.settings)
  // Don't fetch an incorrectly ordered first page while a cold cache hydrates.
  // Pending edits already have a local snapshot and must not wait for a PUT.
  const [catalogReady, setCatalogReady] = useState(
    initial.hasOrder || Object.keys(initial.pending).length > 0,
  )
  const [rowVersion, setRowVersion] = useState(0)
  const pending = useRef(initial.pending)
  const session = useRef<AbortController | null>(null)
  const queue = useRef(Promise.resolve())
  function publish(value: DisplaySettings) {
    setSettings(value)
    try {
      localStorage.setItem(
        key,
        JSON.stringify({ settings: value, pending: Object.keys(pending.current) }),
      )
    } catch {
      /* storage disabled */
    }
  }
  function flush(signal: AbortSignal) {
    queue.current = queue.current
      .then(async () => {
        if (signal.aborted || !Object.keys(pending.current).length) return
        const patch = pending.current
        const saved = await persist(patch, signal, initial.settings.viewMode)
        if (!signal.aborted && patch === pending.current) {
          pending.current = {}
          setRowVersion(saved.rowVersion)
          publish(saved.settings)
        }
      })
      .catch(() => {
        /* keep pending choices for the next change, reconnect or visit */
      })
  }
  useEffect(() => {
    const ctl = new AbortController()
    session.current = ctl
    const reconnect = () => flush(ctl.signal)
    if (Object.keys(pending.current).length) reconnect()
    else {
      const original = pending.current
      void api
        .getPreferences()
        .then((base) => {
          const remote = base.ui_settings.browser
          if (
            !ctl.signal.aborted &&
            original === pending.current &&
            remote &&
            typeof remote === 'object'
          ) {
            // Older account settings predate the layout selector. Keep this device's
            // last layout until the account has an explicit viewMode of its own.
            setRowVersion(base.row_version)
            publish(displaySettings({ viewMode: initial.settings.viewMode, ...remote }))
          }
        })
        .catch(() => {})
        .finally(() => {
          if (!ctl.signal.aborted) setCatalogReady(true)
        })
    }
    window.addEventListener('online', reconnect)
    return () => {
      ctl.abort()
      window.removeEventListener('online', reconnect)
    }
  }, [key])
  function change(patch: Patch) {
    if ('tagColors' in patch) patch = { ...patch, tagColors: normalizeTagColors(patch.tagColors) }
    pending.current = { ...pending.current, ...patch }
    publish({ ...settings, ...pending.current })
    if (session.current) flush(session.current.signal)
  }
  return {
    settings,
    change,
    catalogReady,
    rowVersion,
    pendingCompletedReopen: pending.current.completedReopen !== undefined,
  }
}
