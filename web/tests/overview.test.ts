import test from 'node:test'
import assert from 'node:assert/strict'
import {
  catalogBack,
  requestedPage,
  returnTarget,
  sliceFor,
  sliceRange,
  thumbnailPages,
} from '../src/overview/pages.ts'

test('thumbnail slices contain at most thirty consecutive pages and include the current page', () => {
  for (const total of [0, 1, 29, 30, 31, 60, 1001]) {
    const pages = []
    for (let slice = 1; slice <= sliceFor(total); slice++) {
      const group = thumbnailPages(slice, total)
      assert.ok(group.length <= 30 && group.every((n) => sliceFor(n) === slice))
      assert.deepEqual(sliceRange(slice, total), [group[0], group.at(-1)])
      pages.push(...group)
    }
    assert.deepEqual(
      pages,
      Array.from({ length: total }, (_, i) => i + 1),
    )
  }
})

test('direct jumps accept decimal pages within the edition, otherwise resume', () => {
  for (const raw of [
    '',
    '?q=other',
    '?page=',
    '?page=0',
    '?page=-1',
    '?page=4',
    '?page=1.5',
    '?page=1e0',
    '?page=0x2',
    '?page=Infinity',
  ])
    assert.equal(requestedPage(raw, 3), null)
  assert.equal(requestedPage('?page=1', 3), 1)
  assert.equal(requestedPage('?q=x&page=3', 3), 3)
})

test('reader returns only to an archive overview with a single encoded ID', () => {
  for (const path of ['/archives/c94a-6541', '/archives/caf%C3%A9%20vol.2'])
    assert.equal(returnTarget(path), path)
  for (const path of [
    null,
    {},
    '//archive.test',
    'https://archive.test/archives/a',
    '/archives/',
    '/archives/a/q',
    '/archives/%2e%2e',
    '/archives/../admin',
    '/archives/%2fexample.org',
    '/archives/%5c',
    '/archives/a?next=/admin',
    '/archives/a#frag',
    '/archives/%00',
    '/archives/%ff',
  ])
    assert.equal(returnTarget(path), null)
})

test('back navigation accepts only a catalog query', () => {
  for (const target of [null, {}, '//outside.test', 'https://outside.test', '/admin'])
    assert.equal(catalogBack(target), '/')
  assert.equal(catalogBack('/?q=artist%3Aa'), '/?q=artist%3Aa')
})
