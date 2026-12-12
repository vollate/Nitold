import assert from 'node:assert/strict'
import test from 'node:test'
import { displaySettings } from '../src/browser/display.ts'
import {
  DEFAULT_TAG_COLORS,
  maxTagColors,
  normalizeTagColors,
  resolveTagColor,
} from '../src/browser/tagColors.ts'

const label = (normalized_key: string) => ({ normalized_key })

test('built-in namespaces work without saving the palette on older accounts', () => {
  const { tagColors } = displaySettings({})
  assert.deepEqual(tagColors, {})
  for (const [namespace, color] of Object.entries(DEFAULT_TAG_COLORS)) {
    assert.match(color, /^#[0-9a-f]{6}$/)
    assert.equal(resolveTagColor(label(`${namespace}:x`), tagColors), color)
  }
  assert.notEqual(DEFAULT_TAG_COLORS.artist, DEFAULT_TAG_COLORS.group)
  assert.equal(resolveTagColor(label('unknown:x')), DEFAULT_TAG_COLORS.other)
  assert.equal(resolveTagColor(label('constructor:x')), DEFAULT_TAG_COLORS.other)
  assert.equal(resolveTagColor(label('artist:x'), { artist: 'red' }), DEFAULT_TAG_COLORS.artist)
})

test('normalized full tags override the namespace; deleting overrides restores defaults', () => {
  const colors = normalizeTagColors({
    ' LANGUAGE ': '#B0550C',
    'Ｌanguage : Chinese ': '#334455',
    'female:sole female': '#bb5599',
    ':general': '#445566',
  })
  const chinese = label('language:CHINESE')
  assert.equal(resolveTagColor(chinese, colors), '#334455')
  assert.equal(resolveTagColor(label('female:sole female'), colors), '#bb5599')
  assert.equal(resolveTagColor(label(':general'), colors), '#445566')
  delete colors['language:chinese']
  assert.equal(resolveTagColor(chinese, colors), '#b0550c')
  delete colors.language
  assert.equal(resolveTagColor(chinese, colors), DEFAULT_TAG_COLORS.language)
})

test('rejects malformed colors, unsafe keys, non-objects and oversized UTF-8 rules', () => {
  for (const raw of [null, false, 'red', ['#123456']]) assert.deepEqual(normalizeTagColors(raw), {})
  assert.deepEqual(
    normalizeTagColors({
      artist: 'red',
      group: '#abc',
      category: '#12345678',
      series: '#zzzzzz',
      rating: 'var(--card)',
      other: 123456,
      '  ': '#123456',
      'artist: ': '#123456',
      'a\0b': '#123456',
      ['__proto__']: '#123456',
      constructor: '#123456',
      ['色'.repeat(43)]: '#123456',
      misc: '#123abc',
    }),
    { misc: '#123abc' },
  )
})

test('bounded overrides round-trip through browser cache and ui_settings JSON', () => {
  const rules = Object.fromEntries(
    Array.from({ length: maxTagColors + 4 }, (_, i) => [String(i).padStart(128, 'x'), '#abcdef']),
  )
  const browser = displaySettings({ viewMode: 'compact', tagColors: rules })
  assert.equal(Object.keys(browser.tagColors).length, maxTagColors)
  const cache = JSON.parse(JSON.stringify({ settings: browser, pending: ['tagColors'] }))
  const body = JSON.stringify({ ui_settings: { browser: cache.settings } })
  assert.ok(Buffer.byteLength(body) < 16 * 1024)
  assert.deepEqual(displaySettings(JSON.parse(body).ui_settings.browser), browser)
})
