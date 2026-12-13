import { useRef, useState } from 'react'
import { useTagStyle, type useBrowserPreferences } from '../browser/preferences'
import {
  DEFAULT_TAG_COLORS,
  maxTagColorKeyBytes,
  maxTagColors,
  normalizeTagColorKey,
} from '../browser/tagColors'
import { useI18n } from '../i18n'
import { Refresh, X } from '../ui/Icons'

export default function TagColorsPanel({
  settings,
  change,
}: ReturnType<typeof useBrowserPreferences>) {
  const { t } = useI18n()
  const tagStyle = useTagStyle()
  const keyInput = useRef<HTMLInputElement>(null)
  const [input, setInput] = useState('')
  const [color, setColor] = useState(DEFAULT_TAG_COLORS.artist)
  const overrides = settings.tagColors
  const rules = { ...DEFAULT_TAG_COLORS, ...overrides }
  const count = Object.keys(overrides).length
  const full = count >= maxTagColors
  const key = normalizeTagColorKey(input)
  const duplicate = Object.hasOwn(rules, key)

  function update(name: string, value?: string) {
    const tagColors = { ...overrides }
    if (value && value !== DEFAULT_TAG_COLORS[name]) tagColors[name] = value
    else delete tagColors[name]
    change({ tagColors })
  }

  return (
    <section className="panel stack tag-colors" aria-labelledby="tag-colors-title">
      <div className="pref-row">
        <h2 id="tag-colors-title">{t('settings.tagColors')}</h2>
        <button disabled={!count} onClick={() => change({ tagColors: {} })}>
          {t('settings.tagColors.resetAll')}
        </button>
      </div>
      <p>{t('settings.tagColors.hint')}</p>
      <form
        className="tag-color-add"
        onSubmit={(e) => {
          e.preventDefault()
          if (!key || duplicate || full) return
          update(key, color)
          setInput('')
        }}
      >
        <input
          ref={keyInput}
          aria-label={t('settings.tagColors.key')}
          placeholder="language:chinese"
          maxLength={maxTagColorKeyBytes}
          value={input}
          onChange={(e) => setInput(e.target.value)}
        />
        <input
          type="color"
          aria-label={t('settings.tagColors.newColor')}
          value={color}
          onChange={(e) => setColor(e.target.value)}
        />
        <button className="primary" disabled={!key || duplicate || full}>
          {t('settings.tagColors.add')}
        </button>
      </form>
      {full ? (
        <small role="status">{t('settings.tagColors.limit', { count: maxTagColors })}</small>
      ) : input && (!key || duplicate) ? (
        <small role="status">
          {duplicate
            ? t('settings.tagColors.duplicate')
            : t('settings.tagColors.invalid', { bytes: maxTagColorKeyBytes })}
        </small>
      ) : null}
      <div className="tag-color-grid">
        {Object.entries(rules).map(([name, value]) => {
          const builtin = Object.hasOwn(DEFAULT_TAG_COLORS, name)
          const changed = Object.hasOwn(overrides, name)
          const action = t(builtin ? 'settings.tagColors.reset' : 'settings.tagColors.remove', {
            label: name,
          })
          return (
            <div className="tag-color-rule" key={name}>
              <span className="pill tag" style={tagStyle({ normalized_key: name })}>
                {name}
              </span>
              <input
                type="color"
                aria-label={t('settings.tagColors.color', { label: name })}
                value={value}
                disabled={full && !changed}
                onChange={(e) => update(name, e.target.value)}
              />
              <code>{value}</code>
              {changed ? (
                <button
                  className="icon-btn ghost"
                  title={action}
                  aria-label={action}
                  onClick={(e) => {
                    if (builtin) e.currentTarget.parentElement?.querySelector('input')?.focus()
                    else keyInput.current?.focus()
                    update(name)
                  }}
                >
                  {builtin ? <Refresh size={14} /> : <X size={14} />}
                </button>
              ) : (
                <span className="icon-btn" aria-hidden />
              )}
            </div>
          )
        })}
      </div>
    </section>
  )
}
