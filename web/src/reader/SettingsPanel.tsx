import { useI18n } from '../i18n'
import { useId, useState } from 'react'
import LocalProgressToggle from './LocalProgressToggle'
import { maxPreloadPages, type ReaderSettings } from './settings'

type FieldsProps = { settings: ReaderSettings; change: (change: Partial<ReaderSettings>) => void }

export default function SettingsPanel({
  settings,
  change,
  userId,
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
  userId: string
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
  const saveLabel = t('reader.saveDefaults')
  return (
    <section
      id="reader-settings"
      className="reader-settings-panel"
      aria-label={t('reader.settings')}
    >
      <ReaderFields settings={settings} change={change} />
      <LocalProgressToggle userId={userId} />
      <button disabled={busy} onClick={mark}>
        {t(read ? 'reader.markUnread' : 'reader.markRead')}
      </button>
      {hasDeviceDefaults && (
        <div className="actions">
          <small className="badge">{t('reader.deviceActive')}</small>
          <button
            disabled={saving}
            onClick={clearDevice}
            title={t('reader.clearDevice')}
            aria-label={t('reader.clearDevice')}
          >
            {t('reader.clearDevice.short')}
          </button>
        </div>
      )}
      <div className="actions reader-save-actions">
        <button
          disabled={saving}
          onClick={saveDevice}
          title={t('reader.saveDevice')}
          aria-label={t('reader.saveDevice')}
        >
          {t('reader.saveDevice.short')}
        </button>
        <button
          className="primary"
          disabled={saving}
          onClick={save}
          title={saveLabel}
          aria-label={saveLabel}
          aria-busy={saving}
        >
          {t('reader.saveDefaults.short')}
        </button>
      </div>
      {saving && <small role="status">{t('reader.saving')}</small>}
      {deviceSaved && <small role="status">{t('reader.deviceSaved')}</small>}
      {saved && <small role="status">{t('reader.saved')}</small>}
      {hasOverrides && <button onClick={reset}>{t('reader.resetDefaults')}</button>}
    </section>
  )
}

export function ReaderFields({ settings, change, all = false }: FieldsProps & { all?: boolean }) {
  const { t } = useI18n()
  const { mode, direction, fit, preset, cover_offset, webtoon_width, preload_pages } = settings
  const [draft, setDraft] = useState<string | null>(null)
  const [invalid, setInvalid] = useState(false)
  const hint = useId()
  return (
    <>
      <label>
        {t('reader.mode')}
        <select
          value={mode}
          title={all ? undefined : t(`reader.mode.${mode}`)}
          onChange={(e) => change({ mode: e.target.value as typeof mode })}
        >
          {(['single', 'double', 'webtoon'] as const).map((m) => (
            <option
              key={m}
              value={m}
              aria-label={all ? undefined : t(`reader.mode.${m}`)}
              title={all ? undefined : t(`reader.mode.${m}`)}
            >
              {all ? t(`reader.mode.${m}`) : t(`reader.mode.${m}.short`)}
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
        <label>
          {t('reader.direction')}
          <button
            type="button"
            onClick={() => change({ direction: direction === 'rtl' ? 'ltr' : 'rtl' })}
            aria-label={t(`reader.${direction}`)}
          >
            {t(`reader.${direction}`)}
          </button>
        </label>
      )}
      <label>
        {t('reader.fit')}
        <select
          value={fit}
          title={all ? undefined : t(`reader.fit.${fit}`)}
          onChange={(e) => change({ fit: e.target.value as typeof fit })}
        >
          {(['height', 'width', 'original'] as const).map((f) => (
            <option
              key={f}
              value={f}
              aria-label={all ? undefined : t(`reader.fit.${f}`)}
              title={all ? undefined : t(`reader.fit.${f}`)}
            >
              {all ? t(`reader.fit.${f}`) : t(`reader.fit.${f}.short`)}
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
        <input
          type="number"
          inputMode="numeric"
          min={0}
          max={maxPreloadPages}
          step={1}
          aria-invalid={invalid}
          aria-describedby={hint}
          value={draft ?? preload_pages}
          onChange={(e) => {
            const value = e.currentTarget.value
            const valid = /^\d+$/.test(value) && Number(value) <= maxPreloadPages
            setDraft(value)
            setInvalid(!valid && (value !== '' || e.currentTarget.validity.badInput))
            if (valid) change({ preload_pages: Number(value) })
          }}
          onBlur={() => {
            if (draft === '') setInvalid(true)
            if (draft === '' || !invalid) setDraft(null)
          }}
        />
      </label>
      <small id={hint} role={invalid ? 'alert' : undefined}>
        {t(invalid ? 'reader.preload.invalid' : 'reader.preload.hint')}
      </small>
    </>
  )
}
