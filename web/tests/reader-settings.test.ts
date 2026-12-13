import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement as h } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { createServer } from 'vite'
import {
  defaultPreloadPages,
  readerSettings,
  settingChange,
  validOverrides,
} from '../src/reader/settings.ts'
import {
  formatDeviceReaderCookie,
  parseDeviceReaderSettings,
} from '../src/reader/deviceSettings.ts'
import { ArchivePreferences } from '../src/reader/preferences.ts'
import { api, ApiError } from '../src/api/client.ts'

test('compact reader controls retain full accessible names without shortening defaults', async (t) => {
  const vite = await createServer({
    root: import.meta.dirname + '/..',
    configFile: false,
    appType: 'custom',
    esbuild: { jsx: 'automatic' },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => vite.close())
  const { default: SettingsPanel, ReaderFields } = await vite.ssrLoadModule(
    '/src/reader/SettingsPanel.tsx',
  )
  const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/index.tsx')
  const settings = readerSettings()
  const panel = renderToStaticMarkup(
    h(I18nProvider, null, h(SettingsPanel, { settings, userId: 'u' })),
  )
  for (const [full, short] of [
    ['Two-page spread', 'Double'],
    ['Fit width', 'Width'],
    ['Save for this device', 'Save to device'],
    ['Save as global defaults', 'Save globally'],
  ]) {
    assert.ok(panel.includes(`aria-label="${full}"`))
    assert.ok(panel.includes(`title="${full}"`))
    assert.ok(panel.includes(`>${short}<`))
  }
  const defaults = renderToStaticMarkup(
    h(I18nProvider, null, h(ReaderFields, { settings, all: true })),
  )
  assert.match(defaults, />Two-page spread</)
  assert.match(defaults, />Fit width</)
  for (const html of [panel, defaults]) {
    assert.match(html, /<label>Reading direction<button[^>]*>RTL · right to left<\/button>/)
  }
  const fields = (mode: 'single' | 'webtoon') =>
    renderToStaticMarkup(
      h(I18nProvider, null, h(ReaderFields, { settings: { ...settings, mode, direction: 'ltr' } })),
    )
  assert.match(fields('single'), /aria-label="LTR · left to right">LTR · left to right</)
  assert.doesNotMatch(fields('webtoon'), /Reading direction|LTR · left to right/)
})

test('device cookies round-trip valid overrides and use matching attributes for deletion', () => {
  const settings = { fit: 'original', cover_offset: false, preload_pages: 0 } as const
  const cookie = formatDeviceReaderCookie(settings)
  const pair = `nitold_reader_device=${encodeURIComponent(JSON.stringify(settings))}`
  assert.equal(cookie, `${pair}; Path=/; Max-Age=31536000; SameSite=Lax`)
  assert.equal(formatDeviceReaderCookie(settings, true), `${cookie}; Secure`)
  assert.deepEqual(parseDeviceReaderSettings(`other=one; ${pair}; third=3`), settings)
  const cleared = 'nitold_reader_device=; Path=/; Max-Age=0; SameSite=Lax'
  assert.equal(formatDeviceReaderCookie({}), cleared)
  assert.equal(formatDeviceReaderCookie(null, true), `${cleared}; Secure`)
})

test('missing, malformed and unrelated device cookie values are ignored', () => {
  for (const cookie of [
    '',
    'other_nitold_reader_device=%7B%22fit%22%3A%22width%22%7D',
    ...['', '%zz', '%7B', 'null', '[]', '42'].map((v) => `nitold_reader_device=${v}`),
  ])
    assert.deepEqual(parseDeviceReaderSettings(cookie), {})
  const raw = { mode: 'double', cover_offset: 'false', other: true, preload_pages: 21 }
  assert.deepEqual(
    parseDeviceReaderSettings(`nitold_reader_device=${encodeURIComponent(JSON.stringify(raw))}`),
    { mode: 'double' },
  )
})

test('archive overrides device, device overrides global, and unset keys retain built-ins', () => {
  const global = readerSettings({ mode: 'webtoon', fit: 'original', direction: 'ltr' })
  const device = parseDeviceReaderSettings(
    formatDeviceReaderCookie({ mode: 'double', fit: 'width' }),
  )
  const effective = { ...global, ...device, ...validOverrides({ mode: 'single' }) }
  assert.deepEqual(effective, {
    ...readerSettings(),
    mode: 'single',
    fit: 'width',
    direction: 'ltr',
  })
})

test('archive validation accepts false and ignores invalid values rather than masking defaults', () => {
  const global = readerSettings({ direction: 'ltr', fit: 'original', preset: 'desktop' })
  assert.deepEqual(
    {
      ...global,
      ...validOverrides({
        mode: 'double',
        cover_offset: false,
        direction: 'wrong',
        fit: null,
        webtoon_width: '10000px',
        other: 42,
      }),
    },
    { ...global, mode: 'double', cover_offset: false },
  )
  for (const width of ['640px', '800px', '960px', '100%'])
    assert.deepEqual(validOverrides({ webtoon_width: width }), { webtoon_width: width })
})

test('preload pages defaults to four and only valid integers override it', () => {
  assert.equal(defaultPreloadPages, 4)
  assert.equal(readerSettings().preload_pages, 4)
  for (const preload_pages of Array.from({ length: 21 }, (_, i) => i)) {
    assert.deepEqual(validOverrides({ preload_pages }), { preload_pages })
    assert.equal(readerSettings({ preload_pages }).preload_pages, preload_pages)
  }
  for (const preload_pages of [-1, 1.5, 21, '3', NaN, null]) {
    assert.deepEqual(validOverrides({ preload_pages }), {})
    assert.equal(readerSettings({ preload_pages }).preload_pages, 4)
  }
})

test('entering a strip preserves explicit strip fit but defaults height to width', () => {
  const defaults = readerSettings()
  let strip = { ...defaults, ...settingChange(defaults, { mode: 'webtoon' }) }
  assert.equal(strip.fit, 'width')
  strip = { ...strip, ...settingChange(strip, { fit: 'height' }) }
  const paged = { ...strip, ...settingChange(strip, { mode: 'double' }) }
  assert.equal(settingChange(paged, { mode: 'webtoon' }).fit, 'height')
  assert.equal(settingChange({ ...defaults, fit: 'original' }, { mode: 'webtoon' }).fit, 'original')
})

test('archive saves serialize patches, rebase a conflict, and clear even unknown keys on reset', async (t) => {
  const original = { settings: { mode: 'double' }, row_version: 1 }
  const fresh = { settings: { other: true, mode: 'webtoon' }, row_version: 2 }
  const get = t.mock.method(api, 'getArchiveReaderSettings', async () => fresh)
  const writes = []
  t.mock.method(api, 'saveArchiveReaderSettings', async (id, data) => {
    assert.equal(id, 'a')
    writes.push(data)
    if (data.row_version === 1) throw new ApiError(409, 'conflict')
    return { settings: data.settings, row_version: data.row_version + 1 }
  })
  const writer = new ArchivePreferences('a', original)
  await Promise.all([
    writer.save({ fit: 'width' }),
    writer.save({ cover_offset: false }),
    writer.save(null),
  ])
  assert.equal(get.mock.callCount(), 1)
  assert.deepEqual(writes, [
    { row_version: 1, settings: { mode: 'double', fit: 'width' } },
    { row_version: 2, settings: { ...fresh.settings, fit: 'width' } },
    { row_version: 3, settings: { ...fresh.settings, fit: 'width', cover_offset: false } },
    { row_version: 4, settings: {} },
  ])
})
