import test from 'node:test'
import assert from 'node:assert/strict'
import { parseCatalogParams } from '../src/reader/nextArchive.ts'
import {
  byLibrary,
  commonLabels,
  range,
  selectItems,
  selectionScope,
} from '../src/browser/selection.ts'
test('batch scope follows filters and pending search input, not ordering or pagination', () => {
  const scope = (search: string, input = '') => selectionScope(parseCatalogParams(search), input)
  const entireCatalog = scope('')
  for (const filter of [
    'library_id=l',
    'category=c',
    'q=stars',
    'newonly=1',
    'untaggedonly=1',
    'favonly=1',
  ])
    assert.notEqual(scope(filter), entireCatalog)
  assert.notEqual(scope('', 'typing'), entireCatalog)
  assert.equal(scope('offset=48&limit=12&order=asc&sort=title'), entireCatalog)
})

const rows = ['a', 'b', 'c', 'd'].map((id, i) => ({
  id,
  title: id,
  active_revision_id: 'r',
  page_count: 10,
  library_id: i % 2 ? 'two' : 'one',
  labels: [{ id: 1, name: 'x', namespace: '', normalized_key: ':x', is_system: false }],
  can_manage: true,
}))
test('range uses visible order in either direction; page inversion preserves off-page items', () => {
  assert.deepEqual(range(rows, 'c', 'a'), rows.slice(0, 3))
  assert.deepEqual(range(rows, 'old', 'b'), [rows[1]])
  const selected = selectItems(new Map(), rows.slice(0, 3))
  assert.ok(selected)
  const inverted = selectItems(selected, rows.slice(2), true)
  assert.ok(inverted)
  assert.deepEqual([...selected.keys()], ['a', 'b', 'c'])
  assert.deepEqual([...inverted.keys()], ['a', 'b', 'd'])
  assert.deepEqual(
    [...byLibrary([...inverted.values()])],
    [
      ['one', ['a']],
      ['two', ['b', 'd']],
    ],
  )
  assert.deepEqual(commonLabels(rows), rows[0].labels)
  assert.deepEqual(commonLabels([...rows, { ...rows[0], labels: [] }]), [])
})

test('page selection is idempotent and the 200-work limit applies atomically across pages', () => {
  const page = Array.from({ length: 100 }, (_, i) => ({ ...rows[0], id: String(i) }))
  const other = page.map((a) => ({ ...a, id: 'other-' + a.id }))
  const first = selectItems(new Map(), page)
  assert.ok(first)
  assert.deepEqual(selectItems(first, page), first)
  const full = selectItems(first, other)
  assert.equal(full?.size, 200)
  assert.equal(selectItems(full, rows), null)
  assert.equal(full.size, 200)
  const swapped = selectItems(full, [rows[0], page[0]], true)
  assert.equal(swapped?.size, 200)
  assert.ok(swapped.has(rows[0].id) && !swapped.has(page[0].id))
  assert.deepEqual(selectItems(first, page, true), new Map())
})
