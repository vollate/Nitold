import test from 'node:test'
import assert from 'node:assert/strict'
import { readerSettings, settingChange, validOverrides } from '../src/reader/settings.ts'
import { ArchivePreferences } from '../src/reader/preferences.ts'
import { api, ApiError } from '../src/api/client.ts'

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
