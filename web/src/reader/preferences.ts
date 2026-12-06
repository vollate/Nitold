import { api, ApiError } from '../api/client.ts'
import type { ArchiveReaderSettings, Settings } from '../api/types'
import { readerSettings, type ReaderSettings } from './settings.ts'

// Serialize edits and rebase only the changed keys on a fresh snapshot after a CAS miss.
export class ArchivePreferences {
  private tail = Promise.resolve()
  private pending: Settings = {}
  private clearing = false
  private id: string
  private base: ArchiveReaderSettings
  constructor(id: string, base: ArchiveReaderSettings) {
    this.id = id
    this.base = base
  }

  save(change: Settings | null) {
    const write = async () => {
      if (change === null) {
        this.clearing = true
        this.pending = {}
      } else Object.assign(this.pending, change)
      for (let attempt = 0; ; attempt++) {
        const settings = { ...(!this.clearing && this.base.settings), ...this.pending }
        try {
          this.base = await api.saveArchiveReaderSettings(this.id, {
            settings,
            row_version: this.base.row_version ?? 0,
          })
          this.pending = {}
          this.clearing = false
          return this.base.settings
        } catch (e) {
          if (attempt || !(e instanceof ApiError && e.status === 409)) throw e
          this.base = await api.getArchiveReaderSettings(this.id)
        }
      }
    }
    const result = this.tail.then(write)
    this.tail = result.then(
      () => {},
      () => {},
    )
    return result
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
    this.key = `nitold.reader.pending.${userId}`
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
