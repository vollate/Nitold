import test from 'node:test'
import assert from 'node:assert/strict'
import { api, ApiError } from '../src/api/client.ts'
const json = (body: unknown, status = 200) => Response.json(body, { status })
test('mutations share CSRF recovery, retry only rejected stale tokens, and keep error status', async () => {
  let rotates = 0,
    opens = 0,
    expired = false,
    reject = 0
  const store = new Map<string, string>()
  const redirects = []
  Object.assign(globalThis, {
    sessionStorage: {
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    },
    location: { pathname: '/', replace: (s: string) => redirects.push(s) },
  })
  globalThis.fetch = async (url, init) => {
    assert.equal(init.credentials, 'same-origin')
    assert.equal(init.cache, 'no-store')
    assert.equal(init.method, 'POST')
    if (url === '/api/v1/auth/csrf') {
      assert.ok(!init.headers['X-CSRF-Token'])
      return json({ csrf_token: 'token' + ++rotates })
    }
    assert.equal(url, '/api/v1/archives/a/open')
    opens++
    if (reject) return json({ code: 'error' }, reject)
    if (expired && init.headers['X-CSRF-Token'] === 'token1')
      return json({ code: 'csrf_invalid' }, 403)
    assert.equal(init.headers['X-CSRF-Token'], 'token' + rotates)
    return json({})
  }
  await Promise.all([api.open('a'), api.open('a')])
  assert.equal(rotates, 1)
  assert.equal(opens, 2)
  expired = true
  await api.open('a')
  assert.equal(rotates, 2)
  assert.equal(store.get('qi.csrf_token'), 'token2')
  for (reject of [403, 409, 429, 401])
    await assert.rejects(api.open('a'), (e) => e instanceof ApiError && e.status === reject)
  assert.equal(rotates, 2)
  assert.equal(store.size, 0)
  assert.deepEqual(redirects, ['/login'])
})
