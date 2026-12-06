import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { normalizeThemePreference, resolveTheme } from '../src/theme/detect.ts'

test('only exact theme preferences are accepted, otherwise follow the system', () => {
  for (const raw of [undefined, null, true, {}, 'DARK', ' light', ''])
    assert.equal(normalizeThemePreference(raw), 'system')
  for (const theme of ['system', 'light', 'dark'] as const) {
    assert.equal(normalizeThemePreference(theme), theme)
    for (const dark of [true, false])
      assert.equal(
        resolveTheme(theme, dark),
        theme === 'system' ? (dark ? 'dark' : 'light') : theme,
      )
  }
})

test('saveCloudTheme merges each fresh snapshot and retries only conflicts, at most three times', async (t) => {
  const vite = await createServer({
    configFile: false,
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => vite.close())
  const { saveCloudTheme } = await vite.ssrLoadModule('/src/theme/index.tsx')
  let reads = 0,
    writes = 0,
    status = 409
  const base = () => ({
    reader_settings: { zoom: reads, fit: 'width' },
    ui_settings: {
      locale: reads % 2 ? 'en' : 'ja',
      browser: { perPage: reads },
      extra: reads,
      theme: 'light',
    },
    row_version: reads,
  })
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (url === '/api/v1/auth/csrf') return Response.json({ csrf_token: 'test' })
    assert.equal(url, '/api/v1/me/preferences')
    if (init.method === 'GET') {
      reads++
      return Response.json(base())
    }
    assert.equal(init.method, 'PUT')
    writes++
    assert.equal(reads, writes)
    const data = JSON.parse(String(init.body))
    assert.deepEqual(data, { ...base(), ui_settings: { ...base().ui_settings, theme: 'system' } })
    return writes === 4 ? Response.json(data) : Response.json({}, { status })
  })
  assert.equal((await saveCloudTheme('system')).row_version, 4)
  await assert.rejects(saveCloudTheme('system'), { status: 409 })
  assert.equal(writes, 8)
  status = 500
  await assert.rejects(saveCloudTheme('system'), { status: 500 })
  assert.equal(writes, 9)
})
