import { api, ApiError } from '../api/client'
import type { Settings } from '../api/types'

export type ReaderSettings = {
  mode: 'single' | 'double' | 'webtoon'
  direction: 'rtl' | 'ltr'
  fit: 'height' | 'width' | 'original'
  preset: 'original' | 'desktop'
  cover_offset: boolean
}

export function readerSettings(defaults: Settings = {}): ReaderSettings {
  return {
    mode: defaults.mode === 'double' || defaults.mode === 'webtoon' ? defaults.mode : 'single',
    direction: defaults.direction === 'ltr' ? 'ltr' : 'rtl',
    fit: defaults.fit === 'width' || defaults.fit === 'original' ? defaults.fit : 'height',
    preset: defaults.preset === 'desktop' ? 'desktop' : 'original',
    cover_offset: defaults.cover_offset !== false,
  }
}

async function persist(settings: ReaderSettings) {
  for (let attempt = 0; ; attempt++) {
    const base = await api.getPreferences()
    try {
      await api.savePreferences(
        {
          ui_settings: base.ui_settings,
          row_version: base.row_version,
          reader_settings: { ...base.reader_settings, ...settings },
        },
        true,
      )
      return
    } catch (e) {
      if (attempt !== 0 || !(e instanceof ApiError && e.status === 409)) throw e
    }
  }
}

// One queue per authenticated session, not per archive. Journal only unacknowledged
// choices: pagehide can interrupt the GET → PUT sequence even with a keepalive PUT.
export class ReaderPreferences {
  private key: string
  private active?: Promise<void>
  private latest?: ReaderSettings

  constructor(userId: string) {
    this.key = `qi.reader.pending.${userId}`
    try {
      const item = localStorage.getItem(this.key)
      if (item) this.latest = readerSettings(JSON.parse(item))
    } catch {
      /* unavailable storage or invalid journal */
    }
  }

  get pending() {
    return this.latest
  }

  save(settings: ReaderSettings) {
    this.latest = settings
    try {
      localStorage.setItem(this.key, JSON.stringify(settings))
    } catch {
      /* memory-only */
    }
    return this.flush()
  }

  flush(): Promise<void> {
    if (!this.latest) return Promise.resolve()
    return (this.active ??= this.drain())
  }

  private async drain() {
    try {
      while (this.latest) {
        const snapshot = this.latest
        try {
          await persist(snapshot)
        } catch (e) {
          if (snapshot !== this.latest) continue
          throw e
        }
        if (snapshot !== this.latest) continue
        this.latest = undefined
        try {
          if (localStorage.getItem(this.key) === JSON.stringify(snapshot))
            localStorage.removeItem(this.key)
        } catch {
          /* memory-only */
        }
      }
    } finally {
      this.active = undefined
    }
  }
}
