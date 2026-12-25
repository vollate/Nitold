import assert from 'node:assert/strict'
import test from 'node:test'
import type { Label } from '../src/api/types.ts'
import { isUserLabel, labelTerm, tagSearchHref } from '../src/browser/tagSearch.ts'

function label(normalized_key: string): Label {
  const [namespace, ...parts] = normalized_key.split(':')
  return {
    id: 1,
    namespace,
    name: parts.join(':'),
    normalized_key,
    is_system: normalized_key === ':untag',
  }
}

test('cached Gate labels are hidden without dropping dates or namespaced user tags', () => {
  const labels = [
    label(':untag'),
    { ...label(':untag'), is_system: false },
    { ...label(':internal'), is_system: true },
    label('timestamp:1'),
    label('date_added:2'),
    label('artist:untag'),
  ]
  assert.deepEqual(labels.filter(isUserLabel), labels.slice(3))
})

test('tag terms preserve namespaces, special labels and quoted names', () => {
  assert.equal(labelTerm(label(':untag')), 'untag')
  assert.equal(labelTerm(label(':plain')), ':plain')
  assert.equal(labelTerm(label('artist:one:two')), 'artist:one:two')
  assert.equal(labelTerm(label('group:a (b),c$')), 'group:"a (b),c$"')
  assert.equal(labelTerm(label('group:a"b\\c')), 'group:"a\\"b\\\\c"')
})

test('reserved and non-token namespaces use the existing literal search syntax', () => {
  const keywords = ['title', 'category', 'PAGES', 'read', 'favorite', 'unread', 'new']
  for (const ns of [...keywords, '-x', 'a b']) {
    assert.equal(labelTerm(label(`${ns}:foo`)), `"${ns}:foo"$`)
  }
  assert.equal(labelTerm(label('read:a*b?')), '*"read:a*b?"')
})

test('tag links preserve just the catalog library and valid, explicit ordering overrides', () => {
  const tag = label('artist:sky')
  assert.equal(
    tagSearchHref(
      tag,
      'lib',
      '/?q=old&library_id=other&category=c&newonly=1&limit=2&offset=2&sort=title&order=asc',
    ),
    '/?q=artist%3Asky&library_id=other&sort=title&order=asc',
  )
  assert.equal(
    tagSearchHref(tag, 'lib', '/?sort=random&order=bad'),
    '/?q=artist%3Asky&library_id=lib&sort=random',
  )
  assert.equal(
    tagSearchHref(tag, 'lib', '/?category=c&sort=&order=desc'),
    '/?q=artist%3Asky&library_id=lib&order=desc',
  )
  assert.equal(tagSearchHref(tag, 'lib', '/?category=c'), '/?q=artist%3Asky&library_id=lib')
})

test('tag URLs encode one query and only the optional library filter', () => {
  assert.equal(tagSearchHref(label(':untag')), '/?q=untag')
  assert.equal(tagSearchHref(label('artist:a b'), ''), '/?q=artist%3A%22a+b%22')
  const href = tagSearchHref(label('artist:猫 + &q=x#y'), 'lib&other=1')
  const url = new URL(href, 'https://example.test')
  assert.equal(url.pathname, '/')
  assert.equal(url.hash, '')
  assert.deepEqual(
    [...url.searchParams],
    [
      ['q', 'artist:"猫 + &q=x#y"'],
      ['library_id', 'lib&other=1'],
    ],
  )
})
