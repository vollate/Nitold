// Run against the production bundle with a local Chromium. Routes are fixtures;
// this checks the browser's network contract, not server ACL enforcement.
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { chromium } from 'playwright-core'
import { preview } from 'vite'
import { zhCN } from '../src/i18n/locales/zh-CN.ts'
import { ja } from '../src/i18n/locales/ja.ts'

async function setup(t, viewport, locale = 'zh-CN') {
  const server = await preview({ preview: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(() => server.close())
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  const browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      execFileSync('which', ['google-chrome'], { encoding: 'utf8' }).trim(),
  })
  t.after(() => browser.close())
  const context = await browser.newContext({ viewport, locale })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  return { origin, page }
}

async function assertNoHorizontalOverflow(page) {
  const { content, viewport } = await page.evaluate(() => ({
    content: document.documentElement.scrollWidth,
    viewport: document.documentElement.clientWidth,
  }))
  assert.ok(content <= viewport, `document width ${content} exceeds viewport ${viewport}`)
}

async function clickBackdrop(page, dialog) {
  const { x, y } = await dialog.boundingBox()
  assert.ok(x > 2 || y > 2, 'expected an exposed backdrop')
  await page.mouse.click(x > 2 ? x - 2 : x + 2, y > 2 ? y - 2 : y + 2)
}

async function openAccount(page) {
  await page.getByRole('banner').locator('.account-trigger').click()
  await page.locator('.account-menu:popover-open').waitFor()
}

const layoutViewports = [
  { width: 390, height: 844 },
  { width: 1280, height: 900 },
  { width: 1440, height: 900 },
]

async function checkResponsiveLayout(page) {
  const initial = page.viewportSize()
  for (const viewport of layoutViewports) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
  }
  await page.setViewportSize(initial)
}

async function checkPluginLayout(page) {
  const original = page.viewportSize()
  for (const vp of layoutViewports) {
    await page.setViewportSize(vp)
    await assertNoHorizontalOverflow(page)
    for (const el of await page.locator('dialog[open], .batch-bar').all())
      assert.ok(
        await el.evaluate((n) => n.scrollWidth <= n.clientWidth),
        `plugin surface overflows at ${vp.width}`,
      )
  }
  await page.setViewportSize(original)
}

const emptyPrefs = { reader_settings: {}, ui_settings: {}, row_version: 0 }

test('overview preserves the catalog query and shares paged thumbnails and cover changes with the reader', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const a = {
    id: 'atlas',
    library_id: 'lib',
    title: 'Night atlas',
    description: 'A guide to the sky.',
    created_at: '2024-01-02T00:00:00Z',
    format: 'zip',
    active_revision_id: 'r',
    page_count: 64,
    pages: [],
    labels: [{ id: 1, namespace: 'artist', name: 'Sky', normalized_key: 'artist:sky' }],
    can_manage: true,
    cover_page_no: null,
    read_status: 'in_progress',
    current_page: 4,
  }
  const progress = [],
    patches = []
  const patch = { title: 'Atlas of stars', addLabels: [{ namespace: 'topic', value: 'stars' }] }
  const run = {
    id: 'preview-run',
    archive_id: a.id,
    apply_status: 'preview',
    patch_diff: { before: { title: a.title }, patch },
  }
  const configsRequested = []
  const previewGate = Promise.withResolvers()
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="240" height="120"/>',
    }),
  )
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      path = new URL(req.url()).pathname.slice(7)
    let json = { items: [] }
    if (path === '/auth/me') json = { id: 'u', role: 'manager', name: 'Manager' }
    if (path === '/auth/csrf') json = { csrf_token: 'token' }
    if (path === '/me/preferences') json = emptyPrefs
    if (path === '/archives') json = { total: 1, items: [a] }
    if (path === '/plugins/configs') {
      configsRequested.push(new URL(req.url()).searchParams.get('library_id'))
      json = { items: [{ id: 'tagger', library_id: 'lib', name: 'Tagger', enabled: true }] }
    }
    if (path === '/plugins/runs' && req.method() === 'POST') {
      assert.deepEqual(req.postDataJSON(), { config_id: 'tagger', archive_id: a.id, dry_run: true })
      return previewGate.promise.then(() => r.fulfill({ json: run }))
    }
    if (path === '/plugins/runs/preview-run/apply') {
      assert.equal(req.method(), 'POST')
      a.title = patch.title
      json = { ...run, apply_status: 'applied' }
    }
    if (path === '/archives/atlas') {
      if (req.method() === 'PATCH') {
        assert.equal(req.headers()['x-csrf-token'], 'token')
        patches.push(req.postDataJSON())
        a.cover_page_no = req.postDataJSON().cover_page_no
      }
      json = a
    }
    if (path.endsWith('/open'))
      json = {
        archive_id: a.id,
        revision_id: 'r',
        current_page: progress.at(-1) ?? 4,
        read_status: 'in_progress',
        row_version: 1,
      }
    if (path.endsWith('/progress')) {
      progress.push(req.postDataJSON().current_page)
      json = { ...req.postDataJSON(), read_status: 'in_progress', row_version: 2 }
    }
    return r.fulfill({ json })
  })
  await page.goto(origin + '/?q=atlas')
  await page.getByRole('link', { name: a.title, exact: true }).click()
  assert.equal(new URL(page.url()).pathname, '/archives/atlas')
  await page.getByRole('heading', { name: 'Night atlas' }).waitFor()
  assert.equal(
    await page.getByRole('link', { name: 'Continue reading' }).getAttribute('href'),
    '/read/atlas',
  )
  assert.equal(
    await page.getByRole('link', { name: 'Sky', exact: true }).getAttribute('href'),
    '/?q=artist%3Asky',
  )
  await page.getByRole('button', { name: 'Run plugin' }).click()
  const pluginDialog = page.getByRole('dialog', { name: 'Run plugin' })
  await clickBackdrop(page, pluginDialog)
  await pluginDialog.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Run plugin' }).click()
  await pluginDialog.getByRole('button', { name: 'Preview (Dry run)' }).click()
  await pluginDialog.locator('fieldset:disabled').waitFor()
  await clickBackdrop(page, pluginDialog)
  assert.ok(await pluginDialog.isVisible(), 'a pending mutation must keep the dialog open')
  previewGate.resolve()
  await pluginDialog.getByText('+ topic:stars', { exact: true }).waitFor()
  await pluginDialog.getByText('Atlas of stars', { exact: true }).waitFor()
  assert.ok(configsRequested.every((id) => id === a.library_id))
  await checkPluginLayout(page)
  await pluginDialog.getByRole('button', { name: 'Apply changes' }).click()
  await page.getByRole('heading', { name: 'Atlas of stars' }).waitFor()
  assert.equal(await page.locator('.page-grid img').count(), 30)
  assert.equal(await page.locator('.page-grid img').first().getAttribute('loading'), 'lazy')
  const tile = (n) =>
    page.locator('.page-tile').filter({ has: page.getByLabel(`Page ${n}`, { exact: true }) })
  await tile(1).getByText('Cover', { exact: true }).waitFor()
  await checkResponsiveLayout(page)
  await page.getByRole('button', { name: 'Next page' }).click()
  await tile(32).getByRole('button', { name: 'Set as cover' }).click()
  await tile(32).getByText('Cover', { exact: true }).waitFor()
  assert.match(await page.locator('.hero-cover').getAttribute('src'), /[?&]v=32$/)
  const saved = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await tile(32).getByRole('link').click()
  await saved
  assert.equal(progress[0], 32)
  assert.equal(new URL(page.url()).search, '')
  const range = page.getByRole('slider')
  assert.equal(await range.inputValue(), '32')
  await range.press('o')
  assert.equal(await page.getByRole('dialog').count(), 0)
  await range.blur()
  await page.keyboard.press('Shift+O')
  const dialog = page.getByRole('dialog', { name: 'Overview' })
  await dialog.waitFor()
  assert.equal(
    await dialog.locator('.page-thumb[aria-current="page"]').getAttribute('aria-label'),
    'Page 32',
  )
  for (const viewport of layoutViewports) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth))
    const frame = await dialog.locator('.page-thumb').first().boundingBox()
    assert.ok(Math.abs((frame.width * 4) / 3 - frame.height) < 1, 'expected a 3:4 thumbnail frame')
  }
  await dialog.getByRole('button', { name: '3', exact: true }).click()
  assert.equal(await dialog.locator('.page-thumb').count(), 4)
  await tile(64).getByRole('button', { name: 'Set as cover' }).click()
  await tile(64).getByText('Cover', { exact: true }).waitFor()
  assert.deepEqual(patches, [{ cover_page_no: 32 }, { cover_page_no: 64 }])
  await tile(64).getByRole('button', { name: 'Page 64' }).click()
  await dialog.waitFor({ state: 'detached' })
  assert.equal(await range.inputValue(), '64')
  const headerOverview = page.locator('.reader-head').getByRole('button', { name: 'Overview (O)' })
  assert.match(await headerOverview.innerText(), /\bOverview\b/)
  await checkResponsiveLayout(page)
  await headerOverview.click()
  await dialog.waitFor()
  await clickBackdrop(page, dialog)
  await dialog.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  const drawer = page.locator('dialog.drawer')
  await drawer.waitFor()
  for (const viewport of layoutViewports) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
    assert.ok(await drawer.evaluate((el) => el.scrollWidth <= el.clientWidth))
  }
  await clickBackdrop(page, drawer)
  await drawer.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  await drawer.getByRole('button', { name: 'Page thumbnails' }).click()
  await drawer.waitFor({ state: 'detached' })
  assert.equal(
    await dialog.getByRole('button', { name: 'Page 64' }).getAttribute('aria-current'),
    'page',
  )
  const lastSave = page.waitForResponse(
    (r) => r.url().endsWith('/progress') && r.request().postDataJSON().current_page === 63,
  )
  await dialog.getByRole('button', { name: 'Page 63' }).click()
  await dialog.waitFor({ state: 'detached' })
  assert.equal(await range.inputValue(), '63')
  await lastSave
  await page.reload()
  await page.locator('.reader-head').waitFor()
  assert.equal(
    await range.inputValue(),
    '63',
    'reload should resume cloud progress, not the thumbnail jump',
  )
  await page.getByRole('link', { name: '← Overview' }).click()
  await page.waitForURL(origin + '/archives/atlas')
  await page.getByRole('link', { name: 'Back to library' }).click()
  assert.equal(new URL(page.url()).searchParams.get('q'), 'atlas')
  a.can_manage = false
  const requestsBefore = configsRequested.length
  await page.goto(origin + '/archives/atlas')
  await tile(1).waitFor()
  assert.equal(await page.getByRole('button', { name: 'Set as cover' }).count(), 0)
  assert.equal(await page.getByRole('button', { name: 'Run plugin' }).count(), 0)
  assert.equal(configsRequested.length, requestsBefore)
  await page.getByRole('link', { name: 'Sky', exact: true }).click()
  assert.equal(new URL(page.url()).searchParams.get('q'), 'artist:sky')
})

test('catalog restores cached pages on return but scrolls to results on explicit pagination', async (t) => {
  const { origin, page } = await setup(t, { width: 780, height: 700 }, 'en')
  const catalog = origin + '/?limit=24&q=sky&offset=0'
  const books = Array.from({ length: 48 }, (_, n) => ({
    id: String(n),
    title: 'Atlas ' + n,
    format: 'zip',
    library_id: 'l',
    labels: [],
    pages: [],
    page_count: 10,
    active_revision_id: 'r',
    created_at: '2024-01-01',
    read_status: 'unread',
  }))
  const offsets = []
  const openGate = Promise.withResolvers()
  let revision = 'old',
    opens = 0,
    failPrefs = false
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg"/>' }),
  )
  await page.route('**/api/v1/**', async (r) => {
    const url = new URL(r.request().url()),
      path = url.pathname.slice(7)
    let json = { items: [] }
    if (path === '/auth/me') json = { id: 'u', role: 'user' }
    if (path === '/auth/csrf') json = { csrf_token: 'token' }
    if (path === '/me/preferences') {
      if (failPrefs) return r.fulfill({ status: 503, json: {} })
      json = emptyPrefs
    }
    if (path === '/archives') {
      const off = Number(url.searchParams.get('offset'))
      offsets.push(off)
      json = { total: books.length, items: books.slice(off, off + 24) }
    }
    if (/^\/archives\/\d+$/.test(path)) json = books[Number(path.split('/').pop())]
    if (path.endsWith('/open')) {
      opens++
      await openGate.promise
      json = { revision_id: revision, current_page: 1, read_status: 'unread', row_version: 1 }
    }
    return r.fulfill({ json })
  })
  await page.goto(catalog)
  const card = page.locator('article[data-id="17"]')
  const scrollTo = async (link) => {
    await link.evaluate((el) => el.scrollIntoView({ block: 'center' }))
    const y = await page.evaluate(() => window.scrollY)
    assert.ok(y > 100)
    return y
  }
  const title = card.locator('.book-title')
  const y = await scrollTo(title)
  await title.click()
  await page.getByRole('heading', { name: 'Atlas 17' }).waitFor()
  assert.equal(opens, 0, 'inspecting a title must not open it for reading')
  const read = page.locator('.overview-hero a.primary')
  const back = page.getByRole('link', { name: '← Overview' })
  // Hold open: detail and preferences must both start independently of its result.
  await Promise.all([
    page.waitForRequest('**/api/v1/archives/17'),
    page.waitForRequest('**/api/v1/me/preferences'),
    page.waitForRequest('**/api/v1/archives/17/open'),
    read.click(),
  ])
  assert.equal(await back.getAttribute('href'), '/archives/17')
  openGate.resolve()
  await page.getByRole('alert').waitFor() // mismatched revision
  assert.equal(await back.getAttribute('href'), '/archives/17')
  revision = 'r'
  failPrefs = true
  await page.getByRole('button', { name: 'Retry' }).click()
  await page.getByRole('slider').waitFor()
  await page.getByRole('alert').waitFor() // preferences failure doesn't prevent reading
  await page.keyboard.press('Escape')
  await page.waitForURL(origin + '/archives/17')
  await page.goBack() // Escape pushed Overview instead of replacing Reader
  await back.click()
  await page.getByRole('link', { name: 'Back to library' }).click()
  await page.waitForURL(catalog)
  await page.waitForFunction((y) => window.scrollY === y, y)
  assert.deepEqual(offsets, [0])
  const cover = card.locator('a.cover')
  const coverY = await scrollTo(cover)
  await cover.click()
  await page.getByRole('slider').waitFor()
  await page.locator('.reader-head').getByRole('link', { name: 'Library' }).click()
  await page.waitForFunction((y) => window.scrollY === y, coverY)
  assert.deepEqual(offsets, [0])

  const bottom = page.locator('.pager-bottom')
  for (const n of [2, 1]) {
    await bottom.getByRole('button', { name: String(n), exact: true }).click()
    await bottom
      .locator(`[aria-current="page"]`)
      .filter({ hasText: String(n) })
      .waitFor()
    await page.waitForFunction(
      () => Math.abs(document.querySelector('.catalog-results').getBoundingClientRect().top) < 1,
    )
  }
  assert.deepEqual(offsets, [0, 24])
})

test('reader advances through the catalog, flushing a final spread and preserving the catalog page', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const books = ['a', 'b', 'c'].map((id, i) => ({
    id,
    library_id: 'lib',
    title: `Work ${id}`,
    format: 'zip',
    active_revision_id: 'r',
    page_count: i ? 1 : 5,
    created_at: '2024-01-01',
    labels: [],
    pages: Array.from({ length: i ? 1 : 5 }, (_, n) => ({
      page_no: n + 1,
      width: 200,
      height: 100,
    })),
  }))
  const offsets = [],
    events = []
  let prefs = { ...emptyPrefs, reader_settings: { mode: 'double' } }
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg"/>' }),
  )
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      url = new URL(req.url()),
      path = url.pathname.slice(7)
    let json = { items: [] }
    if (path === '/auth/me') json = { id: 'u', role: 'user' }
    if (path === '/auth/csrf') json = { csrf_token: 'token' }
    if (path === '/me/preferences') {
      if (req.method() === 'PUT')
        prefs = { ...req.postDataJSON(), row_version: prefs.row_version + 1 }
      json = prefs
    }
    if (path === '/archives') {
      const offset = Number(url.searchParams.get('offset'))
      offsets.push(offset)
      json = { total: 3, items: books.slice(offset, offset + 2) }
    }
    const book = books.find((a) => path.split('/')[2] === a.id)
    if (book) {
      json = book
      if (path.endsWith('/open')) {
        events.push(`open ${book.id}`)
        json = {
          archive_id: book.id,
          revision_id: 'r',
          current_page: 1,
          read_status: 'in_progress',
          row_version: 1,
        }
      }
      if (path.endsWith('/progress')) {
        events.push(`save ${book.id}:${req.postDataJSON().current_page}`)
        json = { ...req.postDataJSON(), read_status: 'read', row_version: 2 }
      }
    }
    return r.fulfill({ json })
  })
  // A direct reader link on an early page does not trigger any catalog lookup.
  await page.goto(origin + '/read/a')
  await page.getByRole('heading', { name: 'Work a' }).waitFor()
  assert.deepEqual(offsets, [])
  await page.goto(origin + '/?sort=title&limit=2')
  await page.getByRole('link', { name: 'Read Work a', exact: true }).click()
  await page.getByRole('slider').waitFor()
  await page.locator('.zone.left').click() // RTL: turn to spread 2–3
  await page.keyboard.press('ArrowLeft') // final spread 4–5
  await page.getByRole('button', { name: 'Next work: Work b' }).waitFor()
  assert.equal(await page.getByRole('slider').inputValue(), '4')
  assert.deepEqual(offsets, [0])
  await page.keyboard.press('ArrowLeft')
  const next = page.getByRole('button', { name: 'Next work: Work c' })
  await next.waitFor()
  assert.equal(new URL(page.url()).pathname, '/read/b')
  assert.deepEqual(events.slice(-2), ['save a:5', 'open b'])
  assert.deepEqual(offsets, [0, 2])
  await next.click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
  const library = page.locator('.reader-head a')
  const back = new URL(await library.getAttribute('href'), origin)
  assert.deepEqual(Object.fromEntries(back.searchParams), {
    sort: 'title',
    limit: '2',
    offset: '2',
  })
  const footerNext = page.locator('.reader-nav button').last()
  await page.waitForSelector('.reader-nav button:last-child:disabled')
  assert.ok(await footerNext.isDisabled())
  await page.keyboard.press('Space')
  await page
    .getByRole('status')
    .getByText(/End of list/)
    .waitFor()
  assert.deepEqual(offsets, [0, 2])

  // Advancing pushed history. The previous book also offers the next work at the end of its strip.
  await page.goBack()
  await next.waitFor()
  await page.getByLabel('Reading mode').selectOption('webtoon')
  const end = page.locator('.webtoon-end')
  await end.getByRole('button', { name: 'Next work: Work c' }).click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
  await end.getByText('End of list').waitFor()
  await end.getByRole('link', { name: 'Library' }).click()
  assert.equal(page.url(), back.href)
})

test('admin installs and configures a plugin, rotates a write-only secret and applies a preview', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const example = (name) =>
    readFileSync(new URL('../../sdk/plugin/examples/title-tagger/' + name, import.meta.url), 'utf8')
  const manifest = JSON.parse(example('plugin.json')),
    source = example('index.js')
  manifest.secretsSchema = { type: 'object', properties: { token: { type: 'string' } } }
  manifest.capabilities.http = { domains: ['api.example.org'], methods: ['GET'] }
  const pkg = {
    id: 'pkg',
    display_name: manifest.name,
    version: manifest.version,
    plugin_key: manifest.id,
    manifest,
  }
  const runtime = { enabled: true, dev_dir_configured: true, mode: 'local', deno_available: true }
  const longUrl = 'https://example.org/' + 'example'.repeat(28)
  const run = {
    id: 'run',
    archive_id: 'atlas',
    config_id: 'config',
    started_at: '2025-05-22T10:00:00Z',
    status: 'succeeded',
    apply_status: 'preview',
    patch_diff: {
      before: { title: 'Old title' },
      patch: {
        title: 'New title',
        sourceUrl: longUrl,
        addLabels: [{ namespace: 'topic', value: 'sky' }],
        removeLabels: [{ namespace: 'topic', value: 'old' }],
      },
    },
  }
  let packages = [],
    configs = [],
    secrets = [],
    role = 'admin',
    syncs = 0
  const password = 'fixture-not-for-display'
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      key = req.method() + ' ' + new URL(req.url()).pathname.slice(7)
    const json = (data, status = 200) => r.fulfill({ status, json: data })
    switch (key) {
      case 'GET /auth/me':
        return json({ id: 'u', role, name: 'User' })
      case 'POST /auth/csrf':
        return json({ csrf_token: 'token' })
      case 'GET /me/preferences':
        return json(emptyPrefs)
      case 'GET /admin/plugins':
        return json({ runtime, items: packages, dev_items: [{ dev_dir_name: 'tagger', manifest }] })
      case 'POST /admin/plugins': {
        const body = req.postDataJSON()
        if ('dev_dir_name' in body) {
          assert.deepEqual(body, { dev_dir_name: 'tagger' })
          syncs++
        } else assert.deepEqual(body, { manifest, entry_source: source })
        packages = [pkg]
        return json(pkg, 201)
      }
      case 'GET /admin/plugin-configs':
        return json({ items: configs })
      case 'POST /admin/plugin-configs': {
        const data = req.postDataJSON()
        assert.deepEqual(data, {
          plugin_id: pkg.id,
          name: 'Catalog tagger',
          library_id: null,
          config: { strict: true },
          enabled: true,
          grants: {
            http: { domains: ['api.example.org'], methods: ['GET'] },
            'metadata.write': ['title'],
            'archive.read': [],
            'labels.write': { add: false, remove: false, namespaces: [] },
          },
        })
        configs = [{ ...data, id: 'config', row_version: 1 }]
        return json(configs[0], 201)
      }
      case 'PATCH /admin/plugin-configs/config': {
        const body = req.postDataJSON()
        assert.equal(body.row_version, configs[0].row_version)
        if (body.row_version === 1) assert.deepEqual(body, { row_version: 1, enabled: false })
        else {
          assert.equal(body.name, 'Daily tagger')
          assert.deepEqual(body.grants, configs[0].grants)
          assert.deepEqual(body.config, { strict: true })
          assert.ok(!('library_id' in body || 'plugin_id' in body))
        }
        Object.assign(configs[0], body, { row_version: body.row_version + 1 })
        return json(configs[0])
      }
      case 'DELETE /admin/plugin-configs/config':
        configs = []
        secrets = []
        return r.fulfill({ status: 204 })
      case 'GET /admin/plugin-configs/config/secrets':
        return json({ items: secrets })
      case 'DELETE /admin/plugin-configs/config/secrets/token':
        secrets[0].revoked_at = new Date().toISOString()
        return r.fulfill({ status: 204 })
      case 'PUT /admin/plugin-configs/config/secrets/token': {
        assert.deepEqual(req.postDataJSON(), { value: password })
        secrets = [
          {
            secret_name: 'token',
            rotated_at: new Date().toISOString(),
            row_version: (secrets[0]?.row_version ?? 0) + 1,
            revoked_at: null,
          },
        ]
        return r.fulfill({ status: 204 })
      }
      case 'GET /plugins/runs':
        return json({ items: secrets.length ? [run] : [] })
      case 'POST /plugins/runs/run/apply':
        run.apply_status = 'applied'
        return json(run)
      default:
        return json({ items: [] })
    }
  })
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const dialog = page.getByRole('dialog')
  await page.goto(origin + '/admin')
  await button('Plugins').click()
  await page.getByRole('heading', { name: 'Runtime status' }).waitFor()
  await page.getByText('Local Deno', { exact: true }).waitFor()
  await button('+ Install plugin').click()
  await dialog.getByLabel('index.js', { exact: true }).fill(source)
  await dialog.getByLabel('plugin.json', { exact: true }).fill('{')
  await button('Install plugin', dialog).click()
  await dialog.getByRole('alert').getByText('Enter a valid JSON object.').waitFor()
  await dialog.getByLabel('Choose plugin.json').setInputFiles({
    name: 'plugin.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(manifest)),
  })
  await checkPluginLayout(page)
  await button('Install plugin', dialog).click()
  await dialog.waitFor({ state: 'detached' })
  await page.getByText(manifest.id, { exact: true }).waitFor()
  await button('Load / Sync').click()
  await button('+ New configuration').click()
  await dialog.getByLabel('Name', { exact: true }).fill('Catalog tagger')
  await dialog.getByLabel('Enabled').check()
  for (const name of ['api.example.org', 'GET', 'title'])
    await dialog.getByRole('checkbox', { name, exact: true }).check()
  await dialog.getByLabel('Configuration JSON').fill('{"strict":true}')
  await checkPluginLayout(page)
  await button('Save', dialog).click()
  await page.getByRole('heading', { name: 'Catalog tagger' }).waitFor()
  assert.equal(syncs, 1)
  await button('Secrets').click()
  const input = dialog.getByLabel('token')
  assert.equal(await input.getAttribute('type'), 'password')
  for (const [label, version] of [
    ['Save', 1],
    ['Rotate', 2],
  ]) {
    await input.fill(password)
    await button(label, dialog).click()
    await dialog.getByText(new RegExp(`v${version} · Rotated`)).waitFor()
    assert.equal(await input.inputValue(), '')
    assert.ok(!(await page.content()).includes(password))
  }
  await checkPluginLayout(page)
  await button('Close', dialog).click()
  await page.reload()
  await page.getByText('+ topic:sky').waitFor()
  await page.getByText('− topic:old').waitFor()
  await page.getByText(longUrl).waitFor()
  await checkPluginLayout(page)
  await button('Apply changes').click()
  await page.getByText('Applied', { exact: true }).waitFor()
  await button('Disable').click()
  await button('Enable').waitFor()
  await button('Edit').click()
  await dialog.getByLabel('Name', { exact: true }).fill('Daily tagger')
  await button('Save', dialog).click()
  await page.getByRole('heading', { name: 'Daily tagger' }).waitFor()
  await button('Secrets').click()
  await button('Revoke', dialog).click()
  await dialog.getByText(/Revoked /).waitFor()
  await button('Close', dialog).click()
  await button('Delete').click()
  assert.equal(configs.length, 1)
  await button('Delete', dialog).click()
  await page.getByText('No configurations yet.').waitFor()
  runtime.enabled = false
  runtime.mode = 'sidecar'
  await page.reload()
  await page.getByText('PLUGINS_ENABLED=true', { exact: true }).waitFor()
  await page.getByText('Sidecar socket', { exact: true }).waitFor()
  await checkPluginLayout(page)
  role = 'manager'
  await page.reload()
  await page.getByRole('heading', { name: 'Library workspace' }).waitFor()
  assert.equal(await button('Plugins').count(), 0)
})

test('admin can inspect, diagnose and reload TLS without uploading a key', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  let role = 'admin',
    attempts = 0
  const tls = {
    enabled: true,
    cert_file: '/certs/' + 'long-path'.repeat(22) + '/chain.pem',
    key_file: '/certs/key.pem',
    subject: 'CN=initial',
    issuer: 'CN=issuer',
    dns_names: ['reader.test'],
    ip_addresses: ['127.0.0.1'],
    not_before: '2020-01-01T00:00:00Z',
    not_after: new Date(Date.now() + 86400000).toISOString(),
    loaded_at: new Date().toISOString(),
    last_error: '',
  }
  const status = {
    http_addr: ':8443',
    public_base_url: 'https://reader.test',
    allowed_origins: ['https://reader.test:8443'],
    cookie_secure: true,
    tls,
  }
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      path = new URL(req.url()).pathname.slice(7)
    let json = { items: [] }
    if (path === '/auth/me') json = { role, id: 'user', name: 'User' }
    if (path === '/me/preferences') json = emptyPrefs
    if (path === '/auth/csrf') json = { csrf_token: 'token' }
    if (path === '/admin/system') json = status
    if (path === '/admin/system/tls-reload') {
      assert.equal(req.method(), 'POST')
      assert.equal(req.headers()['x-csrf-token'], 'token')
      if (++attempts === 1) {
        tls.last_error = 'No PEM data'
        return r.fulfill({ status: 503, json: { code: 'tls_reload_failed' } })
      }
      Object.assign(tls, { subject: 'CN=renewed', last_error: '' })
      json = { tls }
    }
    return r.fulfill({ json })
  })
  const tab = page.getByRole('button', { name: 'System & TLS' }),
    reload = page.getByRole('button', { name: 'Reload certificate' })
  await page.goto(origin + '/admin')
  await tab.click()
  await page.getByText('CN=initial').waitFor()
  await page.getByText(tls.cert_file).waitFor()
  await page.getByText(status.allowed_origins[0]).waitFor()
  assert.equal(await page.locator('.system-warn time').count(), 1)
  await checkResponsiveLayout(page)
  await reload.click()
  await page.getByRole('alert').filter({ hasText: 'No PEM data' }).waitFor()
  await page.getByText('CN=initial').waitFor()
  await reload.click()
  await page.getByText('CN=renewed').waitFor()
  assert.equal(await page.getByRole('alert').count(), 0)
  status.tls = { enabled: false }
  await page.reload()
  await tab.click()
  await page.getByText('Disabled (HTTP)').waitFor()
  await page.getByText(/TLS_CERT_FILE.*TLS_KEY_FILE.*COOKIE_SECURE=true/).waitFor()
  assert.equal(await reload.count(), 0)
  await checkResponsiveLayout(page)
  role = 'manager'
  await page.reload()
  await page.getByRole('heading', { name: 'Library workspace' }).waitFor()
  assert.equal(await tab.count(), 0)
})

test('two tabs share a login, send concurrent writes and coalesce stale-token recovery', async (t) => {
  const { origin, page } = await setup(t, { width: 1280, height: 900 })
  const context = page.context()
  const user = { id: 'u', name: 'Manager', login: 'manager', role: 'manager', status: 'active' }
  let token = 'login-token',
    rotations = 0,
    accepted = 0
  await context.route('**/api/v1/**', async (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice(7)
    if (path === '/auth/login')
      return route.fulfill({
        headers: { 'Set-Cookie': 'nitold_session=test; Path=/; HttpOnly; SameSite=Lax' },
        json: { user, csrf_token: token },
      })
    if ((await req.headerValue('cookie')) !== 'nitold_session=test')
      return route.fulfill({ status: 401, json: { code: 'unauthorized' } })
    if (path === '/auth/me') return route.fulfill({ json: user })
    if (path === '/auth/csrf') {
      token = 'rotated-' + ++rotations
      return route.fulfill({ json: { csrf_token: token } })
    }
    if (path === '/libraries/lib/scan') {
      if (req.headers()['x-csrf-token'] !== token)
        return route.fulfill({ status: 403, json: { code: 'csrf_invalid' } })
      accepted++
      return route.fulfill({ json: { discovered: 0, failed: 0, errors: [] } })
    }
    if (path === '/libraries')
      return route.fulfill({ json: { items: [{ id: 'lib', name: 'Lib', can_manage: true }] } })
    if (path === '/me/preferences') return route.fulfill({ json: emptyPrefs })
    return route.fulfill({ json: { items: [], total: 0 } })
  })
  await page.goto(origin + '/login')
  await page.getByLabel('账号').fill('manager')
  await page.getByLabel('密码').fill('secret')
  await page.getByRole('button', { name: '登录书库' }).click()
  await page.getByRole('link', { name: '控制台' }).click()
  const second = await context.newPage()
  await second.goto(origin + '/admin')
  const write = async (tab) => {
    const done = tab.waitForResponse((r) => r.url().endsWith('/libraries/lib/scan') && r.ok())
    await tab.getByRole('button', { name: '触发扫描' }).click()
    await done
  }
  await Promise.all([write(page), write(second)])
  assert.equal(accepted, 2)
  assert.equal(rotations, 0)
  token = 'expired-on-server'
  await Promise.all([write(page), write(second)])
  assert.equal(accepted, 4)
  assert.equal(rotations, 1)
})

test('mobile catalog → reader → cloud save → edit → manager workspace', async (t) => {
  const { origin, page } = await setup(t, { width: 390, height: 844 })
  const errors = [],
    calls = [],
    pages = new Set(),
    writes = []
  page.on('pageerror', (e) => errors.push(e.message))
  const lib = {
    id: 'lib',
    name: '私人书库',
    root_path: 'comics',
    can_manage: true,
    archive_count: 1,
    default_label_visible: true,
  }
  const user = { id: 'u', name: '编辑', login: 'editor', role: 'manager', status: 'active' }
  const untag = { id: 1, namespace: '', name: 'untag', normalized_key: ':untag', is_system: true }
  const tagged = {
    id: 2,
    namespace: 'artist',
    name: 'alice',
    normalized_key: 'artist:alice',
    is_system: false,
  }
  const a = {
    id: 'a',
    title: '星图',
    library_id: 'lib',
    page_count: 10,
    active_revision_id: 'r',
    cover_page_no: 1,
    can_manage: true,
    format: 'zip',
    description: '',
    source_url: null,
    row_version: 1,
    is_new: true,
    labels: [untag],
    current_page: 2,
    furthest_page: 2,
    read_status: 'in_progress',
    pages: [],
  }
  let version = 7,
    inShelf = true
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice('/api/v1'.length),
      verb = req.method(),
      key = verb + ' ' + path
    calls.push(key)
    if (verb !== 'GET' && path !== '/auth/csrf' && req.headers()['x-csrf-token'] !== 'token')
      return route.fulfill({ status: 403, json: { code: 'csrf_invalid' } })
    let json
    switch (key) {
      case 'GET /auth/me':
        json = user
        break
      case 'POST /auth/csrf':
        json = { csrf_token: 'token' }
        break
      case 'GET /me/preferences':
        json = emptyPrefs
        break
      case 'GET /libraries':
        json = { items: [lib] }
        break
      case 'GET /archives':
        json = { total: 1, items: [a] }
        break
      case 'GET /labels':
        json = { items: [...a.labels.map((l) => ({ ...l, archive_count: 1 }))] }
        break
      case 'GET /categories':
        json = {
          items: [{ id: 's', library_id: lib.id, can_edit: true, kind: 'static', name: 'Shelf' }],
        }
        break
      case 'POST /categories/memberships':
        assert.deepEqual(req.postDataJSON(), { archive_ids: ['a'] })
        json = { counts: inShelf ? { s: 1 } : {} }
        break
      case 'POST /categories/s/archives/remove':
        assert.deepEqual(req.postDataJSON(), { archive_ids: ['a'] })
        inShelf = false
        json = { removed: 1 }
        break
      case 'GET /archives/a':
        json = a
        break
      case 'PATCH /archives/a':
        writes.push(req.postDataJSON())
        if (req.postDataJSON().title) a.title = req.postDataJSON().title
        if (req.postDataJSON().add_labels) a.labels = [tagged]
        json = a
        break
      case 'POST /archives/a/open':
        a.is_new = false
        json = {
          archive_id: 'a',
          revision_id: 'r',
          current_page: a.current_page,
          furthest_page: a.furthest_page,
          read_status: a.read_status,
          is_new: false,
          continuity: 'native',
          row_version: version,
        }
        break
      case 'PUT /archives/a/progress': {
        const p = req.postDataJSON()
        writes.push(p)
        a.current_page = p.current_page
        a.furthest_page = Math.max(a.furthest_page, p.current_page)
        json = {
          ...p,
          read_status: a.read_status,
          furthest_page: a.furthest_page,
          row_version: ++version,
        }
        break
      }
      case 'GET /jobs':
        json = { items: [] }
        break
      case 'POST /libraries/lib/scan':
        json = {
          library_id: 'lib',
          created: 1,
          updated: 0,
          skipped: 0,
          discovered: 1,
          failed: 0,
          errors: [],
        }
        break
      default:
        errors.push('unexpected: ' + key)
        return route.fulfill({ status: 404, json: { code: 'not_found' } })
    }
    return route.fulfill({ json })
  })
  await page.route('**/media/v1/**', (route) => {
    const match = route
      .request()
      .url()
      .match(/pages\/(\d+)\?/)
    if (match) pages.add(+match[1])
    return route.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="100" height="200"/>',
    })
  })
  await page.goto(origin)
  await page.getByText('新书', { exact: true }).waitFor()
  await page.getByRole('link', { name: '阅读《星图》' }).click()
  await page.getByAltText('第 2 页', { exact: true }).waitFor()
  await page.waitForLoadState('networkidle')
  const canvas = page.locator('.canvas')
  const frame = await canvas.boundingBox()
  const center = () => page.mouse.click(frame.x + frame.width / 2, frame.y + frame.height / 2)
  const chrome = page.locator('.reader-head, .reader-options, .reader-foot')
  assert.equal(await chrome.count(), 3)
  await center()
  await page.locator('.reader-foot').waitFor({ state: 'hidden' })
  assert.equal(await chrome.filter({ visible: true }).count(), 0)
  assert.equal((await canvas.boundingBox()).height, 844)
  await center()
  await page.locator('.reader-foot').waitFor()
  assert.equal(await chrome.filter({ visible: true }).count(), 3)
  await center()
  await page.locator('.reader-foot').waitFor({ state: 'hidden' })
  await page.keyboard.press('Escape')
  await page.locator('.reader-foot').waitFor()
  assert.deepEqual([...pages].sort(), [1, 2, 3, 4, 5])
  assert.deepEqual(writes, [])
  await page.keyboard.press('ArrowLeft')
  await page.getByAltText('第 3 页', { exact: true }).waitFor()
  await page.getByText('已同步', { exact: true }).waitFor()
  assert.deepEqual(writes[0], { revision_id: 'r', row_version: 7, current_page: 3 })
  await page.keyboard.press('i')
  const drawerLocale = page.getByRole('dialog').locator('.locale-switcher')
  await assertSwitcherFits(drawerLocale)
  await page.setViewportSize({ width: 1280, height: 900 })
  await assertSwitcherFits(drawerLocale)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('dialog').getByRole('button', { name: '加入分类' }).click()
  await page.getByRole('checkbox', { name: 'Shelf', checked: true }).click()
  await page.getByRole('checkbox', { name: 'Shelf', checked: false }).waitFor()
  assert.equal(inShelf, false)
  await page.keyboard.press('Escape')
  await page.getByLabel('添加标签').fill('artist:alice')
  await page.getByRole('button', { name: '添加', exact: true }).click()
  await page.getByText('artist:alice', { exact: false }).first().waitFor()
  assert.equal(await page.getByText(':untag', { exact: true }).count(), 0)
  assert.deepEqual(writes.at(-1), { add_labels: ['artist:alice'] })
  await page.getByRole('button', { name: '关闭 ×' }).click()
  await page.getByRole('link', { name: '← 书库' }).click()
  const card = page.getByRole('article')
  const cardHeight = await card.evaluate((el) => el.offsetHeight)
  await card.getByRole('button', { name: '重命名「星图」' }).click()
  await card.getByRole('dialog').getByLabel('标题').fill('新星图')
  assert.equal(await card.evaluate((el) => el.offsetHeight), cardHeight)
  await checkResponsiveLayout(page)
  await card.getByRole('button', { name: '保存', exact: true }).click()
  await card.getByRole('link', { name: '新星图', exact: true }).waitFor()
  assert.deepEqual(writes.at(-1), { title: '新星图' })
  await openAccount(page)
  await page.getByRole('link', { name: '控制台' }).click()
  await page.getByRole('button', { name: '触发扫描' }).click()
  await page.getByText('扫描摘要').waitFor()
  await checkResponsiveLayout(page)
  await page.getByRole('link', { name: '整理未打标签作品' }).click()
  assert.equal(await page.getByRole('searchbox').inputValue(), 'untag')
  assert.equal(await page.getByLabel('选择书库').inputValue(), 'lib')
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
  assert.equal(calls.filter((v) => v === 'POST /auth/csrf').length, 1)
  assert.deepEqual(errors, [])
})

test('invite registration, login and scoped admin label ACL operations', async (t) => {
  const { origin, page } = await setup(t, { width: 1280, height: 900 }),
    errors = [],
    written = []
  page.on('pageerror', (e) => errors.push(e.message))
  const user = { id: 'u', name: '管理员', login: 'librarian', role: 'admin', status: 'active' },
    lib = {
      id: 'lib',
      name: '档案库',
      root_path: 'books',
      default_label_visible: true,
      grants: [],
    },
    label = {
      id: 6,
      namespace_id: 4,
      normalized_key: ':untag',
      namespace: '',
      name: 'untag',
      is_system: true,
    }
  const group = { id: 'g', display_name: '读者', name_key: 'readers', member_ids: [] }
  let gates = [],
    rules = []
  await page.route('**/api/v1/**', async (r) => {
    const req = r.request(),
      path = new URL(req.url()).pathname.slice(7),
      verb = req.method(),
      body = req.postDataJSON()
    let json = {}
    if (verb === 'GET') {
      const lists = {
        '/jobs': [],
        '/categories': [],
        '/libraries': [{ ...lib, can_manage: true, archive_count: 0 }],
        '/admin/users': [{ ...user, groups: [] }],
        '/admin/groups': [group],
        '/admin/libraries': [lib],
        '/admin/labels': [label],
        '/admin/label-gates': gates,
        '/admin/label-rules': rules,
      }
      if (path === '/auth/me') json = user
      else if (path === '/me/preferences') json = emptyPrefs
      else if (path === '/archives') json = { items: [], total: 0 }
      else if (path in lists) json = { items: lists[path] }
      else errors.push(path)
    } else {
      written.push([verb, path, body])
      if (
        !['/auth/login', '/auth/register'].includes(path) &&
        req.headers()['x-csrf-token'] !== 't'
      )
        errors.push('missing token')
      switch (path) {
        case '/auth/register':
          json = { ...user, role: 'user' }
          break
        case '/auth/login':
          json = { csrf_token: 't', user }
          break
        case '/admin/label-gates':
          gates = [{ id: 'gate', label_key: ':untag', ...body }]
          return r.fulfill({ status: 204 })
        case '/admin/label-rules':
          rules = [{ id: 'rule', namespace_key: '', ...body }]
          return r.fulfill({ status: 204 })
        case '/admin/label-rules/rule':
          rules = []
          return r.fulfill({ status: 204 })
        case '/admin/users/u':
          user.name = body.name
          json = user
          break
        case '/admin/groups/g':
          group.display_name = group.name_key = body.name
          json = group
          break
        case '/admin/invitations':
          json = { id: 'invite', token: 'generated-token' }
          break
        default:
          errors.push(path)
      }
    }
    return r.fulfill({ json })
  })
  await page.goto(origin + '/register')
  await page.getByLabel('邀请码').fill('invite')
  await page.getByLabel('显示名称').fill('读者')
  await page.getByLabel('账号').fill('reader')
  await page.getByLabel('密码').fill('example-pass')
  await page.getByRole('button', { name: '创建账号' }).click()
  await page.getByText('账号已创建，请登录。').waitFor()
  await page.getByLabel('账号').fill('librarian')
  await page.getByLabel('密码').fill('example-pass')
  await page.getByRole('button', { name: '登录书库' }).click()
  await page.getByRole('link', { name: '控制台' }).click()
  await page.getByRole('button', { name: '用户与组' }).click()
  for (const [oldName, newName, label, path] of [
    ['管理员', '馆长', '显示名称', '/admin/users/u'],
    ['读者', '编者', '组名', '/admin/groups/g'],
  ]) {
    const row = page.getByRole('listitem').filter({ hasText: oldName })
    await row.getByRole('button', { name: `重命名「${oldName}」` }).click()
    await row.getByLabel(label).fill(newName)
    await checkResponsiveLayout(page)
    await row.getByRole('button', { name: '保存', exact: true }).click()
    await page.getByRole('listitem').getByText(newName, { exact: true }).waitFor()
    assert.deepEqual(written.at(-1), ['PATCH', path, { name: newName }])
  }
  await page.getByRole('button', { name: '生成 7 天邀请码' }).click()
  assert.equal(await page.getByLabel('邀请码（仅本次显示）').inputValue(), 'generated-token')
  await page.getByRole('button', { name: '标签访问控制' }).click()
  await page.getByRole('button', { name: '全局限制 :untag' }).click()
  await page.getByText('全部书库 / :untag', { exact: true }).waitFor()
  await checkResponsiveLayout(page)
  const form = page
    .locator('form')
    .filter({ has: page.getByRole('heading', { name: '添加标签规则' }) })
  await form.getByLabel('授权对象').selectOption('g:g')
  await form.getByLabel('书库范围').selectOption('lib')
  await form.getByLabel('标签或命名空间').selectOption('n:4')
  await form.getByLabel('策略').selectOption('allow')
  await form.getByRole('button', { name: '添加规则' }).click()
  await page.getByRole('button', { name: '删除规则' }).click()
  await page.getByText('尚无访问规则。').waitFor()
  assert.deepEqual(written.slice(-3), [
    ['POST', '/admin/label-gates', { label_id: 6 }],
    [
      'POST',
      '/admin/label-rules',
      { group_id: 'g', library_id: 'lib', namespace_id: 4, effect: 'allow' },
    ],
    ['DELETE', '/admin/label-rules/rule', null],
  ])
  assert.deepEqual(errors, [])
})

test('Reader autosaves from empty preferences and restores all five choices on another archive', async (t) => {
  const { origin, page } = await setup(t, { width: 1000, height: 800 })
  let prefs = emptyPrefs
  const calls = []
  async function fixture(route) {
    const req = route.request()
    const path = new URL(req.url()).pathname
    switch (req.method() + ' ' + path) {
      case 'GET /api/v1/auth/me':
        return route.fulfill({ json: { id: 'u', role: 'user' } })
      case 'POST /api/v1/auth/csrf':
        return route.fulfill({ json: { csrf_token: 'token' } })
      case 'POST /api/v1/archives/a/open':
      case 'POST /api/v1/archives/b/open':
        return route.fulfill({ json: { revision_id: 'r', current_page: 1, row_version: 1 } })
      case 'GET /api/v1/archives/a':
      case 'GET /api/v1/archives/b': {
        const id = path.split('/').pop()
        return route.fulfill({
          json: {
            id,
            title: id,
            active_revision_id: 'r',
            page_count: 1,
            pages: [{ page_no: 1, width: 100, height: 100 }],
          },
        })
      }
      case 'GET /api/v1/me/preferences':
        calls.push(`GET ${prefs.row_version}`)
        return route.fulfill({ json: prefs })
      case 'PUT /api/v1/me/preferences': {
        const body = req.postDataJSON()
        calls.push(`PUT ${body.row_version}`)
        // Another client sets the locale between our first GET and PUT.
        if (prefs.row_version === 0)
          prefs = { ...prefs, ui_settings: { locale: 'ja' }, row_version: 1 }
        if (body.row_version !== prefs.row_version)
          return route.fulfill({ status: 409, json: { code: 'conflict' } })
        prefs = { ...body, row_version: body.row_version + 1 }
        return route.fulfill({ json: prefs })
      }
      default:
        return route.fulfill({ status: 404, json: {} })
    }
  }
  async function open(tab, id) {
    await tab.route('**/api/v1/**', fixture)
    await tab.route('**/media/v1/**', (r) =>
      r.fulfill({
        contentType: 'image/svg+xml',
        body: '<svg xmlns="http://www.w3.org/2000/svg"/>',
      }),
    )
    await tab.goto(`${origin}/read/${id}`)
    await tab.getByRole('heading', { name: id, exact: true }).waitFor()
  }
  await open(page, 'a')
  const mode = page.getByLabel(zhCN['reader.mode'])
  assert.equal(await mode.inputValue(), 'single')
  assert.ok(!calls.some((call) => call.startsWith('PUT')))
  const start = calls.length
  const saved = page.getByRole('button', { name: zhCN['reader.saved'] })
  await mode.selectOption('double')
  await saved.waitFor()
  assert.deepEqual(calls.slice(start), ['GET 0', 'PUT 0', 'GET 1', 'PUT 1'])
  assert.deepEqual(prefs.ui_settings, { locale: 'ja' })
  await page.getByRole('button', { name: zhCN['reader.coverAlone'], pressed: true }).click()
  await page.getByRole('button', { name: zhCN['reader.rtl'] }).click()
  await page.getByLabel(zhCN['reader.fit']).selectOption('width')
  await page.getByLabel(zhCN['reader.preset']).selectOption('desktop')
  await mode.selectOption('webtoon')
  await saved.waitFor()
  assert.deepEqual(prefs.reader_settings, {
    mode: 'webtoon',
    direction: 'ltr',
    fit: 'width',
    preset: 'desktop',
    cover_offset: false,
  })
  assert.deepEqual(prefs.ui_settings, { locale: 'ja' })

  // A fresh browser context cannot restore from archive A's memory or localStorage.
  const next = await page.context().browser().newPage({ locale: 'zh-CN' })
  next.setDefaultTimeout(5000)
  const beforeOpen = calls.length
  await open(next, 'b')
  const restoredMode = next.getByLabel(ja['reader.mode'])
  assert.equal(await restoredMode.inputValue(), 'webtoon')
  assert.equal(await next.getByLabel(ja['reader.fit']).inputValue(), 'width')
  assert.equal(await next.getByLabel(ja['reader.preset']).inputValue(), 'desktop')
  await next.getByRole('button', { name: ja['reader.ltr'] }).waitFor()
  const reads = calls.slice(beforeOpen)
  assert.ok(reads.length && reads.every((call) => call === `GET ${prefs.row_version}`))
  // The cover toggle is visible only in double mode.
  await restoredMode.selectOption('double')
  await next.getByRole('button', { name: ja['reader.coverAlone'], pressed: false }).waitFor()
  await next.getByRole('button', { name: ja['reader.saved'] }).waitFor()
})

test('M2 reader restores strip mode, loads only nearby tiles and resolves note conflicts explicitly', async (t) => {
  const { page, origin } = await setup(t, { width: 800, height: 800 }),
    media = [],
    notes = [],
    progress = [],
    errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  const a = {
    id: 'a',
    title: '长条',
    format: 'zip',
    active_revision_id: 'r',
    page_count: 3,
    labels: [],
    pages: [
      {
        page_no: 1,
        width: 1200,
        height: 20000,
        tiles: [0, 1, 2, 3, 4].map((i) => ({
          index: i,
          x: 0,
          y: i * 4000,
          width: 1200,
          height: 4000,
        })),
      },
      { page_no: 2, width: 1200, height: 1800 },
      { page_no: 3, width: 0, height: 0 },
    ],
  }
  let holdPut,
    failNextPut = false
  const prefWrites = []
  let prefs = {
    reader_settings: { mode: 'webtoon', fit: 'width', preset: 'desktop', other: 'keep' },
    ui_settings: { locale: 'zh-CN', theme: 'dark' },
    row_version: 2,
  }
  let version = 1,
    bookmarks = []
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice(7)
    let json
    switch (req.method() + ' ' + path) {
      case 'GET /auth/me':
        json = { id: 'u', role: 'user' }
        break
      case 'POST /auth/csrf':
        json = { csrf_token: 'abc' }
        break
      case 'POST /archives/a/open':
        json = { revision_id: 'r', current_page: 1, read_status: 'in_progress', row_version: 1 }
        break
      case 'GET /archives/a':
        json = a
        break
      case 'GET /me/preferences':
        json = prefs
        break
      case 'PUT /me/preferences':
        prefWrites.push(req.postDataJSON())
        if (prefWrites.length === 1) {
          // A simultaneous locale save wins the first row-version race.
          prefs = { ...prefs, ui_settings: { ...prefs.ui_settings, locale: 'ja' }, row_version: 3 }
          return route.fulfill({ status: 409, json: { code: 'conflict' } })
        }
        if (holdPut) await holdPut
        if (failNextPut) {
          failNextPut = false
          return route.fulfill({ status: 503, json: { code: 'unavailable' } })
        }
        assert.equal(req.postDataJSON().row_version, prefs.row_version)
        json = prefs = { ...req.postDataJSON(), row_version: prefs.row_version + 1 }
        break
      case 'PUT /archives/a/progress':
        progress.push(req.postDataJSON().current_page)
        json = { ...req.postDataJSON(), row_version: 2, read_status: 'in_progress' }
        break
      case 'GET /archives/a/bookmarks':
        json = { items: bookmarks }
        break
      case 'POST /archives/a/bookmarks':
        json = { id: 'b', archive_id: 'a', ...req.postDataJSON() }
        bookmarks.push(json)
        break
      case 'DELETE /bookmarks/b':
        bookmarks = []
        return route.fulfill({ status: 204 })
      case 'GET /archives/a/note':
        json = { archive_id: 'a', body: version === 1 ? '' : '另一台设备', row_version: version }
        break
      case 'PUT /archives/a/note': {
        const data = req.postDataJSON()
        notes.push(data)
        if (version === 1) {
          version = 2
          return route.fulfill({ status: 409, json: { code: 'conflict' } })
        }
        json = { ...data, row_version: ++version, archive_id: 'a' }
        break
      }
      default:
        errors.push(req.method() + ' ' + path)
        return route.fulfill({ status: 404, json: {} })
    }
    return route.fulfill({ json })
  })
  await page.route('**/media/v1/**', (route) => {
    media.push(route.request().url())
    return route.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80"/>',
    })
  })
  await page.goto(origin + '/read/a')
  await page.waitForLoadState('networkidle')
  assert.equal(await page.getByLabel('阅读模式').inputValue(), 'webtoon')
  assert.deepEqual(
    media.map((v) => new URL(v).pathname),
    ['/media/v1/archives/a/revisions/r/pages/1/tiles/0'],
  )
  await page.getByRole('button', { name: '作品信息' }).click()
  await page.getByRole('button', { name: '书签', exact: true }).click()
  await page.getByLabel('书签备注').fill('起点')
  await page.getByRole('button', { name: '为第 1 页添加书签' }).click()
  await page.getByRole('button', { name: '第 1 页 起点' }).waitFor()
  await page.getByRole('button', { name: '关闭 ×' }).click()
  await page.locator('.webtoon').evaluate((el) => {
    el.scrollTop = el.querySelector('[data-page="2"]').offsetTop
  })
  await page.getByText('已同步', { exact: true }).waitFor()
  assert.deepEqual(progress, [2])
  await page.getByRole('button', { name: '作品信息' }).click()
  await page.getByRole('button', { name: '书签', exact: true }).click()
  await page.getByRole('button', { name: '第 1 页 起点' }).click()
  assert.equal(await page.getByLabel('跳转到页码').inputValue(), '1')
  assert.equal(await page.locator('.webtoon').evaluate((el) => el.scrollTop), 0)
  await page.getByRole('button', { name: '作品信息' }).click()
  await page.getByRole('button', { name: '个人笔记', exact: true }).click()
  const draft = page.getByRole('textbox', { name: '个人笔记' })
  await draft.fill('草稿')
  await page.getByRole('button', { name: '保存笔记' }).click()
  await page.getByText('云端版本：另一台设备').waitFor()
  assert.equal(await draft.inputValue(), '草稿')
  assert.equal(notes.length, 1)
  await page.getByRole('button', { name: '保留草稿继续编辑' }).click()
  await page.getByRole('button', { name: '保存笔记' }).click()
  await page.getByText('笔记已保存').waitFor()
  assert.deepEqual(notes, [
    { body: '草稿', row_version: 1 },
    { body: '草稿', row_version: 2 },
  ])
  await page.getByRole('button', { name: '关闭 ×' }).click()
  await t.test('webtoon page geometry at mobile and desktop widths', async () => {
    const fit = page.getByLabel('页面缩放')
    for (const viewport of [
      { width: 390, height: 700 },
      { width: 1280, height: 900 },
    ]) {
      await page.setViewportSize(viewport)
      let heightFitWidth
      for (const mode of ['height', 'width', 'original']) {
        await fit.selectOption(mode)
        const strip = page.locator(`.webtoon.fit-${mode}`)
        const normal = await strip.locator('[data-page="2"]').boundingBox()
        const tiled = await strip.locator('.strip-page.strip-tiled').boundingBox()
        const width = await strip.evaluate((el) => el.clientWidth)
        if (mode === 'height') {
          const canvas = await page.locator('.canvas').boundingBox()
          assert.ok(
            normal.height > 0 && normal.height <= canvas.height + 1,
            `portrait height ${normal.height}, canvas height ${canvas.height}`,
          )
          assert.ok(tiled.width >= 100, `tiled page crushed to ${tiled.width}px`)
          heightFitWidth = normal.width
        } else {
          const expected = mode === 'width' ? width : 1200
          for (const box of [normal, tiled])
            assert.ok(Math.abs(box.width - expected) <= 2, `${mode}: ${box.width} vs ${expected}px`)
          if (mode === 'width') assert.ok(normal.width > heightFitWidth)
        }
        await assertNoHorizontalOverflow(page)
      }
    }
    const unknown = page.locator('.webtoon [data-page="3"]')
    await unknown.scrollIntoViewIfNeeded()
    const img = unknown.locator('img[src]')
    await img.evaluate((el) => el.decode())
    for (const mode of ['original', 'height', 'width']) {
      await fit.selectOption(mode)
      await page.locator(`.webtoon.fit-${mode}`).waitFor()
      assert.equal(await unknown.evaluate((el) => getComputedStyle(el).aspectRatio), 'auto')
      assert.ok((await unknown.boundingBox()).height > 0)
      const box = await img.boundingBox()
      assert.ok(box.height > 0 && Math.abs(box.width / box.height - 120 / 80) < 0.02)
    }
    await fit.selectOption('height')
  })
  const saved = page.getByRole('button', { name: zhCN['reader.saved'] })
  await saved.waitFor()
  assert.deepEqual(prefWrites[0].ui_settings, { locale: 'zh-CN', theme: 'dark' })
  for (const [i, write] of prefWrites.entries()) {
    assert.equal(write.row_version, i + 2)
    if (i) assert.deepEqual(write.ui_settings, { locale: 'ja', theme: 'dark' })
  }
  assert.equal(prefs.reader_settings.fit, 'height')

  const before = prefWrites.length
  let release
  holdPut = new Promise((resolve) => {
    release = resolve
  })
  try {
    const started = page.waitForRequest(
      (r) => r.method() === 'PUT' && r.url().endsWith('/me/preferences'),
    )
    await page.getByLabel(zhCN['reader.mode']).selectOption('double')
    await started
    await page.getByRole('button', { name: zhCN['reader.coverAlone'], pressed: true }).click()
    await page.getByRole('button', { name: zhCN['reader.rtl'] }).click()
    await page.getByLabel(zhCN['reader.fit']).selectOption('width')
    await page.getByLabel(zhCN['reader.preset']).selectOption('original')
    assert.equal(prefWrites.length, before + 1, 'only one PUT in flight')
  } finally {
    release()
  }
  await saved.waitFor()
  assert.equal(prefWrites.length, before + 2, 'one coalesced follow-up')
  assert.deepEqual(prefs.reader_settings, {
    mode: 'double',
    preset: 'original',
    other: 'keep',
    direction: 'ltr',
    fit: 'width',
    cover_offset: false,
  })
  // Let the independent progress writer finish before navigating away from its fixture.
  await page.getByText(zhCN['reader.sync.waiting'], { exact: true }).waitFor({ state: 'hidden' })
  await page.reload()
  await page.getByRole('button', { name: ja['reader.coverAlone'], pressed: false }).waitFor()
  await page.getByRole('button', { name: ja['reader.ltr'] }).waitFor()
  assert.equal(await page.getByLabel(ja['reader.mode']).inputValue(), 'double')
  assert.equal(await page.getByLabel(ja['reader.fit']).inputValue(), 'width')
  assert.equal(await page.getByLabel(ja['reader.preset']).inputValue(), 'original')
  assert.equal(prefWrites.length, before + 2, 'restoration must not write')

  // A failed save stays retryable across a full navigation, not just a reader remount.
  failNextPut = true
  await page.getByLabel(ja['reader.mode']).selectOption('single')
  await page.getByRole('button', { name: ja['common.retry'] }).waitFor()
  await page.reload()
  assert.equal(await page.getByLabel(ja['reader.mode']).inputValue(), 'single')
  assert.equal(prefs.reader_settings.mode, 'single')
  assert.deepEqual(errors, [])
})

test('M2 console monitors a scan stream and applies only the previewed import run', async (t) => {
  const { page, origin } = await setup(t, { width: 1100, height: 800 }),
    errors = [],
    writes = []
  const lib = { id: 'lib', name: '档案馆', grants: [] },
    job = {
      id: 'job',
      library_id: 'lib',
      kind: 'library.scan',
      status: 'running',
      attempt: 1,
      max_attempts: 5,
      cancel_requested: false,
      progress: 0,
      created_at: '2026-01-02T12:00:00Z',
    },
    historical = {
      ...job,
      id: 'history',
      library_id: 'other-lib',
      status: 'cancelled',
      cancel_requested: true,
    }
  page.on('pageerror', (e) => errors.push(e.message))
  const current = '第' + '1234567890'.repeat(20) + '卷.cbz'
  const payload = {
    done: 183,
    total: 7024,
    discovered: 7024,
    created: 19,
    updated: 3,
    skipped: 161,
    failed: 0,
    current,
  }
  let upload,
    starts = 0
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice(7)
    let json
    switch (req.method() + ' ' + path) {
      case 'GET /auth/me':
        json = { id: 'u', role: 'admin' }
        break
      case 'POST /auth/csrf':
        json = { csrf_token: 'token' }
        break
      case 'GET /me/preferences':
        json = emptyPrefs
        break
      case 'GET /admin/groups':
      case 'GET /admin/users':
        json = { items: [] }
        break
      case 'GET /libraries':
        json = { items: [{ ...lib, archive_count: 0 }] }
        break
      case 'GET /admin/libraries':
        json = { items: [lib] }
        break
      case 'POST /libraries/lib/scan-jobs':
        starts++
        json = { job }
        break
      case 'GET /jobs/job/events':
        return route.fulfill({
          contentType: 'text/event-stream',
          body: `id: 1\nevent: job_event\ndata: ${JSON.stringify({ event_type: 'scan.progress', payload })}\n\n`,
        })
      case 'GET /jobs/history':
        json = historical
        break
      case 'GET /jobs/job':
        json = job
        break
      case 'POST /jobs/job/cancel':
        job.status = 'cancelled'
        job.cancel_requested = true
        json = job
        break
      case 'GET /jobs':
        json = {
          items: [
            ...(starts ? [job] : []),
            ...(new URL(req.url()).searchParams.has('library_id') ? [] : [historical]),
          ],
        }
        break
      case 'POST /admin/imports/lrr/preview':
        upload = { body: req.postDataBuffer().toString(), headers: req.headers() }
        json = {
          run_id: 'run',
          source_id: 's',
          library_id: 'lib',
          status: 'preview',
          summary: {
            total_archives: 1,
            matched_by_sha1: 1,
            matched_by_filename: 0,
            unmatched: 0,
            ambiguous: 0,
            total_labels: 2,
            total_categories: 1,
          },
          matched_samples: [],
          unmatched_samples: [],
          category_previews: [],
        }
        break
      case 'POST /admin/imports/lrr/run/apply':
        writes.push(req.postDataJSON())
        json = {
          run_id: 'run',
          status: 'succeeded',
          archives_tagged: 1,
          labels_added: 2,
          categories_imported: 1,
          categories_skipped: 0,
          untag_removed: 1,
        }
        break
      default:
        errors.push(req.method() + ' ' + path)
        return route.fulfill({ status: 404, json: {} })
    }
    return route.fulfill({ json })
  })
  await page.goto(origin + '/admin')
  await page.getByRole('button', { name: '启动后台扫描' }).click()
  await t.test(
    'Libraries reattaches to live SSE progress without horizontal overflow',
    async () => {
      const progress = page.getByLabel('后台任务进度')
      await page.getByText(/183 \/ 7024 · 2\.6%$/).waitFor()
      await page.getByRole('button', { name: 'LANraragi 导入' }).click()
      await progress.waitFor({ state: 'detached' })
      await page.getByRole('button', { name: '书库与扫描' }).click()
      for (const viewport of layoutViewports) {
        await page.setViewportSize(viewport)
        await page.getByText(/183 \/ 7024 · 2\.6%$/).waitFor()
        await page
          .getByText('发现 7024 · 新增 19 · 更新 3 · 跳过 161 · 失败 0', { exact: true })
          .waitFor()
        assert.equal(Number(await progress.getAttribute('value')), 183 / 7024)
        const filename = page.getByText('正在扫描: ' + current, { exact: true })
        assert.equal(await filename.getAttribute('title'), current)
        assert.ok(
          await filename.evaluate((el) => {
            const style = getComputedStyle(el)
            return (
              el.clientWidth > 0 &&
              el.scrollWidth > el.clientWidth &&
              style.textOverflow === 'ellipsis' &&
              style.overflowX === 'hidden' &&
              style.whiteSpace === 'nowrap'
            )
          }),
          `filename is not ellipsized at ${viewport.width}px`,
        )
        await assertNoHorizontalOverflow(page)
      }
      assert.ok(await page.getByRole('button', { name: '启动后台扫描' }).isDisabled())
      assert.equal(starts, 1)
    },
  )
  await t.test('Jobs opens independent inline panels at all viewport widths', async () => {
    await page.getByRole('button', { name: '后台任务', exact: true }).click()
    const row = (status) =>
      page.locator('li').filter({ has: page.locator('.job-header', { hasText: status }) })
    const running = row('运行中'),
      cancelled = row('已取消')
    const live = running.locator('.scan-report'),
      history = cancelled.locator('.scan-report')
    for (const viewport of layoutViewports) {
      await page.setViewportSize(viewport)
      await live.getByText(/183 \/ 7024 · 2\.6%$/).waitFor()
      assert.equal(await history.count(), 0)
      assert.equal(await page.locator('.scan-report').count(), 1)
      await assertNoHorizontalOverflow(page)
      await cancelled.getByRole('button', { expanded: false }).click()
      await history.getByText('书库扫描 · 已取消', { exact: true }).waitFor()
      assert.ok(await live.isVisible())
      assert.equal(await page.locator('.scan-report').count(), 2)
      await assertNoHorizontalOverflow(page)
      await cancelled.getByRole('button', { expanded: true }).click()
    }
    await page.getByRole('button', { name: '书库与扫描' }).click()
  })
  await page.getByRole('button', { name: '取消任务' }).click()
  await page.getByText('书库扫描 · 已取消').waitFor()
  await page.getByRole('button', { name: '后台任务', exact: true }).click()
  await page
    .locator('li')
    .filter({ has: page.getByText(/^lib ·/) })
    .getByRole('button', { name: '查看进度' })
    .waitFor()
  await page.getByRole('button', { name: 'LANraragi 导入' }).click()
  await page.getByLabel('目标书库').selectOption('lib')
  await checkResponsiveLayout(page)
  await page.getByLabel('LANraragi 备份文件 backup.json').setInputFiles({
    name: 'backup.json',
    mimeType: 'application/json',
    buffer: Buffer.from('{"archives":[]}'),
  })
  await page.getByRole('button', { name: '预览导入（试运行）' }).click()
  await page.getByText(/SHA-1 匹配 1/).waitFor()
  assert.match(upload.headers['content-type'], /^multipart\/form-data; boundary=/)
  assert.equal(upload.headers['x-csrf-token'], 'token')
  assert.match(upload.body, /name="file"; filename="backup.json"/)
  assert.match(upload.body, /name="library_id"\r\n\r\nlib/)
  assert.deepEqual(writes, [])
  await page.getByLabel('导入分类', { exact: true }).check()
  await page.getByRole('button', { name: '确认导入' }).click()
  await page.getByText(/导入完成/).waitFor()
  assert.deepEqual(writes, [
    { import_categories: true, category_visibility: 'shared', enable_categories: false },
  ])
  assert.deepEqual(errors, [])
})

test('M2 catalog inserts a scoped suggestion and manages favorites and category membership', async (t) => {
  const { page, origin } = await setup(t, { width: 1100, height: 800 }),
    errors = [],
    writes = []
  const lib = { id: 'lib', name: '我的书库', can_manage: false },
    a = {
      id: 'a',
      title: '作品 A',
      library_id: 'lib',
      page_count: 1,
      is_favorite: false,
      format: 'seven_zip',
      labels: [],
    },
    cats = [
      {
        id: 's',
        library_id: 'lib',
        name: '待读',
        kind: 'static',
        visibility: 'personal',
        archive_count: 0,
        can_edit: true,
        enabled: true,
      },
    ]
  page.on('pageerror', (e) => errors.push(e.message))
  let prefix
  await page.route('**/media/v1/**', (route) =>
    route.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg"/>',
    }),
  )
  await page.route('**/api/v1/**', (route) => {
    const req = route.request(),
      url = new URL(req.url()),
      path = url.pathname.slice(7)
    let json
    switch (req.method() + ' ' + path) {
      case 'GET /auth/me':
        json = { id: 'u', role: 'user' }
        break
      case 'POST /auth/csrf':
        json = { csrf_token: 't' }
        break
      case 'GET /me/preferences':
        json = emptyPrefs
        break
      case 'GET /libraries':
        json = { items: [lib] }
        break
      case 'GET /archives':
      case 'GET /categories/d/archives':
        json = { items: [a], total: 1 }
        break
      case 'GET /categories':
        json = { items: cats }
        break
      case 'GET /labels':
        prefix = url.searchParams
        json = {
          items: [
            {
              id: 1,
              normalized_key: 'artist:alice',
              namespace: 'artist',
              name: 'alice',
              archive_count: 1,
            },
          ],
        }
        break
      case 'PUT /archives/a/favorite':
        a.is_favorite = true
        json = { is_favorite: true }
        break
      case 'POST /categories/memberships':
        json = { counts: { s: cats[0].archive_count } }
        break
      case 'POST /categories/s/archives':
        writes.push(req.postDataJSON())
        cats[0].archive_count = 1
        json = { added: 1 }
        break
      case 'POST /categories':
        writes.push(req.postDataJSON())
        json = {
          id: 'd',
          ...req.postDataJSON(),
          query_text: req.postDataJSON().query,
          row_version: 7,
          archive_count: 1,
          enabled: true,
          can_edit: true,
        }
        cats.push(json)
        break
      case 'PATCH /categories/d': {
        const data = req.postDataJSON()
        writes.push(data)
        json = Object.assign(
          cats.find((c) => c.id === 'd'),
          data,
          { query_text: data.query, row_version: 8 },
        )
        break
      }
      case 'DELETE /categories/d':
        writes.push('DELETE /categories/d')
        cats.splice(
          cats.findIndex((c) => c.id === 'd'),
          1,
        )
        return route.fulfill({ status: 204 })
      default:
        errors.push(req.method() + ' ' + path)
        return route.fulfill({ status: 404, json: {} })
    }
    return route.fulfill({ json })
  })
  await page.goto(origin + '/?library_id=lib')
  await page.getByText('7Z').waitFor()
  await page.getByRole('button', { name: '收藏', exact: true }).click()
  await page.getByRole('button', { name: '收藏', pressed: true }).waitFor()
  const search = page.getByRole('searchbox')
  await search.fill('new:true OR artist:al')
  await page.getByRole('option', { name: 'artist:alice 1' }).waitFor()
  assert.equal(prefix.get('q'), 'artist:al')
  assert.equal(prefix.get('library_id'), 'lib')
  await search.press('ArrowDown')
  await page.getByRole('option', { name: 'artist:alice 1', selected: true }).waitFor()
  await search.press('Enter')
  await page.waitForFunction(
    () => document.querySelector('#search')?.value === 'new:true OR artist:alice ',
  )
  assert.equal(await search.inputValue(), 'new:true OR artist:alice ')
  await page.getByRole('button', { name: '加入分类' }).click()
  await page.getByRole('checkbox', { name: '待读', exact: true }).click()
  await page.getByRole('checkbox', { name: '待读', checked: true }).waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '分类 ▾', expanded: true }).click()
  await page.getByRole('button', { name: '分类 ▸', expanded: false }).click()
  await page.getByRole('button', { name: '待读 1' }).waitFor()
  await page.getByRole('button', { name: '新建分类' }).click()
  const d = page.getByRole('dialog')
  await d.getByLabel('名称').fill('精选')
  await d.getByLabel('类型').selectOption('dynamic')
  assert.equal(await d.getByLabel('可见范围').locator('option').count(), 1)
  await d.getByRole('button', { name: '创建', exact: true }).click()
  await page.getByRole('button', { name: '精选 1', pressed: true }).waitFor()
  assert.deepEqual(writes, [
    { archive_ids: ['a'] },
    {
      library_id: 'lib',
      visibility: 'personal',
      kind: 'dynamic',
      name: '精选',
      query: 'new:true OR artist:alice ',
    },
  ])
  const sidebar = page.locator('.category-side')
  await sidebar.getByRole('button', { name: '编辑分类：精选' }).click()
  await d.getByLabel('名称').fill('精选集')
  await checkResponsiveLayout(page)
  await d.getByRole('button', { name: '保存' }).click()
  const renamed = sidebar.getByRole('button', { name: '精选集 1' })
  await renamed.waitFor()
  assert.deepEqual(writes.at(-1), {
    name: '精选集',
    query: 'new:true OR artist:alice',
    enabled: true,
    row_version: 7,
  })
  await sidebar.getByRole('button', { name: '编辑分类：精选集' }).click()
  await d.getByRole('button', { name: '删除', exact: true }).click()
  assert.equal(writes.length, 3, 'must not delete until confirmed')
  await d.getByRole('button', { name: '确认删除' }).click()
  await d.waitFor({ state: 'detached' })
  await renamed.waitFor({ state: 'detached' })
  await sidebar.getByRole('button', { name: '待读 1' }).waitFor()
  assert.equal(writes.at(-1), 'DELETE /categories/d')
  assert.deepEqual(errors, [])
})

async function assertSwitcherFits(switcher) {
  await switcher.waitFor()
  assert.equal(
    await switcher.locator('..').locator(':scope.locale-control svg').getAttribute('aria-hidden'),
    'true',
  )
  const options = await switcher.locator('option').allTextContents()
  assert.ok(['Auto (browser)', '自动（浏览器）', '自動（ブラウザ）'].includes(options[0]))
  for (const [index, flag] of ['🇺🇸', '🇨🇳', '🇯🇵'].entries())
    assert.ok(options[index + 1].startsWith(flag + ' '))
  assert.ok(
    await switcher.evaluate((el) => {
      const { left, right, top, width, height } = el.getBoundingClientRect()
      return (
        width > 0 &&
        left >= 0 &&
        right <= innerWidth &&
        document.elementFromPoint(left + width / 2, top + height / 2) === el &&
        document.documentElement.scrollWidth <= innerWidth
      )
    }),
    'locale switcher must be on screen, unobstructed and without horizontal overflow',
  )
}

for (const [browserLocale, lang, heading, label] of [
  ['fr-FR', 'en', 'Welcome back', 'Interface language'],
  ['zh-CN', 'zh-CN', '欢迎回来', '界面语言'],
  ['ja-JP', 'ja', 'おかえりなさい', '表示言語'],
]) {
  test(`public UI: ${browserLocale} resolves to ${lang}`, async (t) => {
    const { page, origin } = await setup(t, { width: 390, height: 844 }, browserLocale)
    await page.goto(origin + '/login')
    await page.locator(`html[lang="${lang}"]`).getByRole('heading', { name: heading }).waitFor()
    const select = page.getByRole('combobox', { name: label })
    assert.equal(await select.inputValue(), 'auto')
    await assertSwitcherFits(select)
    await page.setViewportSize({ width: 1280, height: 900 })
    await checkResponsiveLayout(page)
    await page.goto(origin + '/register')
    await assertSwitcherFits(select)
    await checkResponsiveLayout(page)
    assert.deepEqual(
      await select.locator('option').evaluateAll((opts) => opts.map((o) => o.value)),
      ['auto', 'en', 'zh-CN', 'ja'],
    )
  })
}

test('locale switch is immediate, persisted to both stores, and Auto restores browser fallback', async (t) => {
  const { page, origin } = await setup(t, { width: 390, height: 844 }, 'fr-FR')
  let prefs = {
    reader_settings: { fit: 'width' },
    ui_settings: { locale: 'zh-CN', theme: 'dark' },
    row_version: 7,
  }
  let release
  const hold = new Promise((resolve) => {
    release = resolve
  })
  await page.route('**/api/v1/**', async (r) => {
    const req = r.request()
    switch (`${req.method()} ${new URL(req.url()).pathname.slice(7)}`) {
      case 'GET /auth/me':
        return r.fulfill({ json: { id: 'u', name: 'Librarian', role: 'manager' } })
      case 'GET /me/preferences':
        return r.fulfill({ json: prefs })
      case 'GET /categories':
      case 'GET /libraries':
        return r.fulfill({ json: { items: [] } })
      case 'GET /archives':
        return r.fulfill({ json: { items: [], total: 0 } })
      case 'POST /auth/csrf':
        return r.fulfill({ json: { csrf_token: 'csrf' } })
      case 'PUT /me/preferences':
        await hold
        prefs = { ...req.postDataJSON(), row_version: prefs.row_version + 1 }
        return r.fulfill({ json: prefs })
      default:
        throw new Error('Unexpected request: ' + req.url())
    }
  })
  const stored = () => page.evaluate(() => localStorage.getItem('nitold.locale'))
  const heading = (lang, name) =>
    page.locator(`html[lang="${lang}"]`).getByRole('heading', { name, exact: true }).waitFor()
  const isPut = (req) => req.method() === 'PUT' && req.url() === origin + '/api/v1/me/preferences'
  await page.goto(origin + '/login')
  await page.getByLabel('Interface language').selectOption('en')
  assert.equal(await stored(), 'en')
  await page.goto(origin)
  await heading('zh-CN', '书库浏览') // cloud wins over local en
  await openAccount(page)
  const select = page.getByRole('banner').getByLabel('界面语言')
  await assertSwitcherFits(select)
  const written = page.waitForRequest(isPut)
  const saved = page.waitForResponse((res) => isPut(res.request()))
  try {
    await select.selectOption('ja')
    await heading('ja', 'ライブラリを見る') // before the server has acknowledged the write
    assert.equal(await stored(), 'ja')
    assert.deepEqual((await written).postDataJSON(), {
      ...prefs,
      ui_settings: { theme: 'dark', locale: 'ja' },
    })
  } finally {
    release()
  }
  assert.equal((await saved).status(), 200)
  await page.reload()
  await heading('ja', 'ライブラリを見る')
  await openAccount(page)
  const jp = page.getByRole('banner').getByLabel('表示言語')
  assert.equal(await jp.inputValue(), 'ja')
  await page.setViewportSize({ width: 1280, height: 900 })
  await assertSwitcherFits(jp)
  const auto = page.waitForResponse((res) => isPut(res.request()))
  await jp.selectOption('auto')
  await heading('en', 'Browse library')
  assert.equal((await auto).status(), 200)
  assert.equal(prefs.ui_settings.locale, 'auto')
  assert.ok([null, 'auto'].includes(await stored()))
})

test('theme is initialized before React, follows the system and preserves catalog geometry', async (t) => {
  const { page, origin } = await setup(t, { width: 390, height: 844 }, 'en')
  const switcher = page.getByRole('combobox', { name: 'Theme', exact: true })
  async function resolved(value) {
    await page.waitForFunction((theme) => {
      const root = document.documentElement
      return (
        root.dataset.theme === theme &&
        root.style.colorScheme === theme &&
        root.classList.contains('dark') === (theme === 'dark') &&
        document.querySelector('meta[name="theme-color"]').content ===
          (theme === 'dark' ? '#09090b' : '#ffffff')
      )
    }, value)
  }
  await page.emulateMedia({ colorScheme: 'light' })
  await page.goto(origin + '/login')
  assert.equal(await switcher.inputValue(), 'system')
  await resolved('light')
  await page.emulateMedia({ colorScheme: 'dark' })
  await resolved('dark')
  await switcher.selectOption('light')
  await resolved('light')
  // No bundle: only the synchronous head script can restore this override.
  await page.route('**/assets/*.js', (r) => r.abort())
  await page.reload()
  await resolved('light')
  assert.equal(await page.locator('#root').innerHTML(), '')
  await page.unroute('**/assets/*.js')

  let prefs = { ...emptyPrefs, ui_settings: { theme: 'dark' } },
    writes = 0
  await page.route('**/api/v1/**', (r) => {
    const req = r.request()
    switch (`${req.method()} ${new URL(req.url()).pathname.slice(7)}`) {
      case 'GET /auth/me':
        return r.fulfill({ json: { id: 'u', role: 'manager', name: 'Librarian' } })
      case 'GET /me/preferences':
        return r.fulfill({ json: prefs })
      case 'POST /auth/logout':
        return r.fulfill({ status: 204 })
      case 'GET /archives':
        return r.fulfill({
          json: {
            total: 2,
            items: ['Short', 'Long title '.repeat(50)].map((title, i) => ({
              id: `a${i}`,
              title,
              labels: [],
              format: 'zip',
              page_count: 3,
            })),
          },
        })
      case 'GET /categories':
      case 'GET /libraries':
        return r.fulfill({ json: { items: [] } })
      case 'POST /auth/csrf':
        return r.fulfill({ json: { csrf_token: 'test' } })
      case 'PUT /me/preferences':
        prefs = { ...req.postDataJSON(), row_version: ++writes }
        return r.fulfill({ json: prefs })
      default:
        throw new Error(req.url())
    }
  })
  await page.goto(origin)
  await resolved('dark') // cloud overrides the device, without a PUT
  await page.locator('.book').first().waitFor()
  assert.equal(writes, 0)
  await openAccount(page)
  async function choose(mode) {
    const saved = page.waitForResponse(
      (r) => r.url().endsWith('/me/preferences') && r.request().method() === 'PUT',
    )
    await switcher.selectOption(mode)
    assert.equal((await saved).status(), 200)
    assert.equal(prefs.ui_settings.theme, mode)
    assert.equal(await page.evaluate(() => localStorage.getItem('nitold.theme')), mode)
  }
  for (const mode of ['light', 'dark']) {
    await choose(mode)
    await resolved(mode)
    for (const width of [390, 1280, 1440]) {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 })
      const mast = await page.locator('.mast').boundingBox()
      assert.ok(mast.height <= 68, `mast height ${mast.height} at ${width}px`)
      const cover = await page.locator('.cover').first().boundingBox()
      assert.ok(
        cover.y >= mast.height && cover.y <= (width === 390 ? 340 : 240),
        `cover top ${cover.y} at ${width}px`,
      )
      await assertNoHorizontalOverflow(page)
      if (width >= 1280) {
        const centers = await page
          .locator('.utility-row > :not([popover]), .view-actions > *')
          .evaluateAll((nodes) =>
            nodes.map((el) => {
              const r = el.getBoundingClientRect()
              return r.y + r.height / 2
            }),
          )
        assert.ok(
          Math.max(...centers) - Math.min(...centers) < 2,
          'desktop utility controls must share one row',
        )
      }
      const heights = await page
        .locator('.book')
        .evaluateAll((els) => els.map((el) => el.offsetHeight))
      assert.equal(heights.length, 2)
      assert.equal(heights[0], heights[1])
    }
  }
  await choose('system')
  await page.reload()
  await openAccount(page)
  assert.equal(await switcher.inputValue(), 'system')
  await resolved('dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await resolved('light')
  assert.equal(writes, 3)
  const logout = page.waitForResponse(
    (r) => r.url().endsWith('/auth/logout') && r.request().method() === 'POST',
  )
  await page.getByRole('button', { name: 'Sign out' }).click()
  assert.equal((await logout).status(), 204)
  await page.waitForURL(origin + '/login')
})

test('catalog cards, display preferences and deep-linked search/category pagination', async (t) => {
  const { page, origin } = await setup(t, { width: 390, height: 844 }, 'en')
  const keys = ['date_added:123', 'category:c', 'artist:Author', 'group:g', 'other:o', 'parody:p']
  const labels = keys.map((key, id) => ({
    id,
    normalized_key: key,
    namespace: key.split(':')[0],
    name: key.split(':')[1],
  }))
  const books = ['Short', 'A very long gallery title '.repeat(20)].map((title, i) => ({
    id: String(i),
    title,
    labels: i ? labels : [],
    can_manage: Boolean(i),
    current_page: i,
    page_count: 1,
    format: 'zip',
  }))
  let prefs = { ...emptyPrefs, ui_settings: { theme: 'dark' } },
    offline = false,
    userId = 'u'
  await page.route('**/api/v1/**', (route) => {
    const req = route.request(),
      url = new URL(req.url())
    switch (`${req.method()} ${url.pathname.slice(7)}`) {
      case 'GET /auth/me':
        return route.fulfill({ json: { id: userId, role: 'user' } })
      case 'GET /categories':
        return route.fulfill({ json: { items: [] } })
      case 'GET /me/preferences':
        return offline ? route.abort() : route.fulfill({ json: prefs })
      case 'POST /auth/csrf':
        return route.fulfill({ json: { csrf_token: 'token' } })
      case 'PUT /me/preferences': {
        const body = req.postDataJSON()
        assert.equal(body.row_version, prefs.row_version)
        if (prefs.row_version < 2) {
          prefs = {
            ...prefs,
            row_version: prefs.row_version + 1,
            reader_settings: { fit: prefs.row_version ? 'height' : 'width' },
            ui_settings: { ...prefs.ui_settings, locale: 'en' },
          }
          return route.fulfill({ status: 409, json: { code: 'conflict' } })
        }
        assert.deepEqual(body.reader_settings, { fit: 'height' })
        assert.equal(body.ui_settings.locale, 'en')
        assert.equal(body.ui_settings.theme, 'dark')
        prefs = { ...body, row_version: prefs.row_version + 1 }
        return route.fulfill({ json: prefs })
      }
      case 'GET /archives':
      case 'GET /categories/c/archives': {
        const total = url.pathname.includes('/categories/')
          ? 50
          : url.searchParams.get('q')
            ? 2
            : 400
        return route.fulfill({
          json: { items: Number(url.searchParams.get('offset')) < total ? books : [], total },
        })
      }
      default:
        return route.fulfill({ status: 204 })
    }
  })
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg"/>' }),
  )
  await page.goto(origin + '/?limit=12&offset=84')
  const pager = page.getByRole('navigation', { name: 'Bottom pagination' }),
    top = page.getByRole('navigation', { name: 'Top pagination' })
  await pager.locator('[aria-current="page"]').filter({ hasText: '8' }).waitFor()
  const book = page.locator('.book').last()
  assert.equal(await page.locator('.book').first().getByRole('progressbar').count(), 0)
  const progress = await book.getByRole('progressbar').boundingBox()
  const cover = await book.locator('.cover').boundingBox()
  assert.equal(progress.height, 3)
  assert.ok(Math.abs(progress.y + progress.height - cover.y - cover.height) < 1)
  await book.getByRole('button', { name: '2 more tags' }).click()
  await book.locator('[popover]:popover-open').getByText('other:o').waitFor()
  assert.notEqual(
    await book
      .locator(':popover-open')
      .evaluate((el) => getComputedStyle(el, '::backdrop').backgroundColor),
    'rgba(0, 0, 0, 0)',
  )
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 })
    await assertNoHorizontalOverflow(page)
    const heights = await page
      .locator('.book')
      .evaluateAll((els) => els.map((el) => el.offsetHeight))
    assert.equal(heights.length, 2)
    assert.equal(heights[0], heights[1])
    const layout = await book.evaluate((el) => {
      const tools = el.querySelector('.card-tools'),
        labels = el.querySelector('.card-labels'),
        pill = labels.querySelector('.pill'),
        text = pill.querySelector('button')
      return {
        fullWidth: pill.offsetWidth === labels.clientWidth,
        readable: text.scrollWidth === text.clientWidth,
        compact:
          tools.clientHeight === tools.querySelector('button').offsetHeight &&
          tools.scrollHeight === tools.clientHeight,
      }
    })
    assert.deepEqual(layout, { fullWidth: false, readable: true, compact: true })
  }
  // All four gestures work in overflow, close it, and use exactly the same
  // positive/negative query terms as the labels on the card.
  const more = book.getByRole('button', { name: '2 more tags' }),
    popup = book.locator('[popover]:popover-open')
  for (const [button, options, query] of [
    ['other:o', {}, 'other:o'],
    ['other:o', { button: 'right' }, '-other:o'],
    ['Exclude other:o', {}, ''],
    ['other:o', { modifiers: ['Alt'] }, '-other:o'],
  ]) {
    if (!(await popup.count())) await more.click()
    await popup.getByRole('button', { name: button, exact: true }).click(options)
    await page.waitForURL((url) => (url.searchParams.get('q') || '') === query)
    await popup.waitFor({ state: 'hidden' })
  }
  await pager.getByRole('button', { name: '1', exact: true }).waitFor()
  await page.waitForFunction(
    () => document.querySelectorAll('.pager-bottom input:disabled').length === 1,
  )
  assert.ok(await pager.getByRole('button', { name: 'Go to page' }).isDisabled())
  await page.getByRole('searchbox').fill('')
  await page.getByRole('button', { name: 'Display settings' }).click()
  await page.getByLabel('Tag priority').fill(' :Other:，\ngroup:; group')
  await page.getByLabel('Tags per card').selectOption('1')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await book.locator('.pill').getByText('other:o').waitFor()
  // Ensure it was this submission (not the following per-page update) that
  // succeeded on the third fresh CAS snapshot.
  await page.waitForFunction(
    () => JSON.parse(localStorage.getItem('nitold.browser.u')).pending.length === 0,
  )
  assert.equal(prefs.row_version, 3)
  await page.getByLabel('Galleries per page').selectOption('48')
  await pager.locator('[aria-current="page"]').filter({ hasText: '1' }).waitFor()
  await top.getByText('1 / 9', { exact: true }).waitFor()
  assert.equal(await top.locator('input').count(), 0)
  await pager.getByLabel('Page number').fill('999')
  assert.equal(await pager.getByLabel('Page number').inputValue(), '999')
  await pager.getByLabel('Page number').press('Enter')
  await pager.locator('[aria-current="page"]').filter({ hasText: '9' }).waitFor()
  assert.equal(new URL(page.url()).searchParams.get('offset'), '384')
  await page.goto(origin + '/?category=c&offset=384')
  await pager.locator('[aria-current="page"]').filter({ hasText: '2' }).waitFor()
  assert.equal(new URL(page.url()).searchParams.get('offset'), '48')
  assert.deepEqual(prefs.ui_settings.browser, {
    viewMode: 'thumbnail',
    priority: ['other', 'group'],
    maxTags: 1,
    hideTime: true,
    perPage: 48,
  })
  offline = true
  await page.reload()
  await book.locator('.pill').getByText('other:o').waitFor()
  assert.equal(await page.getByLabel('Galleries per page').inputValue(), '48')
  // A different signed-in user on the same browser has no offline cache yet.
  userId = 'other'
  await page.goto(origin + '/')
  await book.locator('.pill').getByText('artist:Author').waitFor()
  assert.equal(await page.getByLabel('Galleries per page').inputValue(), '24')
})

test('gallery search, four layouts, cross-page selection and atomic batch actions', async (t) => {
  const { page, origin } = await setup(t, { width: 1280, height: 900 }, 'en'),
    errors = [],
    writes = [],
    queries = []
  page.on('pageerror', (e) => errors.push(e.message))
  const tag = (id, key) => ({
      id,
      normalized_key: key,
      namespace: key.split(':')[0],
      name: key.split(':')[1],
      is_system: false,
    }),
    label = tag(3, 'parody:touhou project')
  const works = ['Alpha', 'Beta', 'Gamma', 'Delta', 'Epsilon', 'Final'].map((title, i) => ({
    id: String(i),
    library_id: i < 3 ? 'l' : 'other',
    can_manage: i < 3,
    title,
    // Only the manageable works share artist:a. The read-only work in the tray does not.
    labels: i < 3 ? [tag(1, 'group:g'), tag(2, 'artist:a')] : [tag(1, 'group:g')],
    is_new: true,
    page_count: 25,
    format: 'zip',
    created_at: '2024-01-01T00:00:00Z',
    description: 'Description of ' + title,
  }))
  const categories = [
      {
        id: 'c',
        library_id: 'l',
        name: 'Shelf',
        kind: 'static',
        visibility: 'shared',
        can_edit: true,
        enabled: true,
        archive_count: 1,
      },
    ],
    members = { c: ['0'] }
  let prefs = emptyPrefs
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg"/>' }),
  )
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      url = new URL(req.url()),
      path = url.pathname.slice(7),
      body = req.postDataJSON(),
      key = req.method() + ' ' + path,
      json = (v) => r.fulfill({ json: v })
    if (req.method() !== 'GET') writes.push([key, body])
    switch (key) {
      case 'GET /auth/me':
        return json({ id: 'u', role: 'manager' })
      case 'POST /auth/csrf':
        return json({ csrf_token: 't' })
      case 'GET /me/preferences':
        return json(prefs)
      case 'PUT /me/preferences':
        prefs = { ...body, row_version: prefs.row_version + 1 }
        return json(prefs)
      case 'GET /libraries':
        return json({
          items: [
            { id: 'l', name: 'Main', archive_count: 3, can_manage: true },
            { id: 'other', name: 'Other', archive_count: 3 },
          ],
        })
      case 'GET /categories':
        return json({ items: categories })
      case 'GET /labels':
        return json({ items: [{ ...label, archive_count: 3 }] })
      case 'GET /archives':
      case 'GET /categories/c/archives': {
        queries.push(url.searchParams.get('q'))
        const rows = path === '/archives' ? works : members.c.map((id) => works[Number(id)]),
          off = Number(url.searchParams.get('offset'))
        return json({
          items: rows.slice(off, off + Number(url.searchParams.get('limit'))),
          total: rows.length,
        })
      }
      case 'GET /plugins/configs':
        assert.equal(url.searchParams.has('library_id'), false)
        return json({ items: [{ id: 'tagger', library_id: null, name: 'Tagger', enabled: true }] })
      case 'POST /plugins/batch':
        return r.fulfill({ status: 202, json: { job: { id: 'batch-job' } } })
      case 'POST /categories/memberships':
        return json({
          counts: Object.fromEntries(
            Object.entries(members).map(([c, ids]) => [
              c,
              ids.filter((id) => body.archive_ids.includes(id)).length,
            ]),
          ),
        })
      case 'POST /categories/c/archives':
      case 'POST /categories/created/archives': {
        const c = path.split('/')[2]
        members[c] = [...new Set([...(members[c] || []), ...body.archive_ids])]
        return json({ added: body.archive_ids.length })
      }
      case 'POST /categories/c/archives/remove':
        members.c = members.c.filter((id) => !body.archive_ids.includes(id))
        return json({ removed: body.archive_ids.length })
      case 'POST /categories': {
        const c = { ...body, id: 'created', can_edit: true, enabled: true }
        categories.push(c)
        return json(c)
      }
      case 'PUT /categories/c/order':
        members.c = [
          ...members.c.filter((id) => !body.archive_ids.includes(id)),
          ...body.archive_ids,
        ]
        return r.fulfill({ status: 204 })
      case 'POST /archives/batch-labels':
      case 'PUT /archives/batch-favorite':
      case 'PUT /archives/batch-read-status':
        return json({ updated: body.archive_ids.length })
      default:
        errors.push(key)
        return r.fulfill({ status: 404, json: {} })
    }
  })
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true }),
    search = page.getByLabel('Search works'),
    view = page.getByRole('group', { name: 'Gallery view' }),
    bar = page.locator('.batch-bar'),
    top = page.getByRole('navigation', { name: 'Top pagination' }),
    bottom = page.getByRole('navigation', { name: 'Bottom pagination' })
  await page.goto(origin + '/?limit=3')
  await page.locator('article.book').first().waitFor()
  assert.equal(await page.locator('.filters .chips button').count(), 0)
  for (const width of [390, 1280, 1440]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 })
    for (const mode of ['minimal', 'compact', 'extended', 'thumbnail']) {
      const segment = view.getByRole('button', {
        name: mode === 'thumbnail' ? 'Thumbnails' : mode,
        exact: false,
      })
      await segment.click()
      assert.equal(await segment.getAttribute('aria-pressed'), 'true')
      const row = page.locator(mode === 'thumbnail' ? 'article.book' : 'article.' + mode).first()
      await row.waitFor()
      assert.equal(
        await row.getByLabel('Read Alpha', { exact: true }).getAttribute('href'),
        '/read/0',
      )
      assert.equal(await row.locator('.book-title').getAttribute('href'), '/archives/0')
      await assertNoHorizontalOverflow(page)
      if (mode === 'extended')
        assert.deepEqual(await row.locator('.tag-group strong').allTextContents(), [
          'artist',
          'group',
        ])
      if (mode === 'minimal' && width === 1280) {
        assert.equal(await row.locator('img').count(), 0)
        await row.locator('.work-title').hover()
        await row.locator('.hover-cover').waitFor()
      }
    }
  }
  const suggestion = page.getByRole('option', { name: 'parody:touhou project 3' })
  for (const q of ['', 'artist:a, ']) {
    await search.focus()
    await search.fill(q)
    await suggestion.waitFor() // test after empty-prefix results have arrived
    await search.press('Tab')
    assert.equal(await search.inputValue(), q)
    assert.ok(await btn('Search').evaluate((el) => el === document.activeElement))
  }
  await search.fill('')
  await suggestion.waitFor()
  await search.press('ArrowDown') // explicit choice still works with an empty prefix
  await search.press('Tab')
  await page.waitForURL((url) => url.searchParams.get('q') === 'parody:"touhou project" ')
  await search.fill('artist:a, -parody:"touhou pro')
  await search.press('Control+a') // keep native text selection in an editable field
  assert.ok(
    await search.evaluate((el) => el.selectionStart === 0 && el.selectionEnd === el.value.length),
  )
  assert.equal(await bar.count(), 0)
  await search.press('End')
  await page.getByRole('option', { name: 'parody:touhou project 3' }).waitFor()
  await search.press('Tab')
  await page.waitForURL(
    (url) => url.searchParams.get('q') === 'artist:a, -parody:"touhou project" ',
  )
  await page.waitForFunction(
    () => document.querySelector('#search').value === 'artist:a, -parody:"touhou project" ',
  )
  await search.press('Enter')
  await page.getByLabel('New Only', { exact: true }).click()
  await page.waitForURL((url) => url.searchParams.get('newonly') === '1')
  await page.getByLabel('Untagged Only', { exact: true }).click()
  await page.waitForURL((url) => url.searchParams.get('untaggedonly') === '1')
  await btn('Search').click()
  await btn('Save search as dynamic category').click()
  const dialog = page.getByRole('dialog')
  assert.equal(
    await dialog.getByRole('combobox', { name: 'Type', exact: true }).inputValue(),
    'dynamic',
  )
  assert.match(
    await dialog.getByLabel('Search query', { exact: false }).inputValue(),
    /new:true AND untag/,
  )
  await btn('Close', dialog).click()
  assert.ok(queries.some((q) => q?.includes('new:true AND untag')))
  assert.equal(new URL(page.url()).searchParams.get('untaggedonly'), '1')
  await btn('Clear').click()
  for (const k of ['offset', 'category', 'newonly', 'untaggedonly', 'q'])
    assert.equal(new URL(page.url()).searchParams.has(k), false)
  const title = (n) => page.locator('article .book-title').nth(n)
  const check = (n) => page.locator('article .work-check').nth(n)
  const multi = btn('Multi-select')
  const catalogUrl = page.url()
  await page
    .context()
    .route('**/archives/0', (route) =>
      route.fulfill({ contentType: 'text/html', body: '<title>Overview</title>' }),
    )
  const popupTab = page.context().waitForEvent('page')
  await title(0).click({ modifiers: ['Control'] })
  const tab = await popupTab
  await tab.waitForURL(origin + '/archives/0')
  await tab.close()
  await page
    .locator('article .book-body')
    .first()
    .click({ position: { x: 2, y: 2 } })
  assert.equal(page.url(), catalogUrl)
  assert.equal(await bar.count(), 0)
  await multi.focus()
  await title(0).evaluate((el) => window.getSelection().selectAllChildren(el))
  await page.keyboard.press('Control+a')
  assert.equal(await bar.count(), 0, 'leave text selection to the browser')
  await page.evaluate(() => window.getSelection().removeAllRanges())
  await check(0).click()
  assert.equal(await multi.getAttribute('aria-pressed'), 'true')
  await multi.click()
  await bar.waitFor({ state: 'detached' })
  assert.ok(!(await check(0).isChecked()))
  // A library or search change discards the batch, even if the API returns overlapping IDs.
  const library = page.getByLabel('Select library', { exact: true })
  await check(0).click()
  await library.selectOption('other')
  await bar.waitFor({ state: 'detached' })
  await library.selectOption('')
  await check(0).click()
  await search.fill('Alpha')
  await bar.waitFor({ state: 'detached' })
  await btn('Clear').click()
  await check(0).click()
  await bar.getByText('1 selected').waitFor()
  await title(2).click({ modifiers: ['Shift'] })
  await bar.getByText('3 selected').waitFor()
  await page.setViewportSize({ width: 390, height: 844 })
  await assertNoHorizontalOverflow(page)
  await page.setViewportSize({ width: 1280, height: 900 })
  await btn('Next page', top).click()
  await top.getByText('2 / 2', { exact: true }).waitFor()
  await bottom.locator('[aria-current="page"]').filter({ hasText: '2' }).waitFor()
  await bar.getByText('3 selected (3 on other pages)').waitFor()
  await title(0).click()
  await bar.getByText('4 selected').click()
  await page.getByRole('button', { name: 'Deselect Delta' }).click()
  await bar.getByText('3 selected').waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('checkbox', { name: 'Select Delta' }).click()
  await bar.getByText('4 selected').click()
  await page.getByRole('button', { name: 'Deselect Delta' }).waitFor()
  await page.keyboard.press('Escape')
  await bar.getByText('4 selected').waitFor()
  assert.equal(await page.locator(':popover-open').count(), 0)
  await btn('Batch categories', bar).click()
  const popup = page.locator(':popover-open'),
    shelf = popup.getByRole('checkbox', { name: 'Shelf' })
  await shelf.waitFor()
  assert.ok(await shelf.evaluate((e) => e.indeterminate))
  await shelf.click()
  await popup.getByRole('checkbox', { name: 'Shelf', checked: true }).waitFor()
  assert.deepEqual(members.c, ['0', '1', '2'])
  await popup.getByLabel('Filter categories').fill('missing')
  assert.equal(await shelf.count(), 0)
  await popup.getByLabel('Filter categories').fill('')
  const other = popup.getByRole('group', { name: 'Other' })
  await other.getByLabel('New category').fill('New shelf')
  await btn('+ Create and add', other).click()
  await other.getByRole('checkbox', { name: 'New shelf', checked: true }).waitFor()
  assert.deepEqual(members.created, ['3'])
  await page.keyboard.press('Escape')
  await btn('Run plugin', bar).click()
  await dialog.getByLabel('Run mode').selectOption('apply')
  await checkPluginLayout(page)
  await btn('Start batch job', dialog).click()
  await dialog.getByText(/Batch job queued/).waitFor()
  assert.equal(
    await dialog.getByRole('link', { name: /Background jobs/ }).getAttribute('href'),
    '/admin?tab=jobs',
  )
  assert.deepEqual(writes.find(([k]) => k === 'POST /plugins/batch')[1], {
    config_id: 'tagger',
    archive_ids: ['0', '1', '2'],
    dry_run: false,
  })
  await btn('Close', dialog).click()
  await btn('Edit tags (3/4)', bar).click()
  const batchTag = dialog.getByLabel('Add tag')
  await batchTag.focus()
  await dialog.getByRole('option').waitFor()
  await batchTag.press('Tab')
  assert.ok(await batchTag.evaluate((el) => el !== document.activeElement))
  assert.ok(await btn('Save', dialog).isDisabled(), 'tabbing away must not queue a tag')
  await batchTag.fill('parody:to')
  await dialog.getByRole('option').waitFor()
  await dialog.getByLabel('Add tag').press('Tab')
  await dialog.getByLabel('artist:a').check()
  await btn('Save', dialog).click()
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(writes.find(([k]) => k === 'POST /archives/batch-labels')[1], {
    archive_ids: ['0', '1', '2'],
    add_labels: ['parody:touhou project'],
    remove_labels: ['artist:a'],
  })
  await view.getByRole('button', { name: 'Compact' }).click()
  await check(1).click()
  await btn('Invert page', bar).click()
  await bar.getByText('2 selected').waitFor()
  await page.keyboard.press('Escape')
  await bar.waitFor({ state: 'detached' })
  const workCheck = page.getByRole('checkbox', { name: 'Select Delta' })
  await workCheck.click()
  assert.ok(await workCheck.evaluate((el) => el === document.activeElement))
  await page.keyboard.press('Control+a')
  await bar.getByText('1 selected').waitFor() // checkbox still has focus
  await page.evaluate(() => window.getSelection().removeAllRanges())
  await multi.press('Control+a')
  await bar.getByText('3 selected').waitFor()
  await btn('Add to favorites', bar).click()
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(writes.find(([k]) => k === 'PUT /archives/batch-favorite')[1], {
    archive_ids: ['3', '4', '5'],
    is_favorite: true,
  })
  await multi.press('Meta+a')
  await bar.getByText('3 selected').waitFor()
  await page.keyboard.press('Escape')
  await bar.waitFor({ state: 'detached' })
  await btn('Multi-select').click()
  await title(1).click()
  await btn('Mark as read', bar).click()
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(writes.find(([k]) => k === 'PUT /archives/batch-read-status')[1], {
    archive_ids: ['4'],
    read_status: 'read',
  })
  await page.goto(origin + '/?category=c&limit=2')
  await btn('Adjust order').click()
  await dialog.locator('li').last().dragTo(dialog.locator('li').first())
  await dialog.locator('li').first().filter({ hasText: 'Gamma' }).waitFor()
  await btn('Cancel', dialog).click()
  assert.deepEqual(members.c, ['0', '1', '2'])
  await btn('Adjust order').click()
  await dialog.getByLabel('Move Gamma up').click()
  await btn('Save', dialog).click()
  await dialog.waitFor({ state: 'detached' })
  assert.deepEqual(members.c, ['0', '2', '1'])
  await check(0).click()
  await btn('Remove from this category', bar).click()
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(members.c, ['2', '1'])
  await page.goto(
    origin +
      '/?library_id=l&sort=title&limit=2&offset=2&category=c&q=pages:25&newonly=1&untaggedonly=1',
  )
  await btn('Clear').click()
  await page.waitForURL((url) => url.search === '?library_id=l&sort=title&limit=2')
  assert.deepEqual(errors, [])
})

test('admin edits a library and must confirm before deleting its records', async (t) => {
  const { page, origin } = await setup(t, { width: 390, height: 844 }, 'en-US')
  const lib = {
    id: 'lib',
    name: 'Books',
    root_path: 'old',
    default_label_visible: true,
    grants: [],
  }
  let deleted = false,
    deleteAttempts = 0
  const patches = []
  await page.route('**/api/v1/**', (route) => {
    const req = route.request()
    switch (`${req.method()} ${new URL(req.url()).pathname.slice(7)}`) {
      case 'GET /auth/me':
        return route.fulfill({ json: { id: 'u', role: 'admin' } })
      case 'GET /me/preferences':
        return route.fulfill({ json: emptyPrefs })
      case 'GET /admin/users':
      case 'GET /admin/groups':
      case 'GET /jobs':
        return route.fulfill({ json: { items: [] } })
      case 'GET /libraries':
        return route.fulfill({ json: { items: deleted ? [] : [{ ...lib, archive_count: 0 }] } })
      case 'GET /admin/libraries':
        return route.fulfill({ json: { items: deleted ? [] : [lib] } })
      case 'POST /auth/csrf':
        return route.fulfill({ json: { csrf_token: 'token' } })
      case 'PATCH /admin/libraries/lib':
        patches.push(req.postDataJSON())
        Object.assign(lib, req.postDataJSON())
        return route.fulfill({ json: lib })
      case 'DELETE /admin/libraries/lib':
        if (++deleteAttempts === 1)
          return route.fulfill({ status: 409, json: { code: 'library_busy' } })
        deleted = true
        return route.fulfill({ status: 204 })
      default:
        throw new Error('Unexpected request: ' + req.url())
    }
  })
  await page.goto(origin + '/admin')
  const panel = page
    .locator('section.panel')
    .filter({ has: page.getByRole('heading', { level: 2 }) })
  await page.getByRole('button', { name: '+ Create library' }).click()
  const create = page.getByRole('dialog', { name: 'Create library' })
  await create.getByLabel('Name', { exact: true }).fill('Draft')
  await assertNoHorizontalOverflow(page)
  await create.getByRole('button', { name: 'Cancel' }).click()
  await create.waitFor({ state: 'detached' })
  const click = (name) => panel.getByRole('button', { name, exact: true }).click()
  await click('Edit / Rename')
  const name = panel.getByLabel('Name', { exact: true })
  await name.fill('Discard me')
  await click('Cancel')
  await click('Edit / Rename')
  assert.equal(await name.inputValue(), 'Books')
  await name.fill('New name')
  await panel.getByLabel('Relative path').fill('new')
  await panel.getByLabel('Tags visible by default').uncheck()
  await panel.getByLabel('Add a date_added timestamp').check()
  await click('Save')
  await panel.getByRole('heading', { name: 'New name' }).waitFor()
  assert.deepEqual(patches, [
    {
      name: 'New name',
      root_path: 'new',
      default_label_visible: false,
      auto_timestamp_new_archives: true,
    },
  ])
  await panel.getByText('Automatic timestamp: on').waitFor()
  await click('Delete')
  await panel.getByText('Original files on disk will not be deleted or modified.').waitFor()
  await click('Cancel')
  await click('Delete')
  assert.equal(deleteAttempts, 0)
  await click('Confirm delete')
  await panel.getByRole('alert').filter({ hasText: 'This library is busy' }).waitFor()
  await click('Confirm delete')
  await panel.waitFor({ state: 'detached' })
  assert.equal(deleted, true)
  assert.equal(deleteAttempts, 2)
})
