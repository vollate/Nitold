import test from 'node:test'
import assert from 'node:assert/strict'
import { admin, api, ApiError } from '../src/api/client.ts'
const json = (body: unknown, status = 200) => Response.json(body, { status })
const key = 'nitold.csrf_token'
const storage = () => {
  const map = new Map<string, string>()
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => map.set(k, v),
    removeItem: (k: string) => map.delete(k),
  }
}
test('mutations share CSRF recovery, retry only rejected stale tokens, and keep error status', async () => {
  let rotates = 0,
    opens = 0,
    expired = false,
    reject = 0
  const store = new Map<string, string>()
  const redirects = []
  Object.assign(globalThis, {
    localStorage: {
      getItem() {
        throw new Error('storage disabled')
      },
    },
    sessionStorage: {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    },
    location: {
      pathname: '/archives/atlas',
      search: '?page=9',
      hash: '#tag',
      replace: (s: string) => redirects.push(s),
    },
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
  assert.equal(store.get('nitold.csrf_token'), 'token2')
  for (reject of [403, 409, 429, 401])
    await assert.rejects(api.open('a'), (e) => e instanceof ApiError && e.status === reject)
  assert.equal(rotates, 2)
  assert.equal(store.size, 0)
  assert.deepEqual(redirects, ['/login?next=%2Farchives%2Fatlas%3Fpage%3D9%23tag'])
})

test('file and pasted manifests reach server validation without normalization', async () => {
  const store = storage()
  Object.assign(globalThis, { localStorage: store, sessionStorage: store })
  store.setItem(key, 'token')
  const manifestText = '{"name":"One", "name":"Two"}',
    entry_source = 'export default {}'
  let posts = 0
  globalThis.fetch = async (url, init) => {
    posts++
    assert.equal(url, '/api/v1/admin/plugins')
    assert.equal(init.headers['X-CSRF-Token'], 'token')
    assert.equal(init.headers['Content-Type'], 'application/json')
    assert.equal(
      await init.body.text(),
      `{"manifest":${manifestText},"entry_source":${JSON.stringify(entry_source)}}`,
    )
    return json({ code: 'invalid_request' }, 400)
  }
  await assert.rejects(admin.installPlugin({ manifestText, entry_source }), {
    status: 400,
    code: 'invalid_request',
  })
  await assert.rejects(admin.installPlugin({ manifestText: '{', entry_source }), SyntaxError)
  assert.equal(posts, 1)
})

test('separate tabs reuse login and peer rotations; logout clears both stores', async () => {
  const local = storage(),
    session = storage()
  Object.assign(globalThis, { localStorage: local, sessionStorage: session })
  const tab1 = (await import('../src/api/client.ts?login')).api
  let opens = 0
  globalThis.fetch = async (url, init) => {
    switch (url) {
      case '/api/v1/auth/login':
        return json({ csrf_token: 'login', user: {} })
      case '/api/v1/archives/a/open':
        if (++opens === 1) {
          assert.equal(init.headers['X-CSRF-Token'], 'login')
          local.setItem(key, 'peer') // rotation while the stale request was in flight
          return json({ code: 'csrf_invalid' }, 403)
        }
        assert.equal(init.headers['X-CSRF-Token'], 'peer')
        return json({})
      case '/api/v1/auth/logout':
        assert.equal(init.headers['X-CSRF-Token'], 'peer')
        return new Response(null, { status: 204 })
      default:
        assert.fail(`unexpected request: ${url}`)
    }
  }
  await tab1.login({ login: 'reader', password: 'test' })
  assert.equal(local.getItem(key), 'login')
  assert.equal(session.getItem(key), null)
  const tab2 = (await import('../src/api/client.ts?second')).api
  await tab2.open('a')
  assert.equal(opens, 2)
  session.setItem(key, 'legacy')
  await tab1.logout()
  assert.equal(local.getItem(key), null)
  assert.equal(session.getItem(key), null)
})

test('a failed peer-token retry permits exactly one recovery, even on persistent csrf_invalid', async () => {
  const local = storage()
  Object.assign(globalThis, { localStorage: local })
  const tab = (await import('../src/api/client.ts?bounded')).api
  local.setItem(key, 'old')
  let rotations = 0
  const attempts = []
  globalThis.fetch = async (url, init) => {
    if (url === '/api/v1/auth/csrf') {
      assert.equal(++rotations, 1)
      return json({ csrf_token: 'recovered' })
    }
    attempts.push(init.headers['X-CSRF-Token'])
    if (attempts.length === 1) local.setItem(key, 'peer')
    assert.ok(attempts.length <= 3)
    return json({ code: 'csrf_invalid' }, 403)
  }
  await assert.rejects(tab.open('a'), { status: 403, code: 'csrf_invalid' })
  assert.deepEqual(attempts, ['old', 'peer', 'recovered'])
  assert.equal(rotations, 1)
})

test('a tab still adopts a newer peer token after its own rotation when Web Locks are absent', async () => {
  const local = storage()
  Object.assign(globalThis, { localStorage: local })
  const tab = (await import('../src/api/client.ts?nolock-race')).api
  local.setItem(key, 'stale')
  let rotations = 0
  const attempts = []
  globalThis.fetch = async (url, init) => {
    if (url === '/api/v1/auth/csrf') {
      assert.equal(++rotations, 1)
      return json({ csrf_token: 'tab1-rotated' })
    }
    attempts.push(init.headers['X-CSRF-Token'])
    if (attempts.length === 1) return json({ code: 'csrf_invalid' }, 403)
    if (attempts.length === 2) {
      // Simulate a peer tab rotating concurrently on plain HTTP (no navigator.locks).
      local.setItem(key, 'tab2-rotated')
      return json({ code: 'csrf_invalid' }, 403)
    }
    assert.equal(init.headers['X-CSRF-Token'], 'tab2-rotated')
    return json({})
  }
  await tab.open('a')
  assert.deepEqual(attempts, ['stale', 'tab1-rotated', 'tab2-rotated'])
  assert.equal(rotations, 1)
})
