import { useI18n } from '../i18n'
import { preloadChoices, type ReaderSettings } from './settings'

type FieldsProps = { settings: ReaderSettings; change: (change: Partial<ReaderSettings>) => void }

export default function SettingsPanel({
  settings,
  change,
  hasOverrides,
  reset,
  hasDeviceDefaults,
  saveDevice,
  clearDevice,
  deviceSaved,
  save,
  saving,
  saved,
  read,
  mark,
  busy,
}: FieldsProps & {
  hasOverrides: boolean
  reset: () => void
  hasDeviceDefaults: boolean
  saveDevice: () => void
  clearDevice: () => void
  deviceSaved: boolean
  save: () => void
  saving: boolean
  saved: boolean
  read: boolean
  mark: () => void
  busy: boolean
}) {
  const { t } = useI18n()
  return (
    <section
      id="reader-settings"
      className="reader-settings-panel"
      aria-label={t('reader.settings')}
    >
      <ReaderFields settings={settings} change={change} />
      <button disabled={busy} onClick={mark}>
        {t(read ? 'reader.markUnread' : 'reader.markRead')}
      </button>
      {hasDeviceDefaults && (
        <div className="actions">
          <small className="badge">{t('reader.deviceActive')}</small>
          <button disabled={saving} onClick={clearDevice}>
            {t('reader.clearDevice')}
          </button>
        </div>
      )}
      <button disabled={saving} onClick={saveDevice}>
        {t('reader.saveDevice')}
      </button>
      {deviceSaved && <small role="status">{t('reader.deviceSaved')}</small>}
      <button className="primary" disabled={saving} onClick={save}>
        {t(saving ? 'reader.saving' : 'reader.saveDefaults')}
      </button>
      {saved && <small role="status">{t('reader.saved')}</small>}
      {hasOverrides && <button onClick={reset}>{t('reader.resetDefaults')}</button>}
    </section>
  )
}

export function ReaderFields({ settings, change, all = false }: FieldsProps & { all?: boolean }) {
  const { t } = useI18n()
  const { mode, direction, fit, preset, cover_offset, webtoon_width, preload_pages } = settings
  const preloadOptions = [...new Set([...preloadChoices, preload_pages])].sort((a, b) => a - b)
  return (
    <>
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
      {(all || mode === 'double') && (
        <button aria-pressed={cover_offset} onClick={() => change({ cover_offset: !cover_offset })}>
          {t('reader.coverAlone')}
        </button>
      )}
      {(all || mode !== 'webtoon') && (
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
      {(all || mode === 'webtoon') && (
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
      <label>
        {t('reader.preload')}
        <select
          value={preload_pages}
          onChange={(e) => change({ preload_pages: Number(e.target.value) })}
        >
          {preloadOptions.map((n) => (
            <option key={n} value={n}>
              {n === 0 ? t('reader.preload.off') : t('reader.preload.pages', { count: n })}
            </option>
          ))}
        </select>
      </label>
    </>
  )
}
