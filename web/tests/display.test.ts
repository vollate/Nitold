import test from 'node:test'
import assert from 'node:assert/strict'
import { isUserLabel } from '../src/browser/tagSearch.ts'
import {
  cardLabels,
  catalogSorts,
  defaults,
  displaySettings,
  jumpPage,
  pageNumbers,
  viewModes,
} from '../src/browser/display.ts'

test('classic paging has bounded size, both endpoints and no single-page gaps', () => {
  assert.deepEqual(pageNumbers(1, 20), [1, 2, 3, 4, 5, 6, '…', 20])
  assert.deepEqual(pageNumbers(5, 20), [1, 2, 3, 4, 5, 6, 7, '…', 20])
  assert.deepEqual(pageNumbers(8, 20), [1, '…', 6, 7, 8, 9, 10, '…', 20])
  assert.deepEqual(pageNumbers(16, 20), [1, '…', 14, 15, 16, 17, 18, 19, 20])
  assert.deepEqual(pageNumbers(20, 20), [1, '…', 15, 16, 17, 18, 19, 20])
  for (let end = 1; end < 40; end++)
    for (let p = 1; p <= end; p++) {
      const pages = pageNumbers(p, end)
      if (end <= 9) assert.deepEqual(pages, [1, 2, 3, 4, 5, 6, 7, 8, 9].slice(0, end))
      assert.ok(pages.length <= 9)
      for (let n = Math.max(1, p - 2); n <= Math.min(end, p + 2); n++) assert.ok(pages.includes(n))
      assert.equal(pages[0], 1)
      assert.equal(pages.at(-1), end)
      pages.forEach((n, i) => {
        if (n === '…') assert.ok(Number(pages[i + 1]) - Number(pages[i - 1]) > 2)
        else if (i && pages[i - 1] !== '…') assert.equal(n, Number(pages[i - 1]) + 1)
      })
    }
  for (const text of ['', '2.5', 'foo', '1e3']) assert.equal(jumpPage(text, 5), null)
  for (const [text, expected] of [
    ['0', 1],
    ['-8', 1],
    [' 3 ', 3],
    ['999999999999999999999', 5],
  ] as const)
    assert.equal(jumpPage(text, 5), expected)
})

test('grid columns default to Auto and accept only integers from 0 through 8', () => {
  assert.equal(displaySettings({}).columns, 0)
  for (let columns = 0; columns <= 8; columns++)
    assert.equal(displaySettings({ columns }).columns, columns)
  for (const columns of [-1, 9, 2.5, '4']) assert.equal(displaySettings({ columns }).columns, 0)
})

test('metadata auto-save requires an explicit boolean opt-in', () => {
  assert.equal(defaults.autoSaveMetadata, false)
  assert.equal(displaySettings({ autoSaveMetadata: true }).autoSaveMetadata, true)
  for (const autoSaveMetadata of [undefined, null, false, 'true', 1, {}])
    assert.equal(displaySettings({ autoSaveMetadata }).autoSaveMetadata, false)
})

test('reopening finished works defaults to asking and only accepts exact modes', () => {
  assert.equal(defaults.completedReopen, 'ask')
  for (const completedReopen of ['restart', 'stay', 'ask'])
    assert.equal(displaySettings({ completedReopen }).completedReopen, completedReopen)
  for (const completedReopen of [undefined, null, false, 1, {}, ['stay'], 'Restart', 'stay ', ''])
    assert.equal(displaySettings({ completedReopen }).completedReopen, 'ask')
})

test('catalog sorting round-trips in display settings and rejects invalid fields independently', () => {
  for (const sort of catalogSorts) {
    for (const order of ['asc', 'desc']) {
      const saved = JSON.parse(JSON.stringify({ sort, order }))
      assert.deepEqual(displaySettings(saved), { ...defaults, sort, order })
    }
  }
  assert.ok(catalogSorts.includes('random'))
  for (const invalid of [undefined, null, '', 'unknown', 1, ['title'], ['asc'], {}]) {
    assert.equal(displaySettings({ sort: invalid, order: 'asc' }).sort, 'updated_at')
    assert.equal(displaySettings({ sort: 'title', order: invalid }).order, 'desc')
  }
  assert.deepEqual(displaySettings({ sort: '', order: 'asc' }), { ...defaults, order: 'asc' })
})

test('display settings normalize both local and remote values', () => {
  for (const viewMode of viewModes) assert.equal(displaySettings({ viewMode }).viewMode, viewMode)
  assert.equal(displaySettings({ viewMode: 'unknown' }).viewMode, 'thumbnail')
  assert.deepEqual(
    displaySettings({ priority: null, maxTags: -2, hideTime: [], perPage: 101 }),
    defaults,
  )
  assert.deepEqual(
    displaySettings({
      priority: [' ::Group: ', 'GROUP', ': Artist :', ':::', '', null],
      maxTags: 0,
      perPage: 100,
    }),
    { ...defaults, priority: ['group', 'artist'], maxTags: 0, perPage: 100 },
  )
})

test('card tag slots prioritize canonical namespaces, preserve ties and count only eligible overflow', () => {
  const keys = ['timestamp:1', ':untag', 'group:g', 'new:x', 'artist:z', 'artist:b', 'date_added:2']
  const labels = keys.map((normalized_key, id) => ({
    id,
    name: normalized_key,
    normalized_key,
    namespace: normalized_key.split(':')[0],
    is_system: id === 1,
  }))
  const userLabels = labels.filter(isUserLabel)
  const a = cardLabels(userLabels, defaults)
  assert.deepEqual(
    a.visible.map((l) => l.id),
    [4, 5, 2],
  )
  assert.deepEqual(
    a.rest.map((l) => l.id),
    [3],
  )
  const b = cardLabels(userLabels, {
    ...defaults,
    priority: ['new', 'group'],
    hideTime: false,
    maxTags: 0,
  })
  assert.deepEqual(b.visible, [])
  assert.deepEqual(
    b.rest.map((l) => l.id),
    [3, 2, 4, 5, 0, 6],
  )
  assert.deepEqual(
    labels.map((l) => l.normalized_key),
    keys,
  )
})
