import test from 'node:test'
import assert from 'node:assert/strict'
import { externalSource, inviteLink, jobLink, safeNext } from '../src/api/links.ts'

test('login accepts a local deep link without changing its search or fragment', () => {
  for (const path of [
    '/archives/sky',
    '/?q=artist%3ASky+Blue#results',
    '/read/book%202?page=4#here',
  ])
    assert.equal(safeNext(path), path)
  for (const invalid of [
    null,
    '',
    'sub/page',
    'https://outside.example',
    '//outside.example',
    '/\\outside.example',
    '/%2Foutside.example',
    '/x/..//outside.example',
    '/x/%2e%2e/login',
    '/LoGiN/?next=/x',
    '/register#token',
    '/%6cogin',
    '/bad\npath',
    '/bad%0Dpath',
    '/bad%',
  ])
    assert.equal(safeNext(invalid), '/')
})

test('settings links round-trip opaque tokens and job IDs as single query values', () => {
  const origin = 'https://nitold.example',
    id = 'a/?tab=people &b=+#%'
  const invite = new URL(inviteLink(origin, id))
  assert.equal(invite.pathname, '/register')
  assert.equal(invite.origin, origin)
  assert.deepEqual([...invite.searchParams], [['token', id]])
  const job = new URL(jobLink(id), origin)
  assert.equal(job.pathname, '/settings')
  assert.deepEqual(
    [...job.searchParams],
    [
      ['tab', 'jobs'],
      ['job', id],
    ],
  )
})

test('only absolute HTTP(S) source URLs are linkable', () => {
  for (const url of ['http://a.test/work', 'https://a.test/?id=1#p'])
    assert.equal(externalSource(url), url)
  for (const value of [
    null,
    '',
    'not a url',
    '//a.test',
    '/local',
    'javascript:alert(1)',
    'data:text/html,test',
    'ftp://a.test',
  ])
    assert.equal(externalSource(value), null)
})
