import { useI18n } from '../i18n'
import type { ReaderSettings } from './settings'

export default function SettingsPanel({
  settings,
  change,
  hasOverrides,
  reset,
  save,
  saving,
  saved,
  read,
  mark,
  busy,
}: {
  settings: ReaderSettings
  change: (change: Partial<ReaderSettings>) => void
  hasOverrides: boolean
  reset: () => void
  save: () => void
  saving: boolean
  saved: boolean
  read: boolean
  mark: () => void
  busy: boolean
}) {
  const { t } = useI18n()
  const { mode, direction, fit, preset, cover_offset, webtoon_width } = settings
  return (
    <section
      id="reader-settings"
      className="reader-settings-panel"
      aria-label={t('reader.settings')}
    >
      <label>
        {t('reader.mode')}
        <select value={mode} onChange={(e) => change({ mode: e.target.value as typeof mode })}>
          {(['single', 'double', 'webtoon'] as const).map((m) => (
            <option key={m} value={m}>
              {t(`reader.mode.${m}`)}
            </option>
          ))}
        </select>
      </label>
      {mode === 'double' && (
        <button aria-pressed={cover_offset} onClick={() => change({ cover_offset: !cover_offset })}>
          {t('reader.coverAlone')}
        </button>
      )}
      {mode !== 'webtoon' && (
        <button onClick={() => change({ direction: direction === 'rtl' ? 'ltr' : 'rtl' })}>
          {t(direction === 'rtl' ? 'reader.rtl' : 'reader.ltr')}
        </button>
      )}
      <label>
        {t('reader.fit')}
        <select value={fit} onChange={(e) => change({ fit: e.target.value as typeof fit })}>
          {(['height', 'width', 'original'] as const).map((f) => (
            <option key={f} value={f}>
              {t(`reader.fit.${f}`)}
            </option>
          ))}
        </select>
      </label>
      {mode === 'webtoon' && (
        <label>
          {t('reader.webtoonWidth')}
          <select
            value={webtoon_width ?? 'auto'}
            onChange={(e) => change({ webtoon_width: e.target.value as typeof webtoon_width })}
          >
            <option value="auto">{t('reader.autoWidth')}</option>
            {['640px', '800px', '960px', '100%'].map((w) => (
              <option key={w}>{w}</option>
            ))}
          </select>
        </label>
      )}
      <label>
        {t('reader.preset')}
        <select
          value={preset}
          onChange={(e) => change({ preset: e.target.value as typeof preset })}
        >
          {(['original', 'desktop'] as const).map((p) => (
            <option key={p} value={p}>
              {t(`reader.preset.${p}`)}
            </option>
          ))}
        </select>
      </label>
      <button disabled={busy} onClick={mark}>
        {t(read ? 'reader.markUnread' : 'reader.markRead')}
      </button>
      <button className="primary" disabled={saving} onClick={save}>
        {t(saving ? 'reader.saving' : 'reader.saveDefaults')}
      </button>
      {saved && <small role="status">{t('reader.saved')}</small>}
      {hasOverrides && <button onClick={reset}>{t('reader.resetDefaults')}</button>}
    </section>
  )
}
