import test from 'node:test'
import assert from 'node:assert/strict'
import type { Archive, Search } from '../src/api/types.ts'
import {
  catalogQueue,
  inQueueNext,
  parseCatalogParams,
  resolveNextArchive,
  withCatalogOffset,
} from '../src/reader/nextArchive.ts'

const a = { id: 'a', title: 'A' },
  b = { id: 'b', title: 'B' },
  c = { id: 'c', title: 'C' }
const back = '/?category=shelf&limit=2'
const queue = { back, items: [a, b], limit: 2, offset: 0, total: 4 }
const unexpected = (): never => assert.fail('unexpected catalog request')
const opts = {
  currentId: 'b',
  libraryId: 'lib',
  back,
  queue,
  fetchArchives: unexpected,
  fetchCategoryArchives: unexpected,
}
const result = (items: (typeof a)[], total: number) => ({ items: items as Archive[], total })

test('catalog URLs select category order or build the same filtered search as the browser', () => {
  const category = parseCatalogParams('/?category=shelf&offset=5', 2)
  assert.equal(category.categoryOnly, true)
  assert.equal(category.offset, 4)
  assert.equal(category.limit, 2)
  const url =
    '?q=sky&category=shelf&library_id=lib&newonly=1&untaggedonly=1&favonly=1&order=asc&sort=title'
  const updated = withCatalogOffset(url, 12, 6)
  assert.equal(updated, '/' + url + '&offset=12&limit=6')
  assert.deepEqual(parseCatalogParams(updated), {
    q: 'sky',
    active: 'shelf',
    library_id: 'lib',
    newOnly: true,
    untagged: true,
    favoritesOnly: true,
    flags: ['new:true', 'untag', 'favorite:true'],
    sort: 'title',
    order: 'asc',
    limit: 6,
    offset: 12,
    categoryOnly: false,
    searchParams: {
      library_id: 'lib',
      q: '(sky) AND new:true AND untag AND favorite:true AND category:"shelf"',
      sort: 'title',
      order: 'asc',
      limit: 6,
      offset: 12,
    },
  })
  for (const flag of [
    'order=desc',
    'sort=created_at',
    'newonly=1',
    'untaggedonly=1',
    'favonly=1',
    'q=sky',
  ])
    assert.equal(parseCatalogParams(back + '&' + flag).categoryOnly, false)
  assert.deepEqual(parseCatalogParams('?sort=bad&order=no&offset=-2&limit=101').searchParams, {
    library_id: undefined,
    q: '',
    sort: 'updated_at',
    order: 'desc',
    limit: 24,
    offset: 0,
  })
})

test('catalog queue rejects malformed history state', () => {
  assert.deepEqual(catalogQueue(queue), queue)
  assert.deepEqual(catalogQueue({ ...queue, back: '/' })?.items, [a, b])
  for (const raw of [
    null,
    undefined,
    1,
    [],
    {},
    ...[
      { back: '//host' },
      { back: '/read/a' },
      { back: 1 },
      { items: [] },
      { items: {} },
      { items: [a, null] },
      { items: [{ title: 'A' }] },
      { items: [{ ...a, title: 3 }] },
      { items: [{ ...a, id: ' ' }] },
      { offset: -1 },
      { limit: -2 },
      { limit: 0 },
      { total: -1 },
      { total: NaN },
      { offset: 0.5 },
      { limit: '2' },
    ].map((v) => ({ ...queue, ...v })),
  ])
    assert.equal(catalogQueue(raw), null)
})

test('same-page and end-of-list decisions make no requests', async () => {
  const target = { next: b, queue, back }
  assert.deepEqual(inQueueNext(queue, 'a'), target)
  assert.equal(inQueueNext(queue, 'missing'), null)
  assert.equal(inQueueNext(null, 'a'), null)
  assert.deepEqual(await resolveNextArchive({ ...opts, currentId: 'a' }), target)
  assert.equal(await resolveNextArchive({ ...opts, queue: { ...queue, total: 2 } }), null)
})

test('boundary uses the queue URL, skips stale duplicates, and carries the new page', async () => {
  const signal = new AbortController().signal
  let calls = 0
  const target = await resolveNextArchive({
    ...opts,
    back: '/',
    signal,
    fetchCategoryArchives: async (id, params, s) => {
      calls++
      assert.equal(id, 'shelf')
      assert.deepEqual(params, { offset: 2, limit: 2 })
      assert.equal(s, signal)
      return result([a, c], 3)
    },
  })
  const nextBack = withCatalogOffset(back, 2, 2)
  assert.equal(calls, 1)
  assert.deepEqual(target, {
    next: c,
    back: nextBack,
    queue: { back: nextBack, items: [c], limit: 2, offset: 2, total: 3 },
  })
  assert.equal(
    await resolveNextArchive({ ...opts, fetchCategoryArchives: async () => result([a, b], 4) }),
    null,
  )
})

test('direct entry uses one scoped default page; a stale queue falls back without scanning', async () => {
  const calls: Search[] = []
  const fallback = {
    ...opts,
    back: '/',
    queue: null,
    fetchArchives: async (params: Search) => {
      calls.push(params)
      return result([a, b], 80)
    },
  }
  const target = await resolveNextArchive({ ...fallback, currentId: 'a' })
  assert.deepEqual(target, {
    next: b,
    back: '/',
    queue: { items: [a, b], back: '/', offset: 0, limit: 24, total: 80 },
  })
  assert.deepEqual(calls, [
    { q: '', library_id: 'lib', order: 'desc', sort: 'updated_at', limit: 24, offset: 0 },
  ])
  assert.equal(await resolveNextArchive({ ...fallback, queue, currentId: 'missing' }), null)
  assert.equal(calls.length, 2)
})

test('fallback at a page boundary only fetches one more page', async () => {
  const offsets: number[] = []
  const target = await resolveNextArchive({
    ...opts,
    queue: null,
    back: '/?newonly=1&limit=2',
    fetchArchives: async (p) => {
      assert.equal(p.q, 'new:true')
      offsets.push(p.offset!)
      return result(p.offset ? [b, c] : [a, b], 4)
    },
  })
  assert.deepEqual(offsets, [0, 2])
  assert.deepEqual(target?.queue.items, [c])
  assert.equal(target?.queue.offset, 2)
})
