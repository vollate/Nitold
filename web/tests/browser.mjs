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
import { readerSettings } from '../src/reader/settings.ts'

async function setup(t, viewport, locale = 'zh-CN', plugins = [], contextOptions = {}) {
  const server = await preview({
    plugins,
    preview: { host: '127.0.0.1', port: 0 },
    logLevel: 'error',
  })
  t.after(() => server.close())
  const origin = 'http://127.0.0.1:' + server.httpServer.address().port
  const browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      execFileSync('which', ['google-chrome'], { encoding: 'utf8' }).trim(),
  })
  t.after(() => browser.close())
  const context = await browser.newContext({ viewport, locale, ...contextOptions })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  return { origin, page }
}

async function tagColor(locator) {
  return locator.evaluate((el) => getComputedStyle(el).getPropertyValue('--tag-color').trim())
}

async function assertBordered(control) {
  await control.waitFor()
  const { borderTopWidth, borderTopColor, height } = await control.evaluate((el) => {
    const style = getComputedStyle(el)
    return {
      borderTopWidth: style.borderTopWidth,
      borderTopColor: style.borderTopColor,
      height: style.height,
    }
  })
  assert.notEqual(borderTopWidth, '0px', String(control))
  assert.notEqual(borderTopColor, 'rgba(0, 0, 0, 0)', String(control))
  return height
}

async function controlSize(control) {
  return control.evaluate((el) => {
    const { width, height } = el.getBoundingClientRect()
    return { width, height }
  })
}

async function assertArchiveActions(page) {
  const buttons = page.locator('.archive-actions > button')
  const heights = await Promise.all((await buttons.all()).map(assertBordered))
  assert.equal(new Set(heights).size, 1)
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

async function clickDrawerBackdrop(page) {
  await page.locator('.drawer-backdrop').click({ position: { x: 4, y: 20 } })
}

async function openAccount(page) {
  await page.getByRole('banner').locator('.account-trigger').click()
  await page.locator('.account-menu:popover-open').waitFor()
}

async function openSettings(page, name = zhCN['shell.settings']) {
  await openAccount(page)
  await page.locator('#account-menu').getByRole('link', { name }).click()
}

const layoutViewports = [
  { width: 390, height: 844 },
  { width: 1280, height: 900 },
]

async function resizeCatalog(page, width) {
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 })
  // The responsive sidebar can still be collapsing when the viewport resize resolves.
  await page.waitForFunction(() => {
    const fold = document.querySelector('.category-fold')
    return matchMedia('(max-width: 800px)').matches
      ? fold.inert && fold.getBoundingClientRect().height === 0
      : !fold.inert
  })
}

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
    for (const el of await page
      .locator('dialog[open], .batch-bar, .plugin-row[open], .plugin-row-summary')
      .all())
      assert.ok(
        await el.evaluate((n) => n.scrollWidth <= n.clientWidth),
        `plugin surface overflows at ${vp.width}`,
      )
  }
  await page.setViewportSize(original)
}

const emptyPrefs = { reader_settings: {}, ui_settings: {}, row_version: 0 }
const settingsButton = (page) => page.locator('[aria-controls="reader-settings"]')
async function assertFitHeight(page, count) {
  const reader = page.locator('.reader[data-display-mode="normal"]')
  const images = reader.locator('.fit-height .sheets img')
  await images.nth(count - 1).waitFor()
  const { head, foot, canvas, rects } = await reader.evaluate((el) => ({
    head: el.querySelector('.reader-head').getBoundingClientRect().bottom,
    foot: el.querySelector('.reader-foot').getBoundingClientRect().top,
    canvas: el.querySelector('.canvas').getBoundingClientRect().height,
    rects: [...el.querySelectorAll('.sheets img')].map((img) =>
      img.getBoundingClientRect().toJSON(),
    ),
  }))
  assert.equal(rects.length, count)
  assert.ok(canvas > 0 && Math.abs(canvas - (foot - head)) <= 1)
  for (const img of rects) {
    assert.ok(img.top >= head - 1, `image top ${img.top} behind header ${head}`)
    assert.ok(img.bottom <= foot + 1, `image bottom ${img.bottom} behind footer ${foot}`)
    assert.ok(Math.abs(img.height - canvas) <= 1 && img.width > 0)
  }
}

async function assertBars(page, visible) {
  await page.waitForFunction((visible) => {
    const bars = [...document.querySelectorAll('.reader-head, .reader-foot')]
    return (
      document.querySelector('.reader')?.dataset.barsVisible === String(visible) &&
      bars.length === 2 &&
      bars.every((bar) => {
        const style = getComputedStyle(bar)
        return (
          bar.inert === !visible &&
          style.visibility === (visible ? 'visible' : 'hidden') &&
          style.opacity === (visible ? '1' : '0') &&
          (style.pointerEvents !== 'none') === visible
        )
      })
    )
  }, visible)
}

function archiveSettingsFixture() {
  const rows = new Map()
  return async (route) => {
    const key = route.request().url()
    let row = rows.get(key) ?? { settings: {}, row_version: 0 }
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON()
      if (body.row_version !== row.row_version) return route.fulfill({ status: 409, json: {} })
      row = { settings: body.settings, row_version: row.row_version + 1 }
      rows.set(key, row)
    }
    return route.fulfill({ json: row })
  }
}

test('overview preserves the catalog query and shares paged thumbnails and cover changes with the reader', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const a = {
    id: 'atlas',
    library_id: 'lib',
    title: 'Night atlas',
    description: 'A guide to the sky.',
    source_url: 'https://example.org/sky',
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
  const sky = a.labels[0]
  const patch = { title: 'Atlas of stars', addLabels: [{ namespace: 'artist', value: 'sky' }] }
  const run = {
    id: 'direct-run',
    archive_id: a.id,
    status: 'succeeded',
    apply_status: 'applied',
    logs: [{ level: 'info', message: 'Updated metadata' }],
    patch_diff: { before: { title: a.title }, patch },
  }
  const star = {
    id: 2,
    namespace: 'topic',
    name: 'stars',
    normalized_key: 'topic:stars',
    archive_count: 3,
  }
  const configsRequested = []
  const runGate = Promise.withResolvers()
  let attempts = 0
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
    if (path === '/me/preferences')
      json = { ...emptyPrefs, ui_settings: { browser: { tagColors: { artist: '#1278df' } } } }
    if (path === '/archives') json = { total: 1, items: [a] }
    if (path === '/plugins/configs') {
      configsRequested.push(new URL(req.url()).searchParams.get('library_id'))
      json = {
        runtime: { enabled: true, available: true },
        items: [
          {
            id: 'tagger',
            library_id: null,
            name: 'Tagger',
            enabled: true,
            input_schema: {
              type: 'object',
              properties: {
                topic: { type: 'string', title: 'Topic' },
                replace: { type: 'boolean', title: 'Replace' },
                priority: { type: 'integer', title: 'Priority', enum: [0, 2] },
                weight: { type: 'number', title: 'Weight' },
                unused: { type: 'string' },
              },
              required: ['topic'],
              additionalProperties: false,
            },
          },
        ],
      }
    }
    if (path === '/plugins/runs' && req.method() === 'POST') {
      assert.deepEqual(req.postDataJSON(), {
        config_id: 'tagger',
        archive_id: a.id,
        dry_run: false,
        input: { topic: 'stars', replace: false, priority: 0, weight: 0.5 },
      })
      if (++attempts === 1)
        return r.fulfill({
          status: 201,
          json: {
            ...run,
            status: 'failed',
            apply_status: 'none',
            error_code: 'execution_failed',
            logs: [
              {
                level: 'error',
                message: 'Request timed out',
                fields: { retry: false, attempts: 1 },
              },
            ],
          },
        })
      return runGate.promise.then(() => {
        a.title = patch.title
        a.labels.push(sky)
        return r.fulfill({ json: run })
      })
    }
    assert.ok(!path.startsWith('/plugins/runs/'), 'new runs require no decision requests')
    if (path === '/labels') {
      assert.equal(new URL(req.url()).searchParams.get('library_id'), 'lib')
      json = { items: [star] }
    }
    if (path === '/categories/memberships') json = { counts: {} }
    if (path === '/archives/atlas') {
      if (req.method() === 'PATCH') {
        assert.equal(req.headers()['x-csrf-token'], 'token')
        const body = req.postDataJSON()
        patches.push(body)
        const { add_labels, remove_labels, ...fields } = body
        if (add_labels) a.labels.push(star)
        if (remove_labels)
          a.labels = a.labels.filter((l) => !remove_labels.includes(l.normalized_key))
        Object.assign(a, fields)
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
  await page.goto(origin + '/?q=atlas&library_id=context')
  await page.getByRole('link', { name: a.title, exact: true }).click()
  assert.equal(new URL(page.url()).pathname, '/archives/atlas')
  await page.getByRole('heading', { name: 'Night atlas' }).waitFor()
  assert.equal(
    await page.getByRole('link', { name: 'Continue reading' }).getAttribute('href'),
    '/read/atlas',
  )
  for (const name of ['Sky', 'artist:sky']) {
    if (name === 'artist:sky') await page.getByRole('button', { name: 'Edit metadata' }).click()
    const tag = page.getByRole('link', { name, exact: true })
    assert.equal(await tagColor(tag), '#1278df')
    assert.equal(await tag.getAttribute('href'), '/?q=artist%3Asky&library_id=context')
    await tag.click()
    await page.waitForURL(origin + '/?q=artist%3Asky&library_id=context')
    assert.equal(await page.locator('#search').inputValue(), 'artist:sky')
    await page.goBack()
    await page.getByRole('heading', { name: 'Night atlas' }).waitFor()
  }
  const source = page.getByRole('link', { name: /Source URL/ })
  assert.equal(await source.getAttribute('href'), a.source_url)
  assert.equal(await source.getAttribute('target'), '_blank')
  assert.equal(await source.getAttribute('rel'), 'noopener noreferrer')
  const metadata = page.getByRole('region', { name: 'Edit metadata' })
  await metadata.getByRole('group', { name: 'Tags' }).getByRole('combobox').waitFor()
  const title = metadata.getByLabel('Title', { exact: true })
  const tag = metadata.getByRole('combobox', { name: 'Add tag' })
  const save = metadata.getByRole('button', { name: 'Save changes' })
  assert.equal(await metadata.getByLabel('Auto-save').isChecked(), false)
  assert.ok(await save.isDisabled())
  await title.fill(' ')
  assert.ok(await save.isDisabled())
  await metadata.getByText('Title is required.').waitFor()
  await title.fill('Discard me')
  await metadata.getByTitle('Remove artist:sky').click()
  await tag.fill('new')
  await tag.press('Enter')
  await metadata.locator('.pill.pending').getByText('new').waitFor()
  await tag.fill('not yet added')
  const discard = metadata.getByRole('button', { name: 'Discard changes' })
  await assertBordered(discard)
  await discard.click()
  await metadata.locator('.dialog-actions .ghost').click()
  assert.equal(await title.inputValue(), 'Discard me')
  await discard.click()
  await metadata.locator('.dialog-actions .danger').click()
  assert.equal(await title.inputValue(), a.title)
  assert.equal(await tag.inputValue(), '')
  assert.equal(await metadata.locator('.pill.pending').count(), 0)
  assert.ok(await metadata.getByTitle('Remove artist:sky').isVisible())
  assert.ok(await save.isDisabled())
  await title.fill('Revised atlas')
  await metadata.getByRole('textbox', { name: /^Description/ }).fill('Revised guide')
  await page.getByRole('button', { name: 'Page thumbnails' }).click()
  await page.waitForURL(origin + '/archives/atlas')
  await page.goBack()
  await page.waitForURL(origin + '/archives/atlas?tab=edit')
  await page.getByText('Unsaved draft', { exact: true }).waitFor()
  for (const invalid of ['untag', ':untag']) {
    await tag.fill(invalid)
    await tag.press('Enter')
    await page.getByRole('alert').waitFor()
  }
  await tag.fill('topic:st')
  await page.getByRole('option', { name: 'topic:stars 3' }).click()
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByTitle('Remove topic:stars').click()
  await page.getByTitle('Remove topic:stars').waitFor({ state: 'detached' })
  await tag.fill('topic:st')
  await page.getByRole('option', { name: 'topic:stars 3' }).waitFor()
  await tag.press('ArrowDown')
  await tag.press('Enter')
  assert.equal(await tag.inputValue(), '')
  await metadata.getByTitle('Remove artist:sky').click()
  assert.equal(page.url(), origin + '/archives/atlas?tab=edit')
  assert.deepEqual(patches, [], 'tag Enter and remove must not save the draft')
  await save.click()
  await metadata.getByText('Changes saved', { exact: true }).waitFor()
  await page.getByRole('heading', { name: 'Revised atlas' }).waitFor()
  await page.locator('.overview-hero .desc').getByText('Revised guide').waitFor()
  assert.deepEqual(patches.splice(0), [
    {
      title: 'Revised atlas',
      description: 'Revised guide',
      add_labels: ['topic:stars'],
      remove_labels: ['artist:sky'],
    },
  ])
  await page.getByRole('button', { name: 'Page thumbnails' }).click()
  const runPlugin = page.locator('.overview-actions').getByRole('button', { name: 'Run plugin' })
  assert.ok(await runPlugin.isVisible())
  await runPlugin.click()
  const pluginDialog = page.getByRole('dialog', { name: 'Run plugin' })
  const topic = pluginDialog.getByRole('textbox', { name: 'Topic' })
  await topic.fill('temporary')
  await clickBackdrop(page, pluginDialog)
  await pluginDialog.waitFor({ state: 'detached' })
  await runPlugin.click()
  assert.equal(await topic.inputValue(), '', 'oneshot inputs must not survive reopening')
  assert.ok(await topic.evaluate((el) => el.validity.valueMissing))
  await topic.fill('stars')
  await pluginDialog.getByLabel('Replace').selectOption({ label: 'false' })
  await pluginDialog.getByLabel('Priority').selectOption({ label: '0' })
  await pluginDialog.getByLabel('Weight').fill('0.5')
  await checkPluginLayout(page)
  assert.equal(await pluginDialog.getByRole('button', { name: /Dry run/ }).count(), 0)
  await pluginDialog.getByRole('button', { name: 'Run', exact: true }).click()
  await pluginDialog.getByRole('alert').getByText('execution_failed').waitFor()
  assert.match(await pluginDialog.getByRole('alert').innerText(), /Failed/)
  const failedLogs = pluginDialog.locator('.plugin-logs')
  await failedLogs.getByText('ERROR', { exact: true }).waitFor()
  await failedLogs.getByText('Request timed out', { exact: true }).waitFor()
  assert.doesNotMatch(await failedLogs.innerText(), /retry=false/)
  await failedLogs.locator('summary').click()
  await failedLogs.getByText('retry=false', { exact: true }).waitFor()
  await failedLogs.getByText('attempts=1', { exact: true }).waitFor()
  assert.ok(await pluginDialog.getByLabel('Configuration').isEnabled())
  assert.equal(await pluginDialog.getByRole('button', { name: 'Apply changes' }).count(), 0)
  await pluginDialog.getByRole('button', { name: 'Retry' }).click()
  await pluginDialog.locator('fieldset.plugin-form:disabled').waitFor()
  await clickBackdrop(page, pluginDialog)
  assert.ok(await pluginDialog.isVisible(), 'a pending mutation must keep the dialog open')
  runGate.resolve()
  await pluginDialog
    .locator('.notice[role=status]')
    .filter({ hasText: 'Plugin changes applied.' })
    .waitFor()
  await pluginDialog.getByText('+ artist:sky', { exact: true }).waitFor()
  await pluginDialog.getByText('Atlas of stars', { exact: true }).waitFor()
  await pluginDialog.locator('.plugin-logs').getByText('Updated metadata').waitFor()
  assert.equal(await pluginDialog.getByRole('button', { name: /Apply|Discard|Dry run/ }).count(), 0)
  assert.deepEqual(await pluginDialog.locator('.dialog-actions button').allTextContents(), [
    'Close',
  ])
  await page.locator('.overview-hero h1').filter({ hasText: 'Atlas of stars' }).waitFor()
  await page.locator('.overview-hero .tag-link').filter({ hasText: 'Sky' }).waitFor()
  assert.ok(configsRequested.every((id) => id === a.library_id))
  await checkPluginLayout(page)
  await pluginDialog.locator('.dialog-actions button').click()
  await page.getByRole('heading', { name: 'Atlas of stars' }).waitFor()
  assert.equal(await page.locator('.page-grid img').count(), 30)
  assert.equal(await page.locator('.page-grid img').first().getAttribute('loading'), 'lazy')
  const tile = (n) =>
    page.locator('.page-tile').filter({ has: page.getByLabel(`Page ${n}`, { exact: true }) })
  async function changeCover(n) {
    const thumb = tile(n).locator('.page-thumb')
    await page.getByRole('button', { name: 'Change cover' }).click()
    await page.getByText('Click any page to set as cover').waitFor()
    await thumb.click()
    await tile(n).getByText('Cover', { exact: true }).waitFor()
    assert.deepEqual(patches.at(-1), { cover_page_no: n })
    assert.equal(await page.locator('.page-grid[data-picking-cover]').count(), 0)
  }
  await tile(1).getByText('Cover', { exact: true }).waitFor()
  await checkResponsiveLayout(page)
  for (const range of ['1–30', '31–60', '61–64'])
    assert.equal(await page.getByRole('button', { name: range }).count(), 2)
  assert.equal(await page.getByRole('button', { name: 'Set as cover' }).count(), 0)
  await page
    .getByRole('navigation', { name: 'Bottom pagination' })
    .getByRole('button', { name: 'Next page' })
    .click()
  await tile(32).waitFor()
  await page.getByRole('button', { name: 'Edit metadata' }).click()
  await page.getByRole('button', { name: 'Page thumbnails' }).click()
  assert.deepEqual(await page.locator('.overview-pager [aria-current="page"]').allTextContents(), [
    '31–60',
    '31–60',
  ])
  await changeCover(32)
  await page.getByText('Cover updated', { exact: true }).waitFor()
  assert.equal(await page.getByRole('button', { name: 'Set as cover' }).count(), 0)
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
  }
  await dialog.evaluate((el) => (el.scrollTop = el.scrollHeight))
  const overviewClose = dialog.getByRole('button', { name: 'Close', exact: true })
  await overviewClose.click({ trial: true })
  await dialog
    .getByRole('navigation', { name: 'Bottom pagination' })
    .getByRole('button', { name: '61–64' })
    .click()
  await page.waitForFunction(
    () => document.querySelector('dialog.overview-dialog')?.scrollTop === 0,
  )
  assert.equal(await dialog.locator('.page-thumb').count(), 4)
  await changeCover(64)
  assert.deepEqual(patches, [{ cover_page_no: 32 }, { cover_page_no: 64 }])
  await tile(64).getByRole('button', { name: 'Page 64' }).click()
  await dialog.waitFor({ state: 'detached' })
  assert.equal(await range.inputValue(), '64')
  const headerOverview = page.locator('.reader-head').getByRole('button', { name: 'Overview (O)' })
  await checkResponsiveLayout(page)
  await headerOverview.click()
  await dialog.getByRole('button', { name: 'Change cover' }).click()
  assert.ok(await tile(64).locator('.page-thumb').isDisabled())
  await page.keyboard.press('Escape')
  await dialog.getByRole('button', { name: 'Change cover' }).waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await headerOverview.click()
  await overviewClose.click()
  await dialog.waitFor({ state: 'detached' })
  await headerOverview.click()
  await clickBackdrop(page, dialog)
  await dialog.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  const drawer = page.locator('aside.drawer')
  await drawer.waitFor()
  for (const viewport of layoutViewports) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
    assert.ok(await drawer.evaluate((el) => el.scrollWidth <= el.clientWidth))
  }
  assert.equal(
    await drawer.getByRole('link', { name: /Source URL/ }).getAttribute('href'),
    a.source_url,
  )
  assert.equal(await tagColor(drawer.getByRole('link', { name: 'artist:sky' })), '#1278df')
  await drawer
    .getByRole('region', { name: 'Edit metadata' })
    .getByRole('group', { name: 'Tags' })
    .waitFor()
  assert.equal(await drawer.locator('.desc, textarea').count(), 0)
  assert.equal(await drawer.getByText('Revised guide').count(), 0)
  await drawer.getByLabel('Title', { exact: true }).fill('  Star atlas  ')
  await drawer.getByRole('button', { name: 'Save changes' }).click()
  await drawer.getByText('Changes saved', { exact: true }).waitFor()
  assert.deepEqual(patches.at(-1), { title: 'Star atlas' })
  assert.equal(a.description, 'Revised guide')
  const drawerTag = drawer.getByRole('combobox', { name: 'Add tag' })
  await drawerTag.focus()
  assert.equal(await drawerTag.getAttribute('aria-expanded'), 'false')
  await drawerTag.fill('topic:st')
  await drawer.getByRole('option', { name: 'topic:stars 3' }).click()
  assert.equal(await drawerTag.inputValue(), 'topic:stars')
  await drawer.evaluate((el) => (el.scrollTop = el.scrollHeight))
  await drawer.getByRole('button', { name: 'Close' }).click({ trial: true })
  assert.equal(await drawer.locator('.locale-switcher, .locale-control').count(), 0)
  await clickDrawerBackdrop(page)
  await drawer.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  await headerOverview.click()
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
  const returnToOverview = page.getByRole('link', { name: 'Overview', exact: true })
  await returnToOverview.click()
  await page.waitForURL(origin + '/archives/atlas')
  await page.getByRole('heading', { name: 'Star atlas' }).waitFor()
  await page.locator('.overview-hero .desc').getByText('Revised guide').waitFor()
  assert.deepEqual(await page.locator('.overview-shell .tabs button').allTextContents(), [
    'Pages',
    'Edit',
  ])
  assert.doesNotMatch(
    await page.locator('.overview-shell').innerText(),
    /bookmarks?|personal note/i,
  )
  await page.locator('.hero-cover').click()
  const { back, from, queue } = await page.evaluate(() => history.state.usr)
  assert.equal(back, '/?q=atlas&library_id=context')
  assert.equal(from, '/archives/atlas')
  assert.equal(queue.items[0].id, 'atlas')
  await returnToOverview.click()
  await page.getByRole('link', { name: 'Back to library' }).click()
  assert.equal(new URL(page.url()).searchParams.get('q'), 'atlas')
  await page.goto(origin + '/archives/atlas')
  for (const [enabled, available, message] of [
    [false, false, 'The plugin runtime is disabled.'],
    [true, false, 'Check that Deno is installed'],
    [true, true, 'No plugin configurations are available to run.'],
  ]) {
    await page.route('**/plugins/configs?*', (route) =>
      route.fulfill({ json: { runtime: { enabled, available }, items: [] } }),
    )
    await runPlugin.click()
    await pluginDialog.getByText(message, { exact: false }).waitFor()
    assert.equal(await pluginDialog.getByRole('combobox').count(), 0)
    await pluginDialog.getByRole('button', { name: 'Close' }).click()
    await page.unroute('**/plugins/configs?*')
  }
  a.can_manage = false
  a.source_url = 'javascript:void(0)'
  const requestsBefore = configsRequested.length
  await page.goto(origin + '/archives/atlas?tab=edit')
  await tile(1).waitFor()
  assert.equal(await page.getByRole('button', { name: 'Set as cover' }).count(), 0)
  assert.equal(await page.getByRole('button', { name: 'Run plugin' }).count(), 0)
  assert.equal(await page.getByRole('link', { name: /Source URL/ }).count(), 0)
  assert.equal(await page.getByRole('button', { name: 'Change cover' }).count(), 0)
  assert.equal(await page.getByRole('button', { name: 'Edit metadata' }).count(), 0)
  assert.equal(await metadata.count(), 0)
  assert.equal(configsRequested.length, requestsBefore)
  assert.equal(await page.locator('.overview-shell .tabs').count(), 0)
  await page.getByRole('link', { name: 'Sky', exact: true }).click()
  assert.equal(new URL(page.url()).searchParams.get('q'), 'artist:sky')
  assert.equal(new URL(page.url()).searchParams.get('library_id'), 'lib')
  await page.goto(origin + '/read/atlas')
  await page.getByRole('button', { name: 'Work details' }).click()
  assert.equal(await drawer.getByRole('button', { name: 'Run plugin' }).count(), 0)
  await drawer.getByRole('link', { name: 'artist:sky' }).click()
  await page.waitForURL(origin + '/?q=artist%3Asky&library_id=lib')
  assert.equal(await page.locator('#search').inputValue(), 'artist:sky')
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
  const back = page.getByRole('link', { name: 'Overview', exact: true })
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
  assert.equal(new URL(page.url()).pathname, '/read/17')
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
    await page.waitForFunction(() => {
      const top = document.querySelector('.catalog-results').getBoundingClientRect().top
      return (
        top >= document.querySelector('.mast').getBoundingClientRect().bottom && top < innerHeight
      )
    })
  }
  assert.deepEqual(offsets, [0, 24])
})

function readerImage(route, width, height) {
  return route.fulfill({
    contentType: 'image/svg+xml',
    body: `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}"><rect width="100%" height="100%"/></svg>`,
  })
}

async function setupReaderCatalog(t, readerSettings, pageCounts = [5, 5, 5], plugins = []) {
  const { origin, page } = await setup(t, layoutViewports[0], 'en', plugins)
  const books = ['a', 'b', 'c'].map((id, i) => ({
    id,
    library_id: 'lib',
    title: `Work ${id}`,
    format: 'zip',
    active_revision_id: 'r',
    page_count: pageCounts[i],
    created_at: '2024-01-01',
    read_status: 'unread',
    labels: [],
    pages: Array.from({ length: pageCounts[i] }, (_, n) => ({
      page_no: n + 1,
      width: 100,
      height: 200,
    })),
  }))
  const offsets = [],
    events = []
  let prefs = { ...emptyPrefs, reader_settings: readerSettings }
  await page.route('**/media/v1/**', (r) => readerImage(r, 100, 200))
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
      const limit = Number(url.searchParams.get('limit'))
      json = { total: books.length, items: books.slice(offset, offset + limit) }
    }
    const book = books.find((a) => path.split('/')[2] === a.id)
    if (book) {
      json = book
      if (path.endsWith('/open')) {
        events.push(`open ${book.id}`)
        json = {
          archive_id: book.id,
          revision_id: 'r',
          current_page: book.current_page ?? 1,
          read_status: book.openStatus ?? 'in_progress',
          row_version: 1,
        }
      }
      if (path.endsWith('/progress')) {
        book.current_page = req.postDataJSON().current_page
        events.push(`save ${book.id}:${book.current_page}`)
        json = { ...req.postDataJSON(), read_status: 'read', row_version: 2 }
      }
    }
    return r.fulfill({ json })
  })
  await page.route('**/reader-settings', archiveSettingsFixture())
  return { origin, page, offsets, events, books }
}

async function savedBrowserSettings(page) {
  await page.waitForFunction(
    () => JSON.parse(localStorage.getItem('nitold.browser.u'))?.pending.length === 0,
  )
  const prefs = await page.evaluate(async () => (await fetch('/api/v1/me/preferences')).json())
  return prefs.ui_settings.browser
}

async function checkCatalogOrder(page, sort, order) {
  const select = page.getByLabel('Sort by')
  await page.locator('article[data-id]').first().waitFor()
  assert.equal(await select.inputValue(), sort)
  const reverse = page.getByRole('button', { name: 'Reverse sort order' })
  assert.equal(await reverse.isDisabled(), !sort)
  assert.equal(await reverse.getAttribute('title'), order === 'asc' ? 'Ascending' : 'Descending')
}

test('catalog order survives searches, filters, all tag links, settings, home and deep links', async (t) => {
  const { page, origin, books } = await setupReaderCatalog(t, {})
  await page.setViewportSize(layoutViewports[1])
  const artist = {
    id: 1,
    namespace: 'artist',
    name: 'Sky',
    normalized_key: 'artist:sky',
    archive_count: 3,
  }
  books[0].labels = [
    artist,
    { id: 2, namespace: 'group', name: 'Moon', normalized_key: 'group:moon' },
  ]
  await page.route('**/api/v1/labels?*', (r) => r.fulfill({ json: { items: [artist] } }))
  await page.route('**/api/v1/libraries', (r) =>
    r.fulfill({ json: { items: [{ id: 'lib', name: 'Shelf', archive_count: 3 }] } }),
  )
  const input = page.locator('#search')
  const first = page.locator('article[data-id="a"]')
  const check = () => checkCatalogOrder(page, 'created_at', 'asc')
  async function search(action, query, library = null) {
    const request = page.waitForRequest((r) => {
      const { pathname, searchParams } = new URL(r.url())
      return (
        pathname === '/api/v1/archives' &&
        searchParams.get('q') === query &&
        searchParams.get('library_id') === library
      )
    })
    await action()
    const params = new URL((await request).url()).searchParams
    assert.equal(params.get('sort'), 'created_at')
    assert.equal(params.get('order'), 'asc')
    await check()
  }
  await page.goto(origin + '/')
  await page.getByLabel('Sort by').selectOption('created_at')
  await page.getByRole('button', { name: 'Reverse sort order' }).click()
  const saved = await savedBrowserSettings(page)
  assert.equal(saved.sort, 'created_at')
  assert.equal(saved.order, 'asc')
  await search(async () => {
    await input.fill('Work')
    await input.press('Enter')
  }, 'Work')
  await input.fill('artist:sk')
  await search(() => page.getByRole('option', { name: 'artist:sky 3' }).click(), 'artist:sky ')
  await search(() => first.getByTitle('group:moon').click(), 'artist:sky group:moon')
  let q = '(artist:sky group:moon)'
  for (const [name, flag] of [
    ['New Only', 'new:true'],
    ['Untagged Only', 'untag'],
    ['Favorites only', 'favorite:true'],
  ]) {
    q += ' AND ' + flag
    await search(() => page.getByLabel(name).check(), q)
  }
  await search(() => page.getByLabel('Select library').selectOption('lib'), q, 'lib')
  await search(() => page.getByRole('button', { name: 'Clear', exact: true }).click(), null, 'lib')
  await first.locator('.book-title').click()
  await search(
    () => page.locator('.overview-hero .tag-link').getByText('Sky', { exact: true }).click(),
    'artist:sky',
    'lib',
  )
  await first.locator('a.cover').click()
  await page.getByRole('button', { name: 'Work details (I)' }).click()
  await search(
    () => page.locator('.drawer .tag-link').filter({ hasText: 'group:moon' }).click(),
    'group:moon',
    'lib',
  )
  await openSettings(page, 'Settings')
  await page.getByRole('link', { name: 'Back to library' }).click()
  await check()
  await page.locator('a.brand').click()
  await page.waitForURL(origin + '/')
  await check()
  await page.reload()
  await check()
  // A fresh tab can use the per-user cache even if preferences are offline.
  const tab = await page.context().newPage()
  tab.setDefaultTimeout(5000)
  await tab.route('**/media/v1/**', (r) => readerImage(r, 100, 200))
  await tab.route('**/api/v1/**', (route) => {
    const { pathname } = new URL(route.request().url())
    if (pathname.endsWith('/me/preferences')) return route.abort()
    if (pathname.endsWith('/auth/me')) return route.fulfill({ json: { id: 'u', role: 'user' } })
    if (pathname.endsWith('/archives'))
      return route.fulfill({ json: { items: books, total: books.length } })
    return route.fulfill({ json: { items: [] } })
  })
  await tab.goto(origin + '/')
  await checkCatalogOrder(tab, 'created_at', 'asc')
  await tab.close()
  const writes = []
  page.on('request', (r) => {
    if (r.method() === 'PUT' && r.url().endsWith('/me/preferences')) writes.push(r.postDataJSON())
  })
  await page.goto(origin + '/?sort=title&order=desc')
  await checkCatalogOrder(page, 'title', 'desc')
  await first.locator('.book-title').click()
  await page.locator('.overview-hero .tag-link').first().click()
  await checkCatalogOrder(page, 'title', 'desc')
  await first.locator('a.cover').click()
  await page.getByRole('button', { name: 'Work details (I)' }).click()
  await page.locator('.drawer .tag-link').last().click()
  await checkCatalogOrder(page, 'title', 'desc')
  await page.locator('a.brand').click()
  await check()
  assert.deepEqual(await savedBrowserSettings(page), saved)
  assert.deepEqual(writes, [])
})

test('static category order is local; searches, filters and dynamic categories use saved order', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {})
  await page.setViewportSize(layoutViewports[1])
  books[0].labels = [{ id: 1, namespace: 'artist', name: 'Sky', normalized_key: 'artist:sky' }]
  const categories = ['static', 'dynamic'].map((kind) => ({
    id: kind,
    name: kind,
    library_id: 'lib',
    kind,
    enabled: true,
    visibility: 'personal',
    archive_count: 3,
  }))
  await page.route('**/api/v1/categories', (r) => r.fulfill({ json: { items: categories } }))
  await page.route('**/categories/static/archives?*', (r) =>
    r.fulfill({ json: { items: [...books].reverse(), total: 3 } }),
  )
  await page.goto(origin + '/')
  const sort = page.getByLabel('Sort by')
  const clear = page.getByRole('button', { name: 'Clear search query' })
  await sort.selectOption('random')
  await page.getByRole('button', { name: 'Reverse sort order' }).click()
  assert.equal((await savedBrowserSettings(page)).sort, 'random')
  await page.locator('.category-name').getByText('static', { exact: true }).click()
  await checkCatalogOrder(page, '', 'asc')
  assert.equal(await page.locator('article').first().getAttribute('data-id'), 'c')
  const input = page.locator('#search')
  await input.fill('Work')
  await input.press('Enter')
  await checkCatalogOrder(page, 'random', 'asc')
  await clear.click()
  await checkCatalogOrder(page, '', 'asc')
  const tagSearch = page.waitForRequest(
    (r) => new URL(r.url()).searchParams.get('q') === '(artist:sky) AND category:"static"',
  )
  await page.locator('article').getByTitle('artist:sky').click()
  const params = new URL((await tagSearch).url()).searchParams
  assert.equal(params.get('sort'), 'random')
  assert.equal(params.get('order'), 'asc')
  await checkCatalogOrder(page, 'random', 'asc')
  await clear.click()
  await page.getByLabel('Favorites only').check()
  await checkCatalogOrder(page, 'random', 'asc')
  await page.getByLabel('Favorites only').uncheck()
  await sort.selectOption('page_count')
  await sort.selectOption('')
  await checkCatalogOrder(page, '', 'asc')
  const saved = await savedBrowserSettings(page)
  assert.equal(saved.sort, 'page_count')
  assert.equal(saved.order, 'asc')
  await page.getByRole('button', { name: 'All works' }).click()
  await checkCatalogOrder(page, 'page_count', 'asc')
  await page.locator('.category-name').getByText('dynamic', { exact: true }).click()
  await checkCatalogOrder(page, 'page_count', 'asc')
  assert.equal(await sort.locator('option[value=""]').count(), 0)
})

test('reader follows the saved catalog order across pages without URL overrides', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {}, [5, 7, 3])
  const requests = []
  await page.route('**/api/v1/archives?*', (r) => {
    const { sort, order, limit, offset } = Object.fromEntries(
      new URL(r.request().url()).searchParams,
    )
    requests.push([sort, order, Number(offset)])
    const rows =
      sort === 'page_count'
        ? [...books].sort((a, b) => (a.page_count - b.page_count) * (order === 'asc' ? 1 : -1))
        : books
    return r.fulfill({ json: { total: rows.length, items: rows.slice(+offset, +offset + +limit) } })
  })
  await page.goto(origin + '/')
  await page.getByLabel('Sort by').selectOption('page_count')
  await page.getByRole('button', { name: 'Reverse sort order' }).click()
  await savedBrowserSettings(page)
  // Force cloud hydration, then re-enter the same list with only a page size.
  await page.evaluate(() => localStorage.removeItem('nitold.browser.u'))
  requests.length = 0
  await page.reload()
  await checkCatalogOrder(page, 'page_count', 'asc')
  assert.deepEqual(requests, [['page_count', 'asc', 0]])
  const ids = await page.locator('article').evaluateAll((rows) => rows.map((r) => r.dataset.id))
  assert.deepEqual(ids, ['c', 'a', 'b'])
  requests.length = 0
  await page.goto(origin + '/?limit=1')
  await page.locator('article[data-id="c"] a.cover').click()
  const nav = page.locator('.reader-nav')
  await nav.getByRole('button', { name: 'Next work: Work a' }).click()
  await nav.getByRole('button', { name: 'Next work: Work b' }).waitFor()
  assert.deepEqual(
    requests,
    [0, 1, 2].map((offset) => ['page_count', 'asc', offset]),
  )
  await nav.getByRole('button', { name: 'Previous work: Work c' }).click()
  await page.waitForURL(origin + '/read/c')
  await page.locator('.reader-head > a').click()
  await page.waitForURL(origin + '/?limit=1')
  await checkCatalogOrder(page, 'page_count', 'asc')
})

for (const reader of [false, true]) {
  test(`${reader ? 'Reader drawer' : 'Overview'} confirms moving a gallery to the recycle bin and returns to the catalog`, async (t) => {
    const { page, origin, books } = await setupReaderCatalog(t, {})
    books[0].can_manage = true
    const writes = []
    await page.route('**/auth/me', (r) => r.fulfill({ json: { id: 'u', role: 'manager' } }))
    await page.route('**/api/v1/archives/a', (r) => {
      if (r.request().method() === 'GET') return r.fallback()
      writes.push(r.request().method())
      if (!reader && writes.length === 1)
        return r.fulfill({ status: 409, json: { code: 'archive_busy' } })
      books.shift()
      return r.fulfill({ json: { trashed: 1 } })
    })
    const catalog = origin + '/?q=Work'
    await page.goto(catalog)
    const card = page.locator('article[data-id="a"]')
    await card.locator('.book-title').click()
    if (reader) {
      await page.locator('.overview-hero a.primary').click()
      await page.getByRole('button', { name: 'Work details (I)' }).click()
      assert.equal(await page.locator('.drawer > .section-line .danger').count(), 0)
    }
    const actions = page.locator(reader ? '.drawer' : '.overview-actions')
    const move = actions.getByRole('button', { name: 'Delete', exact: true })
    const height = await assertBordered(move)
    assert.equal((await move.innerText()).trim(), 'Delete')
    assert.ok(await move.evaluate((el) => el.matches('.danger.btn-compact:not(.ghost)')))
    if (!reader) {
      const plugin = actions.getByRole('button', { name: 'Run plugin', exact: true })
      assert.equal((await plugin.innerText()).trim(), 'Plugin')
      assert.equal(await actions.locator('.primary').count(), 1)
      assert.equal(
        await actions.locator('.primary').evaluate((el) => getComputedStyle(el).height),
        height,
      )
      for (const peer of [
        actions.getByRole('button', { name: 'Favorite', exact: true }),
        plugin,
        actions.getByRole('link', { name: 'Download', exact: true }),
      ])
        assert.equal(await assertBordered(peer), height)
    }
    await move.hover()
    assert.equal(await assertBordered(move), height)
    await checkResponsiveLayout(page)
    await move.click()
    const modal = page.locator('dialog[open]')
    await modal.getByText(/Work a.*Settings → Recycle bin/).waitFor()
    await assertBordered(modal.locator('.dialog-actions > .ghost + .danger'))
    const position = await move.boundingBox()
    await modal.getByRole('button', { name: 'Cancel' }).click()
    assert.deepEqual(await move.boundingBox(), position)
    assert.deepEqual(writes, [])
    await move.click()
    await modal.locator('.dialog-actions .danger').click()
    if (!reader) {
      await page.getByRole('alert').filter({ hasText: 'This gallery is busy' }).waitFor()
      await move.click()
      await modal.locator('.dialog-actions .danger').click()
    }
    await page.waitForURL(catalog)
    await page.locator('article[data-id="b"]').waitFor()
    await card.waitFor({ state: 'detached' })
    assert.deepEqual(writes, reader ? ['DELETE'] : ['DELETE', 'DELETE'])
  })
}

test('Read-only galleries have no recycle bin controls or maintenance access', async (t) => {
  const { page, origin } = await setupReaderCatalog(t, {})
  const move = page.getByRole('button', { name: 'Delete', exact: true })
  await page.goto(origin + '/archives/a')
  await page.locator('.overview-actions').waitFor()
  assert.equal(await move.count(), 0)
  await page.locator('.overview-hero a.primary').click()
  await page.getByRole('button', { name: 'Work details (I)' }).click()
  await page.locator('.drawer').waitFor()
  assert.equal(await move.count(), 0)
  await page.goto(origin + '/settings?tab=trash')
  await page.locator('.settings-nav').waitFor()
  assert.equal(await page.getByRole('button', { name: 'Recycle bin' }).count(), 0)
  assert.equal(await page.locator('.recycle-bin').count(), 0)
})

test('Batch recycle bin action confirms only manageable galleries and exits multi-select', async (t) => {
  const { page, origin, books } = await setupReaderCatalog(t, {})
  books[0].can_manage = books[1].can_manage = true
  const writes = []
  await page.route('**/auth/me', (r) => r.fulfill({ json: { id: 'u', role: 'manager' } }))
  await page.route('**/api/v1/archives/trash', (r) => {
    writes.push([r.request().method(), r.request().postDataJSON()])
    books.splice(0, 2)
    return r.fulfill({ json: { trashed: 2 } })
  })
  await page.goto(origin + '/')
  await page.getByRole('button', { name: 'Multi-select' }).click()
  const bar = page.locator('.batch-bar')
  const actions = bar.getByRole('button', { name: 'Actions' })
  const menu = bar.locator('.batch-menu:popover-open')
  await page.locator('article[data-id="c"] .work-check').click()
  await actions.click()
  await menu.waitFor()
  assert.equal(await menu.locator('.danger').count(), 0)
  await page.keyboard.press('Escape')
  for (const id of ['c', 'a', 'b'])
    await page.locator(`article[data-id="${id}"] .work-check`).click()
  await actions.click()
  const move = menu.getByRole('button', { name: 'Delete', exact: true })
  assert.equal((await move.innerText()).trim(), 'Delete')
  await move.hover()
  assert.ok(
    await menu
      .locator('button:visible')
      .evaluateAll((items) =>
        items.every((el) => getComputedStyle(el).borderTopColor === 'rgba(0, 0, 0, 0)'),
      ),
  )
  await page.keyboard.press('Escape')
  await page.locator('article[data-id="c"] .work-check').click()
  const modal = page.locator('dialog[open]')
  for (const choice of ['Cancel', 'Confirm']) {
    await actions.click()
    await menu
      .getByRole('button', { name: 'Delete (2/3)', exact: true })
      .and(menu.locator('.danger'))
      .click()
    await menu.waitFor({ state: 'hidden' })
    await modal.getByText(/\(2\).*Settings → Recycle bin/).waitFor()
    assert.deepEqual(writes, [])
    await modal.getByRole('button', { name: choice }).click()
  }
  await bar.waitFor({ state: 'detached' })
  await page.locator('article[data-id="a"]').waitFor({ state: 'detached' })
  assert.deepEqual(writes, [['POST', { archive_ids: ['a', 'b'] }]])
})

test('plugin dialogs share the last choice; quick runs apply inline, retry with logs or queue a batch', async (t) => {
  const { page, origin, books } = await setupReaderCatalog(t, {})
  const a = books[0]
  a.can_manage = books[1].can_manage = true
  await page.route('**/auth/me', (r) => r.fulfill({ json: { id: 'u', role: 'manager' } }))
  const schema = { type: 'object', properties: { url: { title: 'Gallery URL', type: 'string' } } }
  const items = [
    { id: 'alpha', name: 'Alpha', enabled: true },
    {
      id: 'neo',
      name: 'Neo-EHentai',
      enabled: true,
      plugin_key: 'neo.key',
      library_id: null,
      input_schema: schema,
    },
    {
      id: 'required',
      name: 'Needs URL',
      enabled: true,
      input_schema: { ...schema, required: ['url'] },
    },
  ]
  const runtime = { enabled: true, available: true }
  await page.route('**/api/v1/plugins/configs*', (r) => r.fulfill({ json: { items, runtime } }))
  const runs = [],
    batches = []
  let result = 'applied',
    gate
  await page.route('**/api/v1/plugins/runs', async (r) => {
    runs.push(r.request().postDataJSON())
    if (gate) await gate.promise
    const run = {
      id: `run-${runs.length}`,
      status: 'succeeded',
      apply_status: 'none',
      archive_id: a.id,
    }
    if (result === 'error') return r.fulfill({ status: 503, json: { code: 'unavailable' } })
    if (result === 'failed')
      return r.fulfill({
        json: {
          ...run,
          status: 'failed',
          error_code: 'execution_failed',
          logs: [
            {
              level: 'error',
              message: 'NeoEHentai lookup failed',
              fields: {
                stage: 'title',
                event: 'error',
                host: 'exhentai.org',
                languageFiltered: true,
                code: 'invalid_search_results',
                reason: 'cloudflare_challenge',
              },
            },
          ],
        },
      })
    if (result === 'miss')
      return r.fulfill({
        json: {
          ...run,
          changed: false,
          logs: [
            {
              level: 'info',
              message: 'NeoEHentai lookup',
              fields: { stage: 'lookup', event: 'no_match' },
            },
          ],
        },
      })
    a.title = `Updated ${runs.length}`
    return r.fulfill({ json: { ...run, apply_status: 'applied', changed: true } })
  })
  await page.route('**/api/v1/plugins/batch', (r) => {
    batches.push(r.request().postDataJSON())
    return r.fulfill({ status: 202, json: { job: { id: 'queued' } } })
  })
  const dialog = page.locator('dialog[open]')
  const config = dialog.getByLabel('Configuration')
  const manual = (root) => root.getByRole('button', { name: 'Run plugin', exact: true })
  const quick = page.locator('.plugin-quick')
  const overview = page.locator('.overview-actions')
  const drawer = page.locator('.drawer')
  const close = async () => {
    await dialog.locator('.dialog-close').click()
    await dialog.waitFor({ state: 'detached' })
  }
  await page.goto(origin + '/archives/a')
  await manual(overview).click()
  assert.equal(await config.inputValue(), 'alpha')
  await config.selectOption('neo')
  await dialog.getByRole('button', { name: 'Run', exact: true }).click()
  await dialog.getByText('Plugin changes applied.').waitFor()
  await close()
  assert.equal(await page.evaluate(() => localStorage.getItem('nitold.lastPluginConfig.u')), 'neo')
  await page.reload()
  await overview.locator('.plugin-quick small').getByText('Neo-EHentai').waitFor()
  assert.equal(await assertBordered(quick), await assertBordered(manual(overview)))
  await manual(overview).click()
  assert.equal(await config.inputValue(), 'neo')
  await close()
  await checkResponsiveLayout(page)
  const payload = { config_id: 'neo', archive_id: 'a', dry_run: false }
  gate = Promise.withResolvers()
  const before = await quick.boundingBox()
  await quick.click()
  await page.locator('.plugin-quick:disabled').waitFor()
  assert.equal(await dialog.count(), 0)
  gate.resolve()
  gate = undefined
  await page.getByRole('heading', { name: 'Updated 2' }).waitFor()
  await quick.getByText('Applied').waitFor()
  assert.deepEqual(await quick.boundingBox(), before)
  assert.equal(await dialog.count(), 0)
  assert.deepEqual(runs, [payload, payload])
  await page.locator('.hero-cover').click()
  await page.getByRole('button', { name: 'Work details' }).click()
  assert.equal(await drawer.locator('.plugin-quick small').innerText(), 'Neo-EHentai')
  assert.equal(await drawer.locator('.section-line .plugin-quick').count(), 0)
  await manual(drawer).click()
  assert.equal(await config.inputValue(), 'neo')
  await close()
  await quick.click()
  await page.locator('.reader-head h1').getByText('Updated 3').waitFor()
  assert.equal(await dialog.count(), 0)
  assert.deepEqual(runs.at(-1), payload)
  const input = dialog.getByLabel('Gallery URL')
  const retry = dialog.getByRole('button', { name: 'Retry' })
  for (const failure of ['miss', 'failed', 'error']) {
    result = failure
    await quick.click()
    await retry.waitFor()
    assert.deepEqual(runs.at(-1), payload)
    assert.equal(await config.inputValue(), 'neo')
    assert.equal(await input.inputValue(), '')
    if (failure === 'miss') {
      await dialog.getByText('No matching gallery found').waitFor()
      await dialog.locator('.plugin-logs summary').click()
      await dialog.getByText('NeoEHentai lookup', { exact: false }).waitFor()
    } else {
      await dialog.getByRole('alert').waitFor()
      if (failure === 'failed') {
        await dialog
          .getByRole('alert')
          .filter({ hasText: /Cloudflare requested verification/ })
          .waitFor()
        await dialog
          .getByRole('listitem')
          .getByText(/ExHentai · Language filter on/)
          .waitFor()
        assert.doesNotMatch(await dialog.innerText(), /invalid_search_results|stage=title/)
      }
    }
    if (failure === 'error') {
      result = 'applied'
      const url = 'https://example.org/gallery'
      await input.fill(url)
      await retry.click()
      await dialog.getByText('Plugin changes applied.').waitFor()
      assert.deepEqual(runs.at(-1), { ...payload, input: { url } })
    }
    await close()
  }
  await page.setViewportSize(layoutViewports[1])
  await page.goto(origin + '/')
  await page.getByRole('button', { name: 'Multi-select' }).click()
  for (const id of ['a', 'b']) await page.locator(`article[data-id="${id}"] .work-check`).click()
  const more = page.locator('.batch-bar').getByRole('button', { name: 'More' })
  await more.click()
  await manual(page.locator('.batch-menu:popover-open')).click()
  assert.equal(await config.inputValue(), 'neo')
  await dialog.getByRole('spinbutton').fill('1.7')
  await dialog.getByRole('button', { name: 'Start batch' }).click()
  await dialog.getByText(/Batch job queued/).waitFor()
  await close()
  await more.click()
  assert.equal(await quick.locator('small').innerText(), 'Neo-EHentai')
  await quick.click()
  await dialog.getByText(/Batch job queued/).waitFor()
  assert.equal(await dialog.getByRole('link').getAttribute('href'), '/settings?tab=jobs&job=queued')
  const batch = { config_id: 'neo', archive_ids: ['a', 'b'], dry_run: false, delay_ms: 1700 }
  assert.deepEqual(batches, [batch, batch])
  await close()
  await page.goto(origin + '/archives/a')
  await manual(overview).click()
  await config.selectOption('required')
  await input.fill('https://example.org/')
  await dialog.getByRole('button', { name: 'Run', exact: true }).click()
  await dialog.getByText('Plugin changes applied.').waitFor()
  await close()
  assert.equal(await quick.count(), 0)
  await manual(overview).click()
  assert.equal(await config.inputValue(), 'required')
  await close()
  assert.equal(await quick.count(), 0)
})

test('metadata auto-save persists, flushes and serializes edits without interrupting input', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {})
  const a = books[0]
  a.can_manage = true
  await page.route('**/auth/me', (r) => r.fulfill({ json: { id: 'u', role: 'manager' } }))
  const patches = []
  let gate = Promise.withResolvers(),
    fail = false,
    active = 0
  await page.route('**/api/v1/archives/a', async (r) => {
    if (r.request().method() !== 'PATCH') return r.fallback()
    const patch = r.request().postDataJSON()
    patches.push(patch)
    assert.equal(++active, 1, 'only one PATCH may be in flight')
    if (gate) await gate.promise
    active--
    if (fail) return r.fulfill({ status: 503, json: { code: 'unavailable' } })
    const { add_labels, remove_labels, ...fields } = patch
    Object.assign(a, fields)
    if (add_labels)
      a.labels.push(
        ...add_labels.map((normalized_key, id) => ({
          id,
          normalized_key,
          namespace: 'topic',
          name: normalized_key.slice(6),
        })),
      )
    if (remove_labels) a.labels = a.labels.filter((l) => !remove_labels.includes(l.normalized_key))
    return r.fulfill({ json: a })
  })
  const preference = () =>
    page.waitForResponse(
      (r) => r.url().endsWith('/me/preferences') && r.request().method() === 'PUT',
    )
  const patchStarted = () => page.waitForRequest((r) => r.method() === 'PATCH')
  const editor = page.locator('.metadata-editor')
  const toggle = editor.getByLabel('Auto-save')
  const title = editor.getByLabel('Title', { exact: true })
  const tag = editor.getByLabel('Add tag')
  const saved = editor.getByText('Changes saved', { exact: true })
  const focused = (input) => input.evaluate((el) => document.activeElement === el)
  const url = origin + '/archives/a?tab=edit'
  await page.goto(url)
  await title.fill('New')
  const pref = preference(),
    first = patchStarted()
  await toggle.check()
  await first
  await editor.getByText('Saving…').waitFor()
  assert.equal((await pref).request().postDataJSON().ui_settings.browser.autoSaveMetadata, true)
  assert.equal(
    await page.evaluate(
      () => JSON.parse(localStorage.getItem('nitold.browser.u')).settings.autoSaveMetadata,
    ),
    true,
  )
  assert.ok(await tag.isEnabled())
  assert.ok(await editor.getByLabel('Description').isEnabled())
  await title.press('End')
  await title.pressSequentially(' title')
  await page.waitForTimeout(650)
  assert.deepEqual(patches, [{ title: 'New' }])
  gate.resolve()
  gate = null
  await saved.waitFor()
  assert.ok(await focused(title))
  assert.equal(await title.inputValue(), 'New title')
  assert.deepEqual(patches.splice(0), [{ title: 'New' }, { title: 'New title' }])
  await title.fill('Next')
  await page.waitForTimeout(300)
  await title.pressSequentially(' title')
  await page.waitForTimeout(350)
  assert.deepEqual(patches, [])
  await saved.waitFor()
  assert.ok(await focused(title))
  assert.deepEqual(patches.splice(0), [{ title: 'Next title' }])
  await editor.getByLabel('Description').fill('A guide')
  await tag.focus()
  await saved.waitFor()
  assert.deepEqual(patches.splice(0), [{ description: 'A guide' }])
  gate = Promise.withResolvers()
  const adding = patchStarted()
  await tag.fill('topic:sky')
  await tag.press('Enter')
  await adding
  assert.ok(await focused(tag))
  await editor.getByTitle('Remove topic:sky').click()
  await tag.fill('topic:moon')
  await tag.press('Enter')
  gate.resolve()
  gate = null
  await saved.waitFor()
  assert.deepEqual(patches.splice(0), [
    { add_labels: ['topic:sky'] },
    { add_labels: ['topic:moon'], remove_labels: ['topic:sky'] },
  ])
  await title.fill('   ')
  await editor.getByText('Title is required.').waitFor()
  await editor.getByTitle('Remove topic:moon').click()
  await editor.getByText('Saving…').waitFor({ state: 'hidden' })
  await page.waitForTimeout(650)
  assert.deepEqual(patches.splice(0), [{ remove_labels: ['topic:moon'] }])
  assert.equal(await title.inputValue(), '   ')
  fail = true
  await title.fill('Recover me')
  await title.blur()
  await editor.getByRole('alert').waitFor()
  assert.equal(await title.inputValue(), 'Recover me')
  fail = false
  await editor.getByRole('button', { name: 'Retry save' }).click()
  await saved.waitFor()
  assert.deepEqual(patches.splice(0), [{ title: 'Recover me' }, { title: 'Recover me' }])
  await title.fill('Keep manual')
  const off = preference()
  await toggle.uncheck()
  await off
  await page.waitForTimeout(650)
  assert.deepEqual(patches, [], 'turning auto-save off cancels the timer without a blur write')
  await editor.getByRole('button', { name: 'Discard changes' }).click()
  await editor.locator('.dialog-actions .danger').click()
  await page.goto(origin + '/settings?tab=general')
  const general = page.getByLabel('Auto-save metadata')
  assert.equal(await general.isChecked(), false)
  const on = preference()
  await general.check()
  await on
  await page.evaluate(() => localStorage.removeItem('nitold.browser.u'))
  await page.goto(origin + '/read/a')
  await page.getByRole('button', { name: 'Work details' }).click()
  await editor.getByRole('checkbox', { name: 'Auto-save', checked: true }).waitFor()
  await tag.fill('topic:stars')
  await tag.press('Enter')
  await saved.waitFor()
  await editor.getByTitle('Remove topic:stars').click()
  await saved.waitFor()
  assert.deepEqual(patches, [{ add_labels: ['topic:stars'] }, { remove_labels: ['topic:stars'] }])
})

test('reader switches works from any page and resumes each saved position', async (t) => {
  const { origin, page, events } = await setupReaderCatalog(t, { mode: 'single' })
  await page.setViewportSize({ width: 320, height: 640 })
  await page.goto(origin + '/?sort=title&limit=2')
  await page.getByRole('link', { name: 'Read Work b' }).click()
  const nav = page.locator('.reader-nav')
  const button = (name) => nav.getByRole('button', { name, exact: true })
  const slider = nav.getByRole('slider')
  await button('Next work: Work c').waitFor()
  for (const n of [1, 5, 3]) {
    await slider.fill(String(n))
    assert.equal(await button('Previous page').isDisabled(), n === 1)
    assert.equal(await button('Next page').isDisabled(), n === 5)
    await button('Previous work: Work a').click({ trial: true })
    await button('Next work: Work c').click({ trial: true })
  }
  const saved = page.waitForResponse('**/archives/b/progress')
  await button('Next work: Work c').click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
  await saved
  assert.ok(events.includes('save b:3'))
  await nav.getByRole('button', { name: 'Next work', disabled: true }).waitFor()
  await slider.fill('2')
  const pending = Promise.withResolvers()
  await page.route('**/archives/c/progress', async (route) => {
    await pending.promise
    await route.fallback()
  })
  const saving = page.waitForRequest('**/archives/c/progress')
  await button('Previous work: Work b').click()
  try {
    assert.equal((await saving).postDataJSON().current_page, 2)
    await page.getByRole('heading', { name: 'Work b' }).waitFor()
    assert.equal(await slider.inputValue(), '3')
  } finally {
    pending.resolve()
  }
})

test('reader hides unsupported native fullscreen and consumes settings dismissal on both edges', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, { mode: 'single', direction: 'ltr' })
  await page.setViewportSize(layoutViewports[1])
  await page.addInitScript(() =>
    Object.defineProperty(document, 'fullscreenEnabled', { value: false }),
  )
  await page.goto(origin + '/read/a')
  const slider = page.getByRole('slider')
  await slider.fill('3')
  await page.getByRole('button', { name: 'Fill browser window' }).waitFor()
  assert.equal(await page.locator('.reader-head [aria-keyshortcuts="F"]').count(), 0)
  await page.keyboard.press('f')
  assert.equal(await page.locator('.reader [role="alert"]').count(), 0)
  await page.keyboard.press('Shift+f')
  await page.locator('.reader[data-display-mode="web-fullscreen"]').waitFor()
  await page.keyboard.press('Escape')
  await page.locator('.reader[data-display-mode="normal"]').waitFor()
  const panel = page.locator('.reader-settings-panel')
  for (const side of ['left', 'right']) {
    const zone = page.locator(`.zone.${side}`)
    assert.ok(await zone.isEnabled())
    const box = await zone.boundingBox()
    const x = box.x + box.width / 2,
      y = box.y + box.height - 20
    await settingsButton(page).click()
    await panel.waitFor()
    // Use actual coordinates: Playwright cannot click an inert button by locator.
    await page.mouse.click(x, y)
    await panel.waitFor({ state: 'detached' })
    assert.equal(await slider.inputValue(), '3', `dismissal turned a page on the ${side}`)
    await page.mouse.click(x, y)
    assert.equal(await slider.inputValue(), side === 'left' ? '2' : '4')
    await slider.fill('3')
  }
})

async function checkReaderSpread(page, total, pages) {
  const position = pages.length === 1 ? 'only-child' : 'first-child'
  await page.locator(`.sheets img:${position}[alt="Page ${pages[0]}"]`).waitFor()
  const images = page.locator('.sheets img')
  assert.deepEqual(
    await images.evaluateAll((els) => els.map((e) => e.alt)),
    pages.map((n) => `Page ${n}`),
  )
  assert.equal(await page.locator('.page-readout').innerText(), `${pages.join('–')} / ${total}`)
  assert.equal(await page.getByRole('slider').inputValue(), String(pages[0]))
  if (pages.length === 1) {
    const rect = await images.boundingBox()
    assert.ok(Math.abs(rect.x + rect.width / 2 - page.viewportSize().width / 2) < 1)
  }
}

test('double paging isolates a wide sheet at all scales and turns one spread in either direction', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, { mode: 'double' }, [6])
  Object.assign(books[0].pages[3], { width: 1080, height: 720 })
  await page.route('**/pages/4?*', (r) => readerImage(r, 1080, 720))
  await page.setViewportSize(layoutViewports[1])
  await page.goto(`${origin}/read/a`)
  const check = (...pages) => checkReaderSpread(page, 6, pages)
  await check(1)
  await page.locator('.zone.left').click()
  await check(2, 3)
  await page.locator('.stage').dispatchEvent('wheel', { deltaY: 90 })
  await check(4)
  await assertFitHeight(page, 1)
  for (const fit of ['height', 'width', 'original']) {
    if (fit !== 'height') {
      await settingsButton(page).click()
      await page.getByLabel('Page scaling').selectOption(fit)
      await page.keyboard.press('Escape')
    }
    await check(4)
    const sheet = page.locator(`.fit-${fit} .sheets img`)
    const { share, width, available, overflow, natural } = await sheet.evaluate((img) => {
      const stage = img.closest('.stage')
      return {
        share: getComputedStyle(img).getPropertyValue('--share'),
        width: img.getBoundingClientRect().width,
        available: stage.clientWidth,
        overflow: stage.scrollWidth - stage.clientWidth,
        natural: img.naturalWidth,
      }
    })
    assert.equal(share, '100%')
    assert.equal(natural, 1080)
    assert.ok(width > available / 2)
    assert.equal(overflow, 0)
    if (fit === 'width') assert.equal(width, available)
    if (fit === 'original') assert.equal(width, natural)
  }
  await page.getByRole('slider').focus()
  for (const pages of [[5, 6], [6]]) {
    await page.keyboard.press('ArrowLeft')
    await check(...pages)
  }
  for (const pages of [[5, 6], [4], [2, 3], [1]]) {
    await page.keyboard.press('ArrowRight')
    await check(...pages)
  }
})

test('all-landscape works without a cover offset are not finished on the penultimate page', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(
    t,
    { mode: 'double', cover_offset: false },
    [4],
  )
  const book = books[0]
  book.current_page = 3
  book.openStatus = 'read'
  for (const p of book.pages) Object.assign(p, { width: 1600, height: 900 })
  await page.route('**/pages/*', (r) => readerImage(r, 1600, 900))
  await page.goto(`${origin}/read/a`)
  await checkReaderSpread(page, 4, [3])
  assert.equal(await page.getByRole('dialog').count(), 0)
  await page.keyboard.press('ArrowLeft')
  await checkReaderSpread(page, 4, [4])
  for (const n of [3, 2, 1]) {
    await page.keyboard.press('ArrowRight')
    await checkReaderSpread(page, 4, [n])
  }
})

test('unprobed double pages split before the initial or subsequent pair is mounted', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(
    t,
    { mode: 'double', preload_pages: 0 },
    [9],
  )
  for (const p of books[0].pages) p.width = p.height = 0
  for (const n of [4, 7]) await page.route(`**/pages/${n}?*`, (r) => readerImage(r, 1400, 1000))
  await page.addInitScript(() => {
    window.pairedWide = false
    new MutationObserver(() => {
      if (document.querySelector('.sheets img:is([alt="Page 4"],[alt="Page 7"]):not(:only-child)'))
        window.pairedWide = true
    }).observe(document, { subtree: true, childList: true })
  })
  await page.goto(`${origin}/read/a?page=4`)
  await checkReaderSpread(page, 9, [4])
  for (const pages of [[5, 6], [7], [8, 9]]) {
    await page.keyboard.press('ArrowLeft')
    await checkReaderSpread(page, 9, pages)
  }
  for (const pages of [[7], [5, 6], [4], [2, 3]]) {
    await page.keyboard.press('ArrowRight')
    await checkReaderSpread(page, 9, pages)
  }
  assert.equal(await page.evaluate(() => window.pairedWide), false)
})

test('lookahead uses EXIF display dimensions and discards them when switching presets', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, { mode: 'double' }, [5])
  const jpeg = Buffer.from(
    await page.evaluate(() => {
      const canvas = document.createElement('canvas')
      canvas.width = 100
      canvas.height = 200
      return canvas.toDataURL('image/jpeg').split(',')[1]
    }),
    'base64',
  )
  // APP1: little-endian TIFF with a single Orientation=6 (rotate 90°) tag.
  const exif = Buffer.from(
    'ffe1002245786966000049492a0008000000010012010300010000000600000000000000',
    'hex',
  )
  const rotated = Buffer.concat([jpeg.subarray(0, 2), exif, jpeg.subarray(2)])
  await page.route('**/pages/3?*', (route) =>
    route.fulfill({
      contentType: 'image/jpeg',
      body:
        new URL(route.request().url()).searchParams.get('preset') === 'original' ? rotated : jpeg,
    }),
  )
  const preloaded = page.waitForResponse('**/pages/3?*')
  await page.goto(`${origin}/read/a`)
  await preloaded
  await checkReaderSpread(page, 5, [1])
  await page.keyboard.press('ArrowLeft')
  await checkReaderSpread(page, 5, [2])
  await page.keyboard.press('ArrowLeft')
  await checkReaderSpread(page, 5, [3])
  assert.equal(await page.locator('.sheets img').evaluate((img) => img.naturalWidth), 200)
  await settingsButton(page).click()
  await page.getByLabel('Image preset').selectOption('desktop')
  await page.keyboard.press('Escape')
  await page.locator('.sheets img[alt="Page 3"]:nth-child(2)').waitFor()
  assert.equal(await page.locator('.page-readout').innerText(), '2–3 / 5')
  assert.equal(await page.getByRole('slider').inputValue(), '3')
  await page.keyboard.press('ArrowLeft')
  await checkReaderSpread(page, 5, [4, 5])
})

test('double paging walks overlapping back covers symmetrically before switching works', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, { mode: 'double' }, [6, 5, 1])
  for (const [id, expected] of [
    ['a', [[1], [2, 3], [4, 5], [6]]],
    ['b', [[1], [2, 3], [4, 5], [5]]],
  ]) {
    await page.goto(`${origin}/read/${id}`)
    const total = expected.at(-1)[0]
    const check = (pages) => checkReaderSpread(page, total, pages)
    await check(expected[0])
    for (const pages of expected.slice(1)) {
      await page.keyboard.press('ArrowLeft')
      await check(pages)
    }
    const saved = page.waitForResponse(
      (r) => r.url().endsWith('/progress') && r.request().postDataJSON().current_page === 1,
    )
    for (const pages of expected.slice(0, -1).reverse()) {
      await page.keyboard.press('ArrowRight')
      await check(pages)
    }
    await saved
  }
  const nav = page.locator('.reader-nav')
  const next = nav.getByRole('button', { name: 'Next page' })
  const last = nav.getByRole('button', { name: 'Last page' })
  await next.click()
  await next.click()
  const paired = page.locator('.sheets img[alt="Page 4"]')
  await paired.waitFor()
  const cover = await page.getByAltText('Page 5', { exact: true }).elementHandle()
  for (const button of [next, last]) {
    assert.ok((await next.isEnabled()) && (await last.isEnabled()))
    await button.click()
    await paired.waitFor({ state: 'detached' })
    assert.equal(await nav.locator('.page-readout').innerText(), '5 / 5')
    assert.ok((await next.isDisabled()) && (await last.isDisabled()))
    assert.ok(await cover.evaluate((img) => img.isConnected))
    await page.locator('.zone.right').click()
    await paired.waitFor()
    assert.ok(await cover.evaluate((img) => img.isConnected))
  }
  await page.locator('.zone.left').click()
  await paired.waitFor({ state: 'detached' })
  assert.equal(new URL(page.url()).pathname, '/read/b')
  await page.locator('.zone.left').click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
})

test('double-page arrow keys turn one spread per press after scrubbing or focusing the slider', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, { mode: 'double' }, [6])
  await page.goto(`${origin}/read/a`)
  const slider = page.locator('.reader-nav input[type=range]')
  const readout = page.locator('.page-readout')
  async function expectSpread(label, value) {
    assert.equal(await readout.innerText(), `${label} / 6`)
    assert.equal(await slider.inputValue(), String(value))
  }
  await expectSpread('1', 1)

  // Clicking the progress slider must release focus so single arrow presses advance spreads.
  const box = await slider.boundingBox()
  await page.mouse.click(box.x + box.width * 0.7, box.y + box.height / 2)
  assert.equal(await slider.evaluate((el) => document.activeElement === el), false)
  await page.keyboard.press('Home')
  await expectSpread('1', 1)
  await page.keyboard.press('ArrowLeft')
  await expectSpread('2–3', 2)
  await page.keyboard.press('ArrowLeft')
  await expectSpread('4–5', 4)

  // Even when the slider itself has keyboard focus (e.g. via Tab), arrows step by full spread.
  await slider.focus()
  assert.equal(await slider.evaluate((el) => document.activeElement === el), true)
  await page.keyboard.press('ArrowRight')
  await expectSpread('2–3', 2)
  await page.keyboard.press('ArrowLeft')
  await expectSpread('4–5', 4)
  await page.keyboard.press('ArrowUp')
  await expectSpread('6', 6)
  await page.keyboard.press('ArrowDown')
  await expectSpread('4–5', 4)
})

test('finished work prompt respects explicit jumps, durable choices and reading position', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, { mode: 'double' }, [5, 6, 1])
  const a = books[0]
  a.openStatus = 'read'
  const reader = origin + '/read/a'
  const dialog = page.getByRole('dialog', { name: 'Finished reading' })
  const check = dialog.getByRole('checkbox', { name: "Don't ask again" })
  const slider = page.locator('.reader-nav input[type=range]')
  const saved = () => page.waitForResponse((r) => r.url().endsWith('/progress'))
  const preference = () =>
    page.waitForResponse(
      (r) => r.url().endsWith('/me/preferences') && r.request().method() === 'PUT',
    )
  async function reopen(position, expected = position, suffix = '') {
    a.current_page = position
    await page.goto(reader + suffix)
    assert.equal(await slider.inputValue(), String(expected))
    assert.equal(await dialog.count(), 0)
  }
  async function settings(mode) {
    await page.goto(origin + '/settings?tab=reader')
    const select = page.getByLabel('When reopening a finished work')
    const save = preference()
    await select.selectOption(mode)
    const data = (await save).request().postDataJSON()
    assert.equal(data.ui_settings.browser.completedReopen, mode)
    assert.deepEqual(data.reader_settings, { mode: 'double' })
  }
  a.current_page = 5
  await page.goto(reader)
  await dialog.getByText('You have finished this work. Jump back to page 1?').waitFor()
  assert.equal(
    await dialog.locator('small').innerText(),
    'You can change this anytime in Settings → Reader.',
  )
  assert.ok(!(await check.isChecked()))
  await page.keyboard.press('Home')
  await page.keyboard.press('i')
  assert.equal(await slider.inputValue(), '5')
  assert.equal(await page.locator('.drawer').count(), 0)
  await check.check()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  assert.equal(await slider.inputValue(), '5')
  await page.reload()
  await check.check()
  await dialog.getByRole('button', { name: 'Close' }).click()
  assert.equal(await slider.inputValue(), '5')
  await page.reload()
  const first = saved()
  await dialog.getByRole('button', { name: 'Yes' }).click()
  assert.equal(await slider.inputValue(), '1')
  assert.equal((await first).request().postDataJSON().current_page, 1)
  await reopen(1)
  await reopen(3)
  await reopen(4)
  a.openStatus = 'unread'
  await reopen(5)
  a.openStatus = 'read'
  await reopen(5, 5, '?page=5')
  await page.goto(reader)
  await check.check()
  const pref = preference(),
    progress = saved()
  await dialog.getByRole('button', { name: 'Yes' }).click()
  assert.equal((await pref).request().postDataJSON().ui_settings.browser.completedReopen, 'restart')
  await progress
  assert.equal(
    await page.evaluate(
      () => JSON.parse(localStorage.getItem('nitold.browser.u')).settings.completedReopen,
    ),
    'restart',
  )
  const autoSave = saved()
  await reopen(5, 1)
  await page.getByAltText('Page 1', { exact: true }).waitFor()
  assert.equal((await autoSave).request().postDataJSON().current_page, 1)
  await reopen(5, 5, '?page=5')
  await settings('stay')
  await reopen(5)
  await settings('ask')
  await page.goto(reader)
  await check.check()
  const stay = preference()
  await dialog.getByRole('button', { name: 'No' }).click()
  assert.equal((await stay).request().postDataJSON().ui_settings.browser.completedReopen, 'stay')
  await reopen(5)
})

async function enableRestart(page, origin) {
  await page.goto(origin + '/settings?tab=reader')
  const saved = page.waitForResponse(
    (r) => r.url().endsWith('/me/preferences') && r.request().method() === 'PUT' && r.ok(),
  )
  await page.getByLabel('When reopening a finished work').selectOption('restart')
  await saved
  await page.waitForFunction(
    () => !JSON.parse(localStorage.getItem('nitold.browser.u')).pending.length,
  )
}

test('auto restart does not lock the previous-work turn behind its page-one save', async (t) => {
  const { origin, page, events, books } = await setupReaderCatalog(t, {
    mode: 'single',
    direction: 'ltr',
  })
  const errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  await enableRestart(page, origin)
  for (const book of books) Object.assign(book, { current_page: 5, openStatus: 'read' })
  await page.goto(origin + '/')
  await page.getByRole('link', { name: 'Read Work a' }).click()
  const slider = page.getByRole('slider')
  assert.equal(await slider.inputValue(), '1')
  await page.keyboard.press('End')
  const gate = Promise.withResolvers()
  await page.route('**/archives/b/progress', async (route) => {
    await gate.promise
    await route.fallback()
  })
  const saving = page.waitForRequest('**/archives/b/progress')
  await page.keyboard.press('ArrowRight')
  await page.getByRole('heading', { name: 'Work b' }).waitFor()
  assert.equal((await saving).postDataJSON().current_page, 1)
  try {
    assert.equal(await slider.inputValue(), '1')
    await page.keyboard.press('ArrowLeft')
    // startAt=end is an explicit jump, even though A is finished too.
    await page.getByRole('heading', { name: 'Work a' }).waitFor()
    assert.equal(await slider.inputValue(), '5')
    await page.keyboard.press('ArrowLeft')
    assert.equal(await slider.inputValue(), '4')
  } finally {
    const saved = page.waitForResponse('**/archives/b/progress')
    gate.resolve()
    await saved
  }
  assert.deepEqual(events, ['open a', 'save a:5', 'open b', 'open a', 'save b:1'])
  assert.deepEqual(errors, [])
})

test('auto restart opens with journaled defaults during a pending preferences PUT and a progress conflict', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {}, [4, 5, 5])
  await enableRestart(page, origin)
  await page.evaluate(
    (defaults) => {
      localStorage.setItem('nitold.reader.pending.u', JSON.stringify(defaults))
      document.cookie = `nitold_reader_device=${encodeURIComponent(JSON.stringify({ mode: 'double' }))}; Path=/`
    },
    readerSettings({ direction: 'ltr' }),
  )
  await page.route('**/archives/a/reader-settings', (r) =>
    r.fulfill({ json: { row_version: 1, settings: { cover_offset: false } } }),
  )
  books[0].current_page = 3 // [3,4] really is the end without the cover offset.
  const gate = Promise.withResolvers()
  await page.route('**/me/preferences', async (r) => {
    if (r.request().method() === 'PUT') await gate.promise
    await r.fallback()
  })
  let opens = 0
  const writes = []
  await page.route('**/archives/a/open', (r) =>
    r.fulfill({
      json: {
        revision_id: 'r',
        current_page: ++opens === 1 ? books[0].current_page : 1,
        read_status: 'read',
        row_version: opens,
      },
    }),
  )
  await page.route('**/archives/a/progress', (r) => {
    const body = r.request().postDataJSON()
    writes.push([body.current_page, body.row_version])
    return writes.length === 1
      ? r.fulfill({ status: 409, json: { code: 'conflict' } })
      : r.fallback()
  })
  const pending = page.waitForRequest(
    (r) => r.url().endsWith('/me/preferences') && r.method() === 'PUT',
  )
  await page.goto(origin + '/read/a')
  try {
    await pending
    await page.getByText('1–2 / 4', { exact: true }).waitFor()
    await page.waitForResponse((r) => r.url().endsWith('/open') && opens === 2)
    await assertFitHeight(page, 2)
    const saved = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
    await page.keyboard.press('ArrowRight')
    await saved
    assert.deepEqual(writes, [
      [1, 1],
      [3, 2],
    ])
    assert.equal(opens, 2)
  } finally {
    gate.resolve()
  }
  await page.waitForFunction(() => !localStorage.getItem('nitold.reader.pending.u'))
  assert.equal(await page.getByRole('slider').inputValue(), '3')
})

test('a remembered restart beats an older preferences GET even if its PUT finishes during open', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, { mode: 'webtoon', fit: 'width' })
  for (const book of books) book.current_page = 5
  const save = Promise.withResolvers(),
    open = Promise.withResolvers()
  let attempts = 0
  let prefs = {
    ...emptyPrefs,
    reader_settings: { mode: 'webtoon', fit: 'width' },
    ui_settings: { browser: { completedReopen: 'ask' } },
  }
  await page.route('**/me/preferences', async (r) => {
    if (r.request().method() === 'PUT') {
      if (++attempts === 1) {
        prefs.row_version++
        return r.fulfill({ status: 409, json: { code: 'conflict' } })
      }
      await save.promise
      prefs = { ...r.request().postDataJSON(), row_version: prefs.row_version + 1 }
    }
    return r.fulfill({ json: prefs })
  })
  await page.route('**/archives/b/open', async (r) => {
    await open.promise
    await r.fallback()
  })
  await page.goto(origin + '/')
  await page.getByRole('link', { name: 'Read Work a' }).click()
  const dialog = page.getByRole('dialog', { name: 'Finished reading' })
  await dialog.getByRole('checkbox').check()
  const retry = page.waitForRequest(
    (r) =>
      r.method() === 'PUT' &&
      r.url().endsWith('/me/preferences') &&
      r.postDataJSON().row_version === 1,
  )
  await dialog.getByRole('button', { name: 'Yes' }).click()
  await retry
  await page.keyboard.press('ArrowRight')
  assert.equal(await page.getByRole('slider').inputValue(), '2')
  const stale = page.waitForResponse(
    (r) => r.request().method() === 'GET' && r.url().endsWith('/me/preferences'),
  )
  await page.locator('.reader-nav').getByRole('button', { name: 'Next work: Work b' }).click()
  await stale
  save.resolve()
  await page.waitForFunction(
    () => !JSON.parse(localStorage.getItem('nitold.browser.u')).pending.length,
  )
  open.resolve()
  await page.locator('.reader-head h1').filter({ hasText: 'Work b' }).waitFor()
  assert.equal(await page.locator('.reader-nav input').inputValue(), '1')
  assert.equal(await dialog.count(), 0)
  assert.equal(await page.locator('.webtoon').evaluate((el) => el.scrollTop), 0)
  await page.keyboard.press('ArrowRight')
  assert.equal(await page.getByRole('slider').inputValue(), '2')
  assert.equal(attempts, 2)
})

test('remembered restart releases the modal and shows page one even if its decode never settles', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, { mode: 'single' })
  books[0].current_page = 5
  const errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  await page.addInitScript(() => {
    const decode = HTMLImageElement.prototype.decode
    HTMLImageElement.prototype.decode = function () {
      return new URL(this.src).pathname.endsWith('/pages/1')
        ? new Promise(() => {})
        : decode.call(this)
    }
  })
  await page.goto(origin + '/')
  const link = page.getByRole('link', { name: 'Read Work a' })
  await link.click()
  const dialog = page.getByRole('dialog', { name: 'Finished reading' })
  await dialog.getByRole('checkbox').check()
  await dialog.getByRole('button', { name: 'Yes' }).click()
  await dialog.waitFor({ state: 'detached' })
  await assertBars(page, true)
  assert.equal(await page.getByRole('slider').inputValue(), '1')
  await page.getByAltText('Page 1', { exact: true }).waitFor()
  await page.keyboard.press('ArrowLeft')
  await page.getByAltText('Page 2', { exact: true }).waitFor()
  const saved = page.waitForResponse(
    (r) => r.url().endsWith('/progress') && r.request().postDataJSON().current_page === 5,
  )
  await page.keyboard.press('End')
  await page.locator('.reader-head a').click()
  await saved
  await link.click()
  assert.equal(await page.getByRole('slider').inputValue(), '1')
  await page.locator('.zone.left').click()
  await page.getByAltText('Page 2', { exact: true }).waitFor()
  assert.deepEqual(errors, [])
})

test('local auto restart only treats the solo back cover as the end of a five-page work', async (t) => {
  const { origin, page, events } = await setupReaderCatalog(t, { mode: 'double' })
  await enableRestart(page, origin)
  await page.getByLabel('Keep reading progress in this browser only').check()
  await page.goto(origin + '/')
  await page.getByRole('link', { name: 'Read Work c' }).click()
  const slider = page.getByRole('slider')
  await slider.fill('4')
  await page.reload()
  await page.getByText('4–5 / 5', { exact: true }).waitFor()
  await page
    .locator('.reader-nav')
    .getByRole('button', { name: 'Next work', disabled: true })
    .waitFor()
  const end = page.getByText('End of list', { exact: true })
  assert.equal(await end.count(), 0)
  await page.locator('.zone.left').click()
  await end.waitFor()
  assert.equal(await slider.inputValue(), '5')
  assert.ok(await page.locator('.zone.left').isDisabled())
  await page.reload()
  assert.equal(await slider.inputValue(), '1')
  await page.keyboard.press('ArrowLeft')
  await page.getByText('2–3 / 5', { exact: true }).waitFor()
  assert.equal(
    await page.evaluate(
      () => JSON.parse(localStorage.getItem('nitold:local-progress:u')).c.current_page,
    ),
    2,
  )
  assert.deepEqual(events, [])
})

test('local strip restarts at the top, without opening or writing cloud progress', async (t) => {
  const { origin, page, events } = await setupReaderCatalog(t, { mode: 'webtoon', fit: 'width' })
  await page.goto(origin + '/settings?tab=reader')
  await page.getByLabel('Keep reading progress in this browser only').check()
  const slider = page.getByRole('slider')
  await page.goto(origin + '/read/a')
  await slider.fill('5')
  await page.reload()
  const prompt = page.getByRole('dialog', { name: 'Finished reading' })
  await prompt.getByRole('checkbox').check()
  const stored = page.waitForResponse(
    (r) => r.url().endsWith('/me/preferences') && r.request().method() === 'PUT',
  )
  await prompt.getByRole('button', { name: 'Yes' }).click()
  await stored
  assert.equal(await slider.inputValue(), '1')
  assert.equal(await page.locator('.webtoon').evaluate((el) => el.scrollTop), 0)
  await slider.fill('5')
  await page.reload()
  assert.equal(await slider.inputValue(), '1')
  assert.equal(await page.locator('.webtoon').evaluate((el) => el.scrollTop), 0)
  await page.waitForFunction(
    () => JSON.parse(localStorage.getItem('nitold:local-progress:u')).a.current_page === 1,
  )
  assert.deepEqual(events, [])
})

test('copy title stays beside the heading, works without Clipboard API and does not move the controls', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {})
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin })
  books[1].title = '星の図鑑 · Atlas of Stars '.repeat(20)
  await page.goto(origin + '/read/a')
  const head = page.locator('.reader-head')
  const copy = head.locator('.reader-title h1 + button[title="Copy title"]')
  const copied = head.getByRole('button', { name: 'Title copied' })
  const rect = await copy.boundingBox(),
    title = await head.locator('h1').boundingBox()
  assert.ok(rect.x - title.x - title.width < 6)
  await copy.click()
  await copied.locator('svg path').waitFor()
  assert.equal(await copied.locator('rect').count(), 0)
  assert.deepEqual(await copied.boundingBox(), rect)
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), books[0].title)
  await copy.waitFor()
  await page.goto(origin + '/read/b')
  await copy.waitFor()
  for (const width of [280, 320, 390, 1280]) {
    await page.setViewportSize({ width, height: 800 })
    assert.ok(
      await head.evaluate((el) => {
        const title = el.querySelector('h1'),
          btn = title.nextElementSibling
        return (
          el.scrollWidth <= el.clientWidth &&
          title.scrollWidth > title.clientWidth &&
          btn.getBoundingClientRect().right <=
            el.querySelector('[aria-keyshortcuts="Shift+F"]').getBoundingClientRect().left
        )
      }),
    )
  }
  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => {
      throw new Error('denied')
    }
  })
  await copy.click()
  await copied.waitFor()
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), books[1].title)
  assert.equal(await page.locator('textarea').count(), 0)
})

test('reader advances through the catalog, flushing a final spread and preserving the catalog page', async (t) => {
  const { origin, page, offsets, events } = await setupReaderCatalog(
    t,
    { mode: 'double', cover_offset: false },
    [4, 1, 1],
  )
  const catalog = origin + '/?sort=title&limit=2'
  await page.goto(catalog)
  await page.getByRole('link', { name: 'Read Work a', exact: true }).click()
  const nav = page.locator('.reader-nav')
  const first = nav.getByRole('button', { name: 'First page' })
  const last = nav.getByRole('button', { name: 'Last page' })
  const slider = nav.getByRole('slider')
  async function assertFooterDirection(dir) {
    await first.waitFor()
    assert.equal(await nav.getAttribute('dir'), dir)
    assert.equal(await slider.getAttribute('dir'), dir)
    assert.equal(await nav.locator('.page-readout').getAttribute('dir'), 'ltr')
  }
  await assertFooterDirection('rtl')
  assert.ok(await first.isDisabled())
  await last.click()
  assert.equal(await slider.inputValue(), '4')
  assert.ok(await last.isDisabled())
  await first.click()
  assert.equal(await slider.inputValue(), '1')
  await page.keyboard.press('End')
  assert.equal(await slider.inputValue(), '4')
  await page.keyboard.press('Home')
  assert.equal(await slider.inputValue(), '1')
  await settingsButton(page).click()
  await page.keyboard.press('End')
  assert.equal(await slider.inputValue(), '1', 'settings should suppress reader shortcuts')
  await page.getByRole('button', { name: 'RTL · right to left' }).click()
  await assertFooterDirection('ltr')
  await page.getByRole('button', { name: 'LTR · left to right' }).click()
  await settingsButton(page).click()
  await page.locator('.zone.left').click() // RTL, no cover offset: final spread 3–4
  await assertFitHeight(page, 2)
  assert.ok(await last.isDisabled(), 'the final spread already includes the last page')
  assert.equal(await page.getByRole('slider').inputValue(), '3')
  assert.deepEqual(offsets, [0])
  await page.keyboard.press('ArrowLeft')
  const next = nav.getByRole('button', { name: 'Next work: Work c' })
  await next.waitFor()
  assert.equal(new URL(page.url()).pathname, '/read/b')
  assert.deepEqual(events.slice(-2), ['save a:4', 'open b'])
  assert.deepEqual(offsets, [0, 2])
  await next.click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
  const library = page.locator('.reader-head a:not([download])')
  const back = new URL(await library.getAttribute('href'), origin)
  assert.equal(back.href, catalog)
  await nav.getByRole('button', { name: 'Next page', disabled: true }).waitFor()
  await page.keyboard.press('Space')
  await page
    .getByRole('status')
    .getByText(/End of list/)
    .waitFor()
  assert.deepEqual(offsets, [0, 2])

  // A → B → C occupies just one reader entry, even across catalog pages.
  await page.goBack()
  await page.waitForURL(catalog)
  await page.getByRole('link', { name: 'Read Work b', exact: true }).click()
  await next.waitFor()
  await settingsButton(page).click()
  await page.getByLabel('Reading mode').selectOption('webtoon')
  await settingsButton(page).click()
  await assertFooterDirection('ltr')
  const end = page.locator('.webtoon-end')
  const endNext = end.getByRole('button', { name: 'Next work: Work c' })
  assert.equal(await endNext.innerText(), 'Next work')
  await endNext.click()
  await page.getByRole('heading', { name: 'Work c' }).waitFor()
  await settingsButton(page).click()
  await page.getByLabel('Reading mode').selectOption('webtoon')
  await settingsButton(page).click()
  await end.getByText('End of list').waitFor()
  await end.getByRole('link', { name: 'Library' }).click()
  assert.equal(page.url(), back.href)
})

test('reader switches works without replacing the original overview as its exit', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, {}, [5, 1, 1])
  await page.goto(origin + '/?sort=title&limit=2')
  await page.getByRole('link', { name: 'Work a', exact: true }).click()
  await page.getByRole('link', { name: 'Read', exact: true }).click()
  for (const id of ['b', 'c']) {
    await page.getByRole('button', { name: `Next work: Work ${id}` }).click()
    await page.locator('.reader-head').getByText(`Work ${id}`).waitFor()
  }
  assert.equal(
    await page.locator('.reader-head a:not([download])').getAttribute('href'),
    '/archives/a',
  )
  await page.goBack()
  await page.waitForURL(origin + '/archives/a')
  await page.locator('.overview-hero').getByText('Work a', { exact: true }).waitFor()
})

test('direct reader links can switch works mid-book using the library as fallback', async (t) => {
  const { origin, page, offsets } = await setupReaderCatalog(t, {})
  await page.goto(origin + '/read/b')
  await page.getByRole('heading', { name: 'Work b' }).waitFor()
  await page.waitForLoadState('networkidle')
  assert.deepEqual(offsets, [])
  await page.getByRole('slider').fill('3')
  await page.getByRole('button', { name: 'Previous work', exact: true }).click()
  await page.getByRole('heading', { name: 'Work a' }).waitFor()
  assert.deepEqual(offsets, [0])
  assert.equal(await page.getByRole('slider').inputValue(), '1')
  await page.getByRole('button', { name: 'Previous work', disabled: true }).waitFor()
  await page.locator('.reader-head a:not([download])').click()
  await page.waitForURL(origin + '/')
})

test('overview and reader show memberships inline and a reader script refreshes the work', async (t) => {
  const { origin, page, books } = await setupReaderCatalog(t, {})
  const a = books[0]
  a.can_manage = true
  const categories = [
    { id: 's', name: 'Shelf', kind: 'static', can_edit: true },
    { id: 'r', name: 'Shared', kind: 'static', can_edit: false },
    { id: 'd', name: 'Saved search', kind: 'dynamic', can_edit: true },
  ].map((c) => ({ ...c, library_id: a.library_id }))
  let inShelf = true
  await page.route('**/api/v1/categories**', (route) => {
    const req = route.request(),
      url = new URL(req.url())
    if (req.method() === 'GET') {
      if (url.pathname.endsWith('/s/archives'))
        return route.fulfill({ json: { items: [a], total: 1 } })
      assert.equal(url.searchParams.get('library_id'), a.library_id)
      return route.fulfill({ json: { items: categories } })
    }
    assert.deepEqual(req.postDataJSON(), { archive_ids: [a.id] })
    if (url.pathname.endsWith('/memberships'))
      return route.fulfill({ json: { counts: { s: Number(inShelf), d: 1, r: 1 } } })
    assert.equal(url.pathname, '/api/v1/categories/s/archives' + (inShelf ? '/remove' : ''))
    inShelf = !inShelf
    return route.fulfill({ json: inShelf ? { added: 1 } : { removed: 1 } })
  })
  async function checkCategories(scope) {
    const row = scope.locator('.archive-categories')
    const shelf = row.getByRole('link', { name: 'Shelf' })
    assert.equal(await shelf.getAttribute('href'), '/?library_id=lib&category=s')
    assert.equal(await row.getByRole('link').count(), 3)
    const remove = row.getByRole('button', { name: 'Remove from Shelf' })
    assert.equal(await row.locator('.pill-remove').count(), 1)
    await remove.click()
    await shelf.waitFor({ state: 'detached' })
    await row.getByRole('button', { name: 'Add to category' }).click()
    const picker = row.getByRole('dialog', { name: 'Add to category' })
    await picker.getByRole('checkbox', { name: 'Shelf', checked: false }).click()
    await picker.getByRole('checkbox', { name: 'Shelf', checked: true }).waitFor()
    await shelf.waitFor()
    await page.keyboard.press('Escape')
    await picker.waitFor({ state: 'hidden' })
    assert.ok(await shelf.isVisible())
  }
  await page.goto(origin + '/archives/a')
  await checkCategories(page.locator('.overview-hero'))
  await page.getByRole('link', { name: 'Read', exact: true }).click()
  const head = page.locator('.reader-head')
  assert.equal(await head.locator('a[download]').count(), 0)
  const download = page.locator('.reader-foot').getByRole('link', { name: 'Download', exact: true })
  assert.equal(await download.getAttribute('href'), '/media/v1/archives/a/download')
  assert.ok(await download.evaluate((el) => el.hasAttribute('download')))
  const info = head.getByRole('button', { name: 'Work details' })
  const drawer = page.locator('aside.drawer[role=dialog][aria-modal=false]')
  await info.click()
  await drawer.waitFor()
  assert.equal(await drawer.locator('a[download], .tabs, textarea').count(), 0)
  assert.equal(await drawer.getByRole('button', { name: /Overview|Page thumbnails/ }).count(), 0)
  assert.doesNotMatch(await drawer.innerText(), /bookmarks?|personal note/i)
  await checkCategories(drawer)

  const tag = { id: 1, namespace: 'topic', name: 'sky', normalized_key: 'topic:sky' }
  const run = {
    id: 'run',
    archive_id: a.id,
    status: 'succeeded',
    apply_status: 'applied',
    patch_diff: { before: {}, patch: { addLabels: [{ namespace: 'topic', value: 'sky' }] } },
  }
  await page.route('**/api/v1/plugins/configs?library_id=lib', (r) =>
    r.fulfill({
      json: {
        items: ['login', 'metadata', 'script', 'tagger'].map((id) => ({
          id,
          name: id,
          types: [id],
          enabled: true,
          library_id: null,
          input_schema:
            id === 'script' ? { type: 'object', properties: { topic: { type: 'string' } } } : null,
        })),
      },
    }),
  )
  await page.route('**/api/v1/plugins/runs', (r) => {
    assert.deepEqual(r.request().postDataJSON(), {
      config_id: 'script',
      archive_id: a.id,
      dry_run: false,
      input: { topic: 'sky' },
    })
    a.labels = [tag]
    a.title = 'After script'
    a.source_url = 'https://example.org/updated'
    return r.fulfill({ json: run })
  })
  const trigger = drawer.getByRole('button', { name: 'Run plugin' })
  const plugin = page.getByRole('dialog', { name: 'Run plugin' })
  const config = plugin.getByLabel('Configuration')
  const title = drawer.getByLabel('Title', { exact: true })
  await title.fill('Temporary')
  await title.fill(a.title)
  await trigger.click()
  await config.selectOption('script')
  assert.deepEqual(await config.locator('option').evaluateAll((opts) => opts.map((o) => o.value)), [
    'metadata',
    'script',
    'tagger',
  ])
  await plugin.getByLabel('topic').fill('sky')
  const runButton = plugin.getByRole('button', { name: 'Run', exact: true })
  await runButton.click()
  await plugin.getByText('+ topic:sky').waitFor()
  await drawer.locator('.pill.tag').filter({ hasText: 'topic:sky' }).waitFor()
  await drawer.locator('a.source-link[href="https://example.org/updated"]').waitFor()
  assert.equal(
    await drawer.locator('.metadata-editor input[required]').inputValue(),
    'After script',
  )
  await config.selectOption('metadata')
  await runButton.waitFor()
  assert.equal(await plugin.locator('.plugin-diff, .notice').count(), 0)
  await plugin.getByRole('button', { name: 'Close' }).click()
  await plugin.waitFor({ state: 'detached' })
  await drawer.getByRole('link', { name: 'topic:sky' }).waitFor()
  await head.getByRole('heading', { name: 'After script' }).waitFor()
  await drawer.getByRole('link', { name: 'Shelf' }).click()
  await page.waitForURL(origin + '/?library_id=lib&category=s')
  await page.getByRole('link', { name: 'After script', exact: true }).waitFor()
})

test('reader header stays interactive with the drawer open in every display mode', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, {})
  await page.goto(origin + '/read/a')
  const head = page.locator('.reader-head')
  const drawer = page.locator('aside.drawer')
  const info = head.getByRole('button', { name: 'Work details' })
  await info.click()
  for (const [mode, button] of [
    ['normal'],
    ['web-fullscreen', 'Fill browser window'],
    ['native-fullscreen', 'Enter system fullscreen'],
  ]) {
    if (button) await head.getByRole('button', { name: button }).click()
    await page.locator(`.reader[data-display-mode="${mode}"]`).waitFor()
    await page.mouse.move(180, 400)
    await page.waitForTimeout(420) // beyond fullscreen auto-hide + slide
    assert.equal(await info.getAttribute('aria-pressed'), 'true')
    await info.click({ trial: true })
    await settingsButton(page).click({ trial: true })
  }
  await head.getByRole('button', { name: 'Exit system fullscreen' }).click()
  await page.locator('.reader[data-display-mode="normal"]').waitFor()
  await info.click()
  await drawer.waitFor({ state: 'detached' })
  assert.equal(await info.getAttribute('aria-pressed'), 'false')
  await page.keyboard.press('i')
  await drawer.waitFor()
  await page.keyboard.press('i')
  await drawer.waitFor({ state: 'detached' })
  await info.click()
  await drawer.getByRole('button', { name: 'Close' }).click()
  await drawer.waitFor({ state: 'detached' })
  await info.click()
  await settingsButton(page).click()
  await page.locator('.reader-settings-panel').waitFor()
  assert.equal(await drawer.count(), 0)
})

test('reader return pops the reader entry instead of duplicating the root catalog', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, {})
  async function checkReturn(id = 'a') {
    await page.locator('.reader-head a:not([download])').click()
    await page.waitForURL(origin + '/')
    await page.goForward()
    await page.waitForURL(origin + '/read/' + id)
  }
  await page.goto(origin + '/')
  await page.getByRole('link', { name: 'Read Work a', exact: true }).click()
  await checkReturn()
  // Also exercise the bare root representation rather than the empty query '/?'.
  await page.evaluate(() => {
    const state = history.state
    state.usr.back = state.usr.queue.back = '/'
    history.replaceState(state, '')
  })
  await page.reload()
  await page.locator('.reader-nav').getByRole('button', { name: 'Last page' }).click()
  await page.getByRole('button', { name: 'Next work: Work b' }).click()
  await page.getByRole('heading', { name: 'Work b' }).waitFor()
  await checkReturn('b')
})

for (const [mode, direction, zone, readout] of [
  ['double', 'rtl', 'right', '5 / 5'],
  ['single', 'ltr', 'left', '5 / 5'],
]) {
  test(`reader goes back across catalog pages to the last ${mode} view (${direction})`, async (t) => {
    const { origin, page, offsets, books } = await setupReaderCatalog(t, { mode, direction })
    books[1].current_page = 5 // startAt=end must bypass the finished prompt even here.
    const catalog = origin + '/?sort=title&limit=2&offset=2'
    await page.goto(catalog)
    await page.getByRole('link', { name: 'Read Work c' }).click()
    const nav = page.locator('.reader-nav')
    await page.getByRole('heading', { name: 'Work c' }).waitFor()
    await page.keyboard.press('Shift+Space')
    await page.getByRole('heading', { name: 'Work b' }).waitFor()
    assert.equal(await page.locator('dialog[open]').count(), 0)
    assert.deepEqual(offsets, [2, 0])
    assert.equal(await nav.locator('.page-readout').innerText(), readout)
    await page.keyboard.press('Home')
    await nav.getByRole('button', { name: 'Previous work: Work a' }).waitFor()
    const previousZone = page.locator('.zone.' + zone)
    await previousZone.click()
    await page.getByRole('heading', { name: 'Work a' }).waitFor()
    assert.equal(await nav.locator('.page-readout').innerText(), readout)
    await page.keyboard.press('Home')
    await nav.getByRole('button', { name: 'Previous page', disabled: true }).waitFor()
    assert.ok(await previousZone.isDisabled())
    assert.deepEqual(offsets, [2, 0])
    await page.goBack()
    await page.waitForURL(catalog)
  })
}

test('strip reader enters the previous last page and Shift+Space leaves only at the top', async (t) => {
  const { origin, page } = await setupReaderCatalog(t, { mode: 'webtoon', fit: 'width' })
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto(origin + '/')
  await page.getByRole('link', { name: 'Read Work c' }).click()
  await page.locator('.webtoon').waitFor()
  await page.keyboard.press('Shift+Space')
  const strip = page.locator('.webtoon')
  async function assertStripEnd(title) {
    await page.getByRole('heading', { name: title }).waitFor()
    assert.equal(await page.getByRole('slider').inputValue(), '5')
    assert.ok(
      await strip.evaluate(
        (el) => el.scrollTop > 0 && el.scrollTop === el.querySelector('[data-page="5"]').offsetTop,
      ),
    )
  }
  await assertStripEnd('Work b')
  // The strip always uses LTR navigation, even with the default RTL paged setting.
  for (const [key, expected] of [
    ['ArrowLeft', '4'],
    ['ArrowRight', '5'],
    ['a', '4'],
    ['d', '5'],
  ]) {
    await page.keyboard.press(key)
    assert.equal(await page.getByRole('slider').inputValue(), expected)
  }
  await page.keyboard.press('Home')
  await page.getByRole('button', { name: 'Previous work: Work a' }).waitFor()
  await strip.evaluate((el) => (el.scrollTop = 80))
  await page.keyboard.press('Shift+Space')
  await page.waitForFunction(() => document.querySelector('.webtoon')?.scrollTop === 0)
  assert.equal(page.url(), origin + '/read/b')
  await page.keyboard.press('Shift+Space')
  await assertStripEnd('Work a')
})

test('built-in packages, structured cookies, login checks and linked metadata configurations', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const builtins = ['eh-login', 'neo-ehentai', 'date-added'].map((builtin_name) => ({
    builtin_name,
    package_sha256: `current-${builtin_name}`,
    manifest: JSON.parse(
      readFileSync(
        new URL(`../../internal/plugins/builtin/${builtin_name}/plugin.json`, import.meta.url),
        'utf8',
      ),
    ),
  }))
  const packages = builtins.map(({ builtin_name: id, manifest, package_sha256 }) => {
    // The installed manifest wins even if the embedded package has a different version.
    const version = id === 'neo-ehentai' ? '0.9.0' : manifest.version
    return {
      id,
      package_sha256,
      manifest: { ...manifest, version },
      display_name: manifest.name,
      plugin_key: manifest.id,
      version,
    }
  })
  const configs = [],
    writes = [],
    cookies = [],
    tests = []
  let installed = [],
    revoked = false
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      key = req.method() + ' ' + new URL(req.url()).pathname.slice(7)
    const json = (data, status = 200) => r.fulfill({ status, json: data })
    switch (key) {
      case 'GET /auth/me':
        return json({ id: 'u', role: 'admin', name: 'User' })
      case 'POST /auth/csrf':
        return json({ csrf_token: 'token' })
      case 'GET /me/preferences':
        return json(emptyPrefs)
      case 'GET /admin/plugins':
        return json({
          items: installed,
          builtin_items: builtins,
          dev_items: [],
          runtime: {
            enabled: true,
            mode: 'local',
            deno_available: true,
            dev_dir_configured: false,
          },
        })
      case 'POST /admin/plugins': {
        const data = req.postDataJSON()
        writes.push(data)
        if (data.sync_builtins) {
          installed = packages
          return json({ items: installed })
        }
        const pkg = packages.find((p) => p.id === data.builtin_name)
        // Simulate a same-version built-in update after the initial install.
        installed = installed.length ? [pkg] : [{ ...pkg, package_sha256: 'prior' }]
        return json(pkg, 201)
      }
      case 'GET /admin/plugin-configs':
        return json({ items: configs })
      case 'POST /admin/plugin-configs': {
        const data = req.postDataJSON()
        assert.ok(!('name' in data || 'library_id' in data))
        assert.ok(!configs.some((c) => c.plugin_id === data.plugin_id))
        const pkg = installed.find((p) => p.id === data.plugin_id)
        const config = {
          login_config_id: null,
          ...data,
          name: pkg.manifest.name,
          library_id: null,
          id: 'config-' + configs.length,
          row_version: 1,
        }
        configs.push(config)
        return json(config, 201)
      }
      case 'PATCH /admin/plugin-configs/config-0':
      case 'PATCH /admin/plugin-configs/config-1':
      case 'PATCH /admin/plugin-configs/config-2': {
        const c = configs.find((c) => key.endsWith('/' + c.id))
        const data = req.postDataJSON()
        assert.ok(!('name' in data || 'library_id' in data || 'plugin_id' in data))
        assert.equal(data.row_version, c.row_version)
        Object.assign(c, data, { row_version: c.row_version + 1 })
        // Simulate reopening a disabled configuration with a custom grant.
        if (c.id === 'config-1' && !c.enabled) c.grants = { 'archive.read': ['meta'] }
        return json(c)
      }
      case 'GET /admin/plugin-configs/config-0/secrets':
        return json({
          items: cookies.length
            ? [
                {
                  secret_name: 'eh_cookie',
                  row_version: cookies.length,
                  rotated_at: '2025-01-01T00:00:00Z',
                  revoked_at: revoked ? '2025-01-02T00:00:00Z' : null,
                },
              ]
            : [],
        })
      case 'DELETE /admin/plugin-configs/config-0/secrets/eh_cookie':
        revoked = true
        return r.fulfill({ status: 204 })
      case 'PUT /admin/plugin-configs/config-0/secrets/eh_cookie':
        revoked = false
        cookies.push(req.postDataJSON())
        return r.fulfill({ status: 204 })
      case 'POST /admin/plugin-configs/config-0/test-login':
        tests.push(req.postDataJSON())
        if (tests.length > 2) return json({ code: 'unavailable' }, 503)
        return json({
          ok: tests.length === 1,
          message: tests.length === 1 ? 'Cookie accepted' : 'Cookie expired',
          logs: tests.length === 1 ? [] : [{ level: 'info', message: 'Session ended' }],
        })
      default:
        return json({ items: [] })
    }
  })
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  await page.goto(origin + '/settings?tab=plugins')
  const rows = page.locator('details.plugin-row'),
    titles = rows.locator('summary.plugin-row-summary strong')
  await titles.first().waitFor()
  const names = ['EHentai Login', 'Date Added', 'NeoEHentai']
  assert.deepEqual(await titles.allTextContents(), names)
  await page.locator('.plugin-run-stats small').filter({ hasText: /^0$/ }).waitFor()
  assert.equal(await page.locator('.plugin-row[open], .plugin-runs-details[open]').count(), 0)
  assert.equal(await page.getByText('Built-in Default Plugins').count(), 0)
  const row = (name) =>
    rows.filter({ has: page.locator('.plugin-row-summary strong').filter({ hasText: name }) })
  const login = row('EHentai Login'),
    neo = row('NeoEHentai'),
    date = row('Date Added')
  const summary = (r) => r.locator('summary.plugin-row-summary')
  const advanced = (r) =>
    r.locator('.plugin-subpanel > summary > span').filter({ hasText: /^Advanced$/ })
  assert.equal(await rows.locator('summary.plugin-row-summary .badge').count(), 0)
  const differs = summary(login).getByText('Built-in differs')
  assert.equal(await differs.count(), 0)
  await summary(login).press('Enter')
  await login.getByLabel('Enabled').waitFor()
  assert.equal(await login.locator('.plugin-subpanel[open]').count(), 0)
  assert.equal(await login.getByLabel('Verify ExHentai').isVisible(), false)
  await advanced(login).click()
  await login.getByText('Declared access: R (Read-only)').waitFor()
  const description = login.locator('.plugin-description')
  assert.equal(await description.textContent(), builtins[0].manifest.description)
  assert.ok(
    await description.evaluate((el) => {
      const style = getComputedStyle(el)
      return (
        style.whiteSpace !== 'nowrap' &&
        style.textOverflow !== 'ellipsis' &&
        el.clientHeight > parseFloat(style.lineHeight) &&
        el.scrollWidth <= el.clientWidth
      )
    }),
  )
  assert.equal(await login.getByLabel('Auto-run on new galleries').count(), 0)
  assert.ok(await login.getByLabel('Enabled').isChecked())
  assert.ok(await login.getByLabel('Verify ExHentai').isChecked())
  await advanced(login).click()
  const member = login.getByLabel('ipb_member_id', { exact: true }),
    hash = login.getByLabel('ipb_pass_hash', { exact: true })
  for (const field of [
    member,
    hash,
    login.getByLabel('igneous', { exact: true }),
    login.getByLabel('star', { exact: true }),
  ]) {
    assert.ok(await field.isVisible())
    assert.equal(await field.getAttribute('type'), 'password')
  }
  await checkPluginLayout(page)
  await member.fill('42')
  await hash.fill('fixture')
  const oldHash = await hash.elementHandle()
  const secretUrl = '**/admin/plugin-configs/config-0/secrets'
  const failNextCookie = () =>
    page.route(
      secretUrl + '/eh_cookie',
      (r) => r.fulfill({ status: 503, json: { code: 'unavailable' } }),
      { times: 1 },
    )
  const partialError = login.locator('.plugin-save-error:focus').getByText(/Re-enter them to retry/)
  // The editor remounts while the new configuration is still loading secret metadata.
  await page.route(
    secretUrl,
    async (r) => {
      await new Promise((resolve) => setTimeout(resolve, 300))
      await r.fallback()
    },
    { times: 1 },
  )
  await failNextCookie()
  await Promise.all([page.waitForResponse(secretUrl), button('Save', login).click()])
  await member.waitFor()
  await partialError.waitFor()
  assert.equal(await oldHash.evaluate((el) => el.value), '')
  assert.equal(await member.inputValue(), '')
  assert.equal(await hash.inputValue(), '')
  assert.equal(configs[0].row_version, 1)
  assert.equal(cookies.length, 0)
  await member.fill('42')
  await hash.fill('fixture')
  await button('Save', login).click()
  const replaceCredentials = button('Replace credentials', login)
  const testLogin = button('Test Login', login)
  await login.getByText('Credentials saved').waitFor()
  assert.equal(await member.count(), 0)
  assert.equal(await button('Save', login).count(), 0)
  assert.equal(await assertBordered(replaceCredentials), await assertBordered(testLogin))
  assert.equal(configs.length, 1)
  assert.equal(configs[0].row_version, 2)
  assert.equal(writes.length, 1)
  assert.deepEqual(configs[0].grants, builtins[0].manifest.capabilities)
  assert.deepEqual(configs[0].config, { verifyExhentai: true })
  assert.equal(configs[0].enabled, true)
  assert.equal(configs[0].name, 'EHentai Login')
  assert.equal(configs[0].library_id, null)
  assert.deepEqual(cookies, [{ value: 'ipb_member_id=42; ipb_pass_hash=fixture' }])
  // A successful PATCH followed by a failed PUT must keep the replacement form open.
  async function failReplacement(version) {
    await replaceCredentials.click()
    await member.fill('99')
    await hash.fill('failed-replacement')
    const previous = await hash.elementHandle()
    await failNextCookie()
    await button('Save', login).click()
    await previous.waitForElementState('hidden')
    await partialError.waitFor()
    assert.equal(configs[0].row_version, version)
    assert.deepEqual(cookies, [{ value: 'ipb_member_id=42; ipb_pass_hash=fixture' }])
    assert.equal(await replaceCredentials.count(), 0)
    assert.equal(await testLogin.count(), 0)
    assert.equal(await member.inputValue(), '')
    assert.equal(await hash.inputValue(), '')
  }
  await failReplacement(3)
  await button('Cancel', login).click()
  await testLogin.waitFor()
  assert.equal(await login.locator('.plugin-save-error').count(), 0)
  await testLogin.click()
  await login.getByRole('status').filter({ hasText: 'Login verified. Cookie accepted' }).waitFor()
  assert.equal(await login.locator('.plugin-logs').count(), 0)
  await replaceCredentials.click()
  assert.equal(await testLogin.count(), 0)
  await member.fill('99')
  await hash.fill('discarded')
  await button('Cancel', login).click()
  await testLogin.waitFor()
  assert.equal(await login.getByText('Unsaved changes').count(), 0)
  assert.equal(await login.locator('input[type="password"]').count(), 0)
  assert.equal(await button('Save', login).count(), 0)
  assert.equal(configs[0].row_version, 3)
  assert.equal(cookies.length, 1)
  await replaceCredentials.click()
  assert.equal(await member.inputValue(), '')
  assert.equal(await hash.inputValue(), '')
  await member.fill('42')
  await hash.fill('bad;field')
  await button('Save', login).click()
  await login
    .getByRole('alert')
    .getByText(/semicolons/)
    .waitFor()
  assert.equal(configs[0].row_version, 3)
  assert.equal(await hash.inputValue(), '')
  assert.equal(await member.inputValue(), '')
  await advanced(login).click()
  await login.getByText('Saved · v1').waitFor()
  await login.getByLabel('Verify ExHentai').uncheck()
  await button('Save', login).click()
  await replaceCredentials.waitFor()
  assert.equal(configs[0].config.verifyExhentai, false)
  assert.equal(cookies.length, 1)
  await checkPluginLayout(page)
  await failReplacement(5)
  await login.getByLabel('Raw cookie string').check()
  const raw = login.locator('input').and(login.getByLabel('eh_cookie', { exact: true }))
  await raw.fill('ipb_member_id=43; ipb_pass_hash=raw')
  await button('Save', login).click()
  await replaceCredentials.waitFor()
  assert.deepEqual(cookies, [
    { value: 'ipb_member_id=42; ipb_pass_hash=fixture' },
    { value: 'ipb_member_id=43; ipb_pass_hash=raw' },
  ])
  await button('Test Login', login).click()
  await login.getByRole('status').filter({ hasText: 'Login failed. Cookie expired' }).waitFor()
  await login.locator('.plugin-logs').getByText('Session ended').waitFor()
  await button('Test Login', login).click()
  await login.getByRole('alert').waitFor()
  assert.deepEqual(tests, [{}, {}, {}])
  await advanced(login).click()
  await login.getByText('Saved · v2').waitFor()
  const revoke = button('Revoke', login)
  const prompt = page.getByRole('dialog', { name: 'Revoke' })
  await revoke.click()
  await prompt.getByText(/eh_cookie/).waitFor()
  assert.equal(revoked, false)
  await button('Cancel', prompt).click()
  assert.equal(revoked, false)
  await revoke.click()
  await button('Confirm', prompt).click()
  await login.getByText(/Revoked /).waitFor()
  assert.equal(configs[0].row_version, 6, 'confirmation buttons must not submit the configuration')
  await member.fill('42')
  await hash.fill('fixture')
  await button('Save', login).click()
  await replaceCredentials.waitFor()
  assert.equal(revoked, false)
  await differs.waitFor()
  await login.getByText(/Back up local changes/).waitFor()
  await advanced(login).click()
  const sync = page.getByRole('dialog', { name: 'Sync plugins?' })
  await button('Re-sync', login).click()
  await sync.getByText(/EHentai Login/).waitFor()
  await button('Cancel', sync).click()
  assert.equal(writes.length, 1)
  await button('Re-sync', login).click()
  await button('Confirm', sync).click()
  await differs.waitFor({ state: 'detached' })
  await button('Sync built-ins').click()
  await sync.getByText(/EHentai Login/).waitFor()
  assert.equal(writes.length, 2)
  await Promise.all([
    page.waitForResponse(
      (r) =>
        r.url().endsWith('/admin/plugins') &&
        r.request().method() === 'POST' &&
        r.request().postDataJSON().sync_builtins,
    ),
    button('Confirm', sync).click(),
  ])
  await page.locator('button:enabled').and(button('Sync built-ins')).waitFor()
  assert.deepEqual(writes, [
    { builtin_name: 'eh-login' },
    { builtin_name: 'eh-login' },
    { sync_builtins: true },
  ])
  assert.deepEqual(await titles.allTextContents(), names)
  await summary(login).click()
  await summary(neo).click()
  const link = neo.getByLabel('Use EHentai Login')
  assert.equal(await link.isChecked(), false)
  await link.check()
  assert.equal(await neo.locator('.plugin-options[open]').count(), 0)
  const options = (name) =>
    neo.locator('.plugin-options > summary').getByText(name, { exact: true })
  await options('Search and matching').click()
  await neo.getByLabel('Use ExHentai').check()
  await neo.getByLabel('Language Filter').fill('chinese')
  await options('Title and tags').click()
  assert.ok(await neo.getByLabel('Overwrite Title').isChecked())
  await neo.getByLabel('Use Japanese Title').check()
  await options('Cover search').click()
  const cover = neo.getByLabel('Use Cover Search')
  const upload = neo.getByLabel('Allow Cover Upload')
  assert.equal(await upload.isVisible(), false)
  await cover.check()
  await upload.check()
  await cover.uncheck()
  assert.ok(await upload.isDisabled())
  await neo.getByText('Off · Preferences retained').waitFor()
  await checkPluginLayout(page)
  const autoRun = (r) => r.getByLabel('Auto-run on new galleries')
  assert.equal(await autoRun(neo).isChecked(), false)
  assert.equal(await neo.getByLabel('Scope').count(), 0)
  await neo.getByLabel('Enabled', { exact: true }).uncheck()
  await autoRun(neo).check()
  assert.ok(await neo.getByLabel('Enabled', { exact: true }).isChecked())
  await button('Save', neo).click()
  await summary(neo).getByText('Enabled').waitFor()
  assert.deepEqual(configs[1].grants, builtins[1].manifest.capabilities)
  assert.equal(configs[1].enabled, true)
  assert.equal(configs[1].library_id, null)
  assert.equal(configs[1].login_config_id, configs[0].id)
  assert.deepEqual(configs[1].config, {
    ...Object.fromEntries(
      Object.entries(builtins[1].manifest.configSchema.properties).map(([key, prop]) => [
        key,
        prop.default,
      ]),
    ),
    useExhentai: true,
    allowCoverUpload: true,
    useJapaneseTitle: true,
    languageFilter: 'chinese',
  })
  await summary(neo).click()
  await summary(neo).getByText('Auto', { exact: true }).waitFor()
  assert.deepEqual(configs[1].hook_events, ['archive.imported'])
  await summary(neo).click()
  assert.ok(await autoRun(neo).isChecked())
  await autoRun(neo).uncheck()
  await advanced(neo).click()
  assert.equal(
    await neo.locator('.plugin-capabilities input, input[name="http.domains"]').count(),
    0,
  )
  assert.equal(await neo.getByText('Grant all declared permissions').count(), 0)
  await neo.getByText('Declared access: RW (Read & Write)').waitFor()
  assert.ok(await link.isChecked())
  await link.uncheck()
  await neo.getByLabel('Enabled', { exact: true }).uncheck()
  await button('Save', neo).click()
  await summary(neo).getByText('Disabled').waitFor()
  assert.equal(configs[1].login_config_id, null)
  assert.deepEqual(configs[1].hook_events, [])
  assert.equal(await summary(neo).getByText('Auto', { exact: true }).count(), 0)
  assert.equal(configs[1].enabled, false)
  const resetGrants = neo.getByLabel('Replace differing permissions with all declared permissions')
  await resetGrants.waitFor()
  await autoRun(neo).check()
  await neo.getByLabel('Enabled', { exact: true }).uncheck()
  await neo.getByText('Auto-run is paused while this configuration is disabled.').waitFor()
  await neo.getByLabel('Enabled', { exact: true }).check()
  await button('Save', neo).click()
  await summary(neo).getByText('Auto', { exact: true }).waitFor()
  assert.equal(configs[1].enabled, true)
  assert.deepEqual(configs[1].hook_events, ['archive.imported'])
  assert.deepEqual(configs[1].grants, { 'archive.read': ['meta'] })
  assert.ok(await autoRun(neo).isChecked())
  await resetGrants.check()
  await button('Save', neo).click()
  await resetGrants.waitFor({ state: 'detached' })
  assert.deepEqual(configs[1].grants, builtins[1].manifest.capabilities)
  await summary(date).click()
  await date.getByLabel('Namespace').selectOption('timestamp')
  await date.getByLabel('Overwrite').check()
  await autoRun(date).check()
  assert.ok(await date.getByLabel('Enabled').isChecked())
  await button('Save', date).click()
  await summary(date).getByText('Enabled').waitFor()
  assert.deepEqual(configs[2].grants, builtins[2].manifest.capabilities)
  assert.deepEqual(configs[2].config, { namespace: 'timestamp', overwrite: true })
  assert.equal(configs[2].library_id, null)
  assert.equal(await date.locator('.plugin-subpanel[open]').count(), 0)
  await summary(date).click()
  await summary(date).getByText('Auto', { exact: true }).waitFor()
  assert.deepEqual(configs[2].hook_events, ['archive.imported'])
  await summary(date).click()
  await advanced(date).click()
  assert.equal(await button('Library override', date).count(), 0)
  assert.equal(await date.getByLabel('Scope').count(), 0)
  assert.equal(await date.getByLabel('Name', { exact: true }).count(), 0)
  await date.getByText('Declared access: RW (Read & Write)').waitFor()
  assert.equal(await date.locator('.plugin-capabilities input').count(), 0)
  await date.getByLabel('Raw JSON').check()
  const json = date.getByLabel('Configuration JSON')
  await json.fill('{')
  await advanced(date).click()
  await button('Save', date).click()
  await json.waitFor()
  assert.equal(await json.getAttribute('aria-invalid'), 'true')
  assert.ok(await json.evaluate((el) => el === document.activeElement))
  assert.equal(configs[2].row_version, 1)
  await json.fill('{"namespace":"date_added","overwrite":false,"custom":0}')
  await date.getByLabel('Raw JSON').uncheck()
  await date.getByLabel('Overwrite').check()
  await button('Save', date).click()
  await date
    .getByRole('status')
    .filter({ hasText: /^Saved$/ })
    .waitFor()
  assert.equal(configs.length, 3)
  assert.equal(configs[2].row_version, 2)
  assert.deepEqual(configs[2].config, { namespace: 'date_added', overwrite: true, custom: 0 })
  assert.equal(await date.getByLabel('Namespace').inputValue(), 'date_added')
  await checkPluginLayout(page)
})

test('NeoEHentai explains empty searches without opening logs and retries in place', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[1])
  const trace = (stage, event, fields) => ({
    level: 'info',
    message: 'NeoEHentai lookup',
    fields: { stage, event, ...fields },
  })
  await page.route('**/media/v1/**', (r) => r.fulfill({ status: 204 }))
  const logs = [trace('source', 'miss')]
  for (const languageFiltered of [true, false]) {
    if (!languageFiltered) logs.push(trace('title', 'fallback', { reason: 'without_language' }))
    for (const variant of [1, 2]) {
      const fields = {
        variant,
        host: 'exhentai.org',
        expunged: false,
        artistFiltered: false,
        languageFiltered,
      }
      if (variant === 2)
        logs.push(trace('title', 'fallback', { ...fields, reason: 'alternate_query' }))
      logs.push(
        trace('title', 'start', fields),
        trace('title', 'miss', { ...fields, candidates: 0, reason: 'empty' }),
      )
    }
  }
  logs.push(trace('lookup', 'no_match'))
  let attempts = 0
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      url = new URL(req.url())
    const json = (json) => r.fulfill({ json })
    switch (url.pathname.slice(7)) {
      case '/auth/me':
        return json({ id: 'u', role: 'manager', name: 'Manager' })
      case '/auth/csrf':
        return json({ csrf_token: 'token' })
      case '/me/preferences':
        return json(emptyPrefs)
      case '/archives/atlas':
        return json({
          id: 'atlas',
          library_id: 'lib',
          title: 'Atlas',
          labels: [],
          pages: [],
          page_count: 1,
          active_revision_id: 'r',
          can_manage: true,
          format: 'zip',
          read_status: 'unread',
        })
      case '/plugins/configs':
        return json({
          items: [
            {
              id: 'config',
              enabled: true,
              name: 'NeoEHentai',
              input_schema: { properties: { url: { type: 'string', title: 'Gallery URL' } } },
            },
          ],
        })
      case '/plugins/runs':
        if (req.method() === 'GET') {
          assert.equal(url.searchParams.get('job_id'), 'failed-job')
          return json({
            items: [
              {
                job_id: 'failed-job',
                logs: [
                  {
                    ...trace('title', 'error', {
                      code: 'invalid_search_results',
                      reason: 'parse_exception',
                      httpStatus: 200,
                    }),
                    level: 'error',
                    message: 'NeoEHentai lookup failed',
                  },
                ],
              },
            ],
          })
        }
        assert.equal(req.postDataJSON().dry_run, false)
        if (++attempts === 1)
          return json({ id: 'empty', status: 'succeeded', changed: false, logs })
        assert.equal(req.postDataJSON().input.url, '123/abc')
        return r.fulfill({
          status: 502,
          headers: { 'X-Nitold-Job-ID': 'failed-job' },
          json: { code: 'parse_error' },
        })
      default:
        return json({ items: [] })
    }
  })
  await page.goto(origin + '/archives/atlas')
  await page.getByRole('button', { name: zhCN['plugin.run'], exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('button', { name: zhCN['common.run'], exact: true }).click()
  await dialog.getByText('按标题搜了 4 次').waitFor()
  await dialog.getByText(zhCN['plugin.languageRemoved']).waitFor()
  await dialog.getByText(zhCN['plugin.coverNotTried']).waitFor()
  const readable = dialog.locator('.plugin-logs ol')
  assert.equal(await readable.getByRole('listitem').count(), logs.length - 4)
  assert.match(await readable.innerText(), /ExHentai · 已限定语言 · 排除已删除画廊 · 候选 0 个/)
  assert.match(await readable.innerText(), /精简关键词后再试/)
  const raw = dialog.getByText('event=no_match', { exact: true })
  assert.equal(await raw.isVisible(), false)
  await dialog.getByText(`技术日志（${logs.length} 条）`).click()
  await raw.waitFor()
  await page.setViewportSize(layoutViewports[0])
  await checkPluginLayout(page)
  await dialog.getByLabel('Gallery URL').fill('123/abc')
  await dialog.getByRole('button', { name: zhCN['common.retry'] }).click()
  await dialog.getByText(zhCN['failure.parser']).waitFor()
  await dialog.getByText(zhCN['step.title'], { exact: true }).waitFor()
  assert.doesNotMatch(await dialog.innerText(), /parse_exception/)
  assert.equal(await dialog.getByText(zhCN['plugin.noMatch']).count(), 0)
})

test('admin configures a plugin, rotates a write-only secret and applies a legacy preview', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[0], 'en')
  const example = (name) =>
    readFileSync(new URL('../../sdk/plugin/examples/title-tagger/' + name, import.meta.url), 'utf8')
  const manifest = JSON.parse(example('plugin.json')),
    source = example('index.js')
  manifest.secretsSchema = {}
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
  const emptyRun = {
    ...run,
    id: 'empty-run',
    apply_status: 'none',
    patch_diff: { before: {}, patch: {} },
    logs: [{ level: 'warn', message: 'broker transport failed' }],
  }
  const runs = []
  let packages = [],
    configs = [],
    secrets = [],
    role = 'admin',
    syncs = 0
  const password = 'fixture-not-for-display'
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="2" height="3"/>',
    }),
  )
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
          login_config_id: null,
          config: {},
          enabled: true,
          grants: manifest.capabilities,
          hook_events: [],
        })
        configs = [{ ...data, id: 'config', name: manifest.name, library_id: null, row_version: 1 }]
        return json(configs[0], 201)
      }
      case 'PATCH /admin/plugin-configs/config': {
        const body = req.postDataJSON()
        assert.equal(body.row_version, configs[0].row_version)
        assert.equal(body.enabled, false)
        assert.ok(!('name' in body))
        assert.deepEqual(body.grants, configs[0].grants)
        assert.deepEqual(body.config, {})
        assert.ok(!('library_id' in body || 'plugin_id' in body))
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
      case 'GET /archives/atlas':
        return json({
          id: 'atlas',
          library_id: 'lib',
          title: 'Old title',
          labels: [],
          pages: [],
          page_count: 1,
          active_revision_id: 'r',
          can_manage: true,
          format: 'zip',
          read_status: 'unread',
        })
      case 'GET /plugins/configs':
        return json({ items: configs })
      case 'POST /plugins/runs':
        assert.deepEqual(req.postDataJSON(), {
          config_id: 'config',
          archive_id: 'atlas',
          dry_run: false,
        })
        runs.unshift(emptyRun)
        return json(runs[0], 201)
      case 'GET /plugins/runs':
        return json({ items: runs })
      case 'POST /plugins/runs/run/apply':
        run.apply_status = 'applied'
        return json(run)
      default:
        return json({ items: [] })
    }
  })
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const dialog = page.getByRole('dialog')
  await page.goto(origin + '/settings?tab=plugins')
  await page.locator('.plugin-runtime summary').click()
  await page.getByText('Local', { exact: true }).waitFor()
  await button('Install plugin').click()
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
  const row = page.locator('.plugin-row'),
    summary = row.locator('.plugin-row-summary')
  await summary.getByText('Title Tagger', { exact: true }).click()
  const advanced = row
    .locator('.plugin-subpanel > summary > span')
    .filter({ hasText: /^Advanced$/ })
  assert.equal(await row.locator('.plugin-subpanel[open]').count(), 0)
  assert.equal(
    await row.locator('.plugin-capabilities input, input[name="http.domains"]').count(),
    0,
  )
  await row.getByLabel('Enabled').check()
  await checkPluginLayout(page)
  await button('Save', row).click()
  await summary.getByText('Enabled').waitFor()
  await advanced.click()
  await button('Re-sync', row).click()
  await dialog.getByText(/Title Tagger/).waitFor()
  assert.equal(syncs, 0)
  await button('Confirm', dialog).click()
  await row.locator('button:enabled').and(button('Re-sync', row)).waitFor()
  assert.equal(syncs, 1)
  const credentials = row.getByRole('region', { name: 'Secrets' })
  await credentials.getByLabel('Secret name').fill('token')
  await button('Add secret', credentials).click()
  const input = credentials.getByLabel('token')
  assert.equal(await input.getAttribute('type'), 'password')
  for (const [label, version] of [
    ['Save secret', 1],
    ['Rotate', 2],
  ]) {
    await input.fill(password)
    await button(label, credentials).click()
    await credentials.getByText(`Saved · v${version}`).waitFor()
    assert.equal(await input.inputValue(), '')
    assert.ok(!(await page.content()).includes(password))
  }
  await checkPluginLayout(page)
  const settingsUrl = page.url()
  await page.goto(origin + '/archives/atlas')
  await button('Run plugin').click()
  await button('Run', dialog).click()
  await dialog.getByText('No changes', { exact: true }).waitFor()
  await button('Retry', dialog).waitFor()
  const logs = dialog.locator('.plugin-logs')
  await logs.getByText('Run logs', { exact: true }).waitFor()
  await logs.getByText('WARN', { exact: true }).waitFor()
  await logs.getByText('broker transport failed', { exact: true }).waitFor()
  await button('Close', dialog).click()
  runs.push(run) // Legacy preview from before direct execution.
  await page.goto(settingsUrl)
  await page.getByText('+ topic:sky').waitFor()
  await page.getByText('− topic:old').waitFor()
  await page.getByText(longUrl).waitFor()
  const cards = page.locator('.plugin-runs-details article')
  const emptyCard = cards.filter({ hasText: 'No changes' })
  await emptyCard.locator('.plugin-logs').getByText('broker transport failed').waitFor()
  await checkPluginLayout(page)
  await button('Apply changes', cards.filter({ hasText: '+ topic:sky' })).click()
  await page.getByText('Applied', { exact: true }).waitFor()
  await summary.click()
  await row.getByLabel('Enabled').uncheck()
  await advanced.click()
  assert.equal(await row.getByLabel('Name', { exact: true }).count(), 0)
  await button('Save', row).click()
  await summary.getByText('Disabled').waitFor()
  await advanced.click()
  await button('Revoke', credentials).and(page.locator('.danger')).click()
  await dialog.getByText(/token/).waitFor()
  assert.equal(secrets[0].revoked_at, null)
  await button('Confirm', dialog).click()
  await credentials.getByText(/Revoked /).waitFor()
  await button('Delete configuration', row).and(page.locator('.danger')).click()
  assert.equal(configs.length, 1)
  await button('Delete', dialog).and(page.locator('.dialog-actions .danger')).click()
  await summary.getByText('Not configured').waitFor()
  runtime.enabled = false
  runtime.mode = 'sidecar'
  await page.reload()
  await page.getByText('PLUGINS_ENABLED=true', { exact: true }).waitFor()
  await page.getByText('Sidecar', { exact: true }).waitFor()
  await checkPluginLayout(page)
  role = 'manager'
  await page.reload()
  await page.getByRole('heading', { name: 'Settings', level: 1 }).waitFor()
  assert.equal(await button('Plugins').count(), 0)
  assert.equal(
    await page.locator('.settings-nav option[value="plugins"], .plugin-console').count(),
    0,
  )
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
  const picker = page.locator('.settings-nav select'),
    reload = page.getByRole('button', { name: 'Reload certificate' })
  await page.goto(origin + '/admin')
  await picker.selectOption({ label: 'System & TLS' })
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
  assert.equal(await picker.inputValue(), 'system')
  await page.getByText('Disabled (HTTP)').waitFor()
  await page.getByText(/TLS_CERT_FILE.*TLS_KEY_FILE.*COOKIE_SECURE=true/).waitFor()
  assert.equal(await reload.count(), 0)
  await checkResponsiveLayout(page)
  role = 'manager'
  await page.reload()
  await page.getByRole('heading', { name: 'Settings', level: 1 }).waitFor()
  assert.equal(await picker.locator('option[value="system"]').count(), 0)
  assert.equal(await picker.inputValue(), 'libraries')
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
  await openSettings(page)
  const second = await context.newPage()
  await second.goto(origin + '/admin')
  const write = async (tab) => {
    const done = tab.waitForResponse((r) => r.url().endsWith('/libraries/lib/scan') && r.ok())
    await tab.getByRole('button', { name: zhCN['libraries.scanNow'] }).click()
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
  const { origin, page } = await setup(t, layoutViewports[0], 'zh-CN', [], {
    hasTouch: true,
    isMobile: true,
  })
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
    is_untagged: true,
    labels: [],
    current_page: 2,
    furthest_page: 2,
    read_status: 'in_progress',
    pages: Array.from({ length: 10 }, (_, i) => ({ page_no: i + 1, width: 100, height: 200 })),
  }
  const scanGate = Promise.withResolvers(),
    detailGate = Promise.withResolvers()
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
        if (calls.filter((call) => call === key).length === 1) {
          await detailGate.promise
          return route.fulfill({ status: 503, json: { code: 'unavailable' } })
        }
        json = a
        break
      case 'PATCH /archives/a': {
        const patch = req.postDataJSON()
        writes.push(patch)
        if (patch.title) a.title = patch.title
        if (patch.description !== undefined) a.description = patch.description
        if (patch.add_labels) a.labels = [tagged]
        if (patch.remove_labels) a.labels = []
        a.is_untagged = !a.labels.length
        json = a
        break
      }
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
        await scanGate.promise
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
  await page.route('**/reader-settings', archiveSettingsFixture())
  await page.goto(origin)
  await page.getByText('新书', { exact: true }).waitFor()
  const search = page.locator('.search-entry')
  assert.ok(await page.evaluate(() => matchMedia('(pointer: coarse)').matches))
  const searchHeight = await assertBordered(search.locator('> .icon-btn'))
  assert.equal(await assertBordered(search.locator('input')), searchHeight)
  assert.equal((await controlSize(search.locator('> .primary'))).height, parseFloat(searchHeight))
  const card = page.getByRole('article')
  const edit = card.locator('.card-tools').getByRole('link', { name: '编辑', exact: true })
  const editor = page.getByRole('region', { name: zhCN['drawer.edit'] })
  const activeEdit = page.getByRole('button', { name: zhCN['overview.edit'], pressed: true })
  assert.ok(!calls.includes('GET /archives/a'))
  await edit.click()
  await page.waitForURL(origin + '/archives/a?tab=edit')
  await page.locator('.overview-shell').getByText(zhCN['common.loading']).waitFor()
  detailGate.resolve()
  await page.getByRole('alert').getByRole('button', { name: '重试' }).click()
  await activeEdit.waitFor()
  assert.equal(await page.getByRole('dialog').count(), 0)
  assert.equal(await page.evaluate(() => history.state.usr.queue.items[0].id), 'a')
  await page.reload()
  await activeEdit.waitFor()
  await editor.getByLabel('标题').fill('未保存')
  await editor.getByLabel('简介').fill('草稿')
  await page.goBack()
  await page.getByRole('link', { name: '阅读《星图》' }).click()
  await page.getByAltText('第 2 页', { exact: true }).waitFor()
  await page.waitForLoadState('networkidle')
  const canvas = page.locator('.canvas')
  const frame = await canvas.boundingBox()
  await assertFitHeight(page, 1)
  await page.mouse.click(frame.x + frame.width / 2, frame.y + frame.height / 2)
  await assertBars(page, true)
  assert.deepEqual(await canvas.boundingBox(), frame)
  assert.deepEqual([...pages].sort(), [1, 2, 3, 4, 5, 6])
  assert.deepEqual(writes, [])
  const progressSaved = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await page.keyboard.press('ArrowLeft')
  await page.getByAltText('第 3 页', { exact: true }).waitFor()
  await progressSaved
  assert.equal(await page.locator('.sync').innerText(), '')
  assert.deepEqual(writes[0], { revision_id: 'r', row_version: 7, current_page: 3 })
  await page.keyboard.press('i')
  const drawer = page.locator('aside.drawer')
  await drawer.getByRole('group', { name: '标签', exact: true }).waitFor()
  assert.equal(await drawer.locator('.locale-switcher, .locale-control').count(), 0)
  await page.getByRole('dialog').getByRole('button', { name: '加入分类' }).click()
  await page.getByRole('heading', { name: '加入分类' }).waitFor()
  await page.getByRole('checkbox', { name: 'Shelf', checked: true }).click()
  await page.getByRole('checkbox', { name: 'Shelf', checked: false }).waitFor()
  assert.equal(inShelf, false)
  await page.keyboard.press('Escape')
  await page.getByLabel('添加标签').fill('artist:alice')
  await page.getByRole('button', { name: '添加', exact: true }).click()
  await page.getByText('artist:alice', { exact: false }).first().waitFor()
  assert.equal(await page.getByText(':untag', { exact: true }).count(), 0)
  await page.keyboard.press('Escape')
  await page
    .getByRole('dialog', { name: zhCN['drawer.confirmDiscard'] })
    .getByRole('button', { name: zhCN['common.cancel'] })
    .click()
  await drawer.getByRole('button', { name: zhCN['drawer.save'] }).click()
  await drawer.getByText(zhCN['console.saved']).waitFor()
  assert.deepEqual(writes.at(-1), { add_labels: ['artist:alice'] })
  await page.keyboard.press('Escape')
  await page.getByRole('link', { name: zhCN['reader.library'], exact: true }).click()
  const cardTag = card.locator('.card-labels [title="artist:alice"]')
  await cardTag.waitFor()
  await edit.click()
  await activeEdit.waitFor()
  assert.equal(await editor.getByLabel('标题').inputValue(), '星图')
  assert.equal(await editor.getByLabel('简介').inputValue(), '')
  await editor.getByLabel('标题').fill('新星图')
  await editor.getByLabel('简介').fill('星图简介')
  assert.ok(await editor.evaluate((el) => el.scrollWidth <= el.clientWidth))
  await checkResponsiveLayout(page)
  const tag = editor.getByRole('link', { name: 'artist:alice' })
  await editor.getByRole('button', { name: '移除 artist:alice' }).click()
  await tag.waitFor({ state: 'detached' })
  const writeCount = writes.length
  await editor.getByLabel('添加标签').fill('artist:alice')
  await editor.getByRole('button', { name: '添加', exact: true }).click()
  await tag.waitFor()
  assert.equal(writes.length, writeCount, 'restoring a removed tag cancels the draft removal')
  assert.equal(await editor.getByLabel('标题').inputValue(), '新星图')
  assert.equal(await editor.getByLabel('简介').inputValue(), '星图简介')
  await editor.getByRole('button', { name: '保存修改' }).click()
  await page.getByRole('heading', { name: '新星图' }).waitFor()
  assert.deepEqual(writes.at(-1), { title: '新星图', description: '星图简介' })
  await page.goBack()
  await card.locator('.book-title').filter({ hasText: '新星图' }).waitFor()
  await cardTag.waitFor()
  await edit.click()
  assert.equal(await editor.getByLabel('标题').inputValue(), '新星图')
  assert.equal(await editor.getByLabel('简介').inputValue(), '星图简介')
  await tag.click()
  await editor.waitFor({ state: 'detached' })
  await page.waitForURL((url) => url.searchParams.get('q') === 'artist:alice')
  assert.equal(new URL(page.url()).searchParams.get('library_id'), 'lib')
  await openSettings(page)
  const syncScan = page.getByRole('button', { name: zhCN['libraries.scanNow'] })
  await syncScan.click()
  assert.ok(await page.getByRole('button', { name: zhCN['libraries.startScan'] }).isDisabled())
  assert.ok(await syncScan.isDisabled())
  await page.getByText(zhCN['libraries.scanning'], { exact: true }).waitFor()
  scanGate.resolve()
  await page.getByText('扫描摘要').waitFor()
  await checkResponsiveLayout(page)
  await page.getByRole('link', { name: zhCN['libraries.organize'] }).click()
  await page.waitForURL((url) => url.searchParams.get('untaggedonly') === '1')
  assert.equal(new URL(page.url()).searchParams.has('q'), false)
  assert.equal(await page.locator('#search').inputValue(), '')
  assert.ok(await page.getByRole('checkbox', { name: zhCN['gallery.untaggedOnly'] }).isChecked())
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
        case '/admin/label-gates/gate':
          gates = []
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
          json = { id: 'invite', token: 'generated+token&' }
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
  await openSettings(page)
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
  assert.equal(await page.getByLabel('邀请码（仅本次显示）').inputValue(), 'generated+token&')
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin })
  for (const [key, value] of [
    ['people.copyLink', origin + '/register?token=generated%2Btoken%26'],
    ['people.copy', 'generated+token&'],
  ]) {
    await page.getByRole('button', { name: zhCN[key], exact: true }).click()
    await page.waitForFunction(
      async (value) => (await navigator.clipboard.readText()) === value,
      value,
    )
  }
  const confirm = async (trigger) => {
    const before = written.length
    await trigger.click()
    const dialog = page.getByRole('dialog')
    await dialog.waitFor()
    assert.equal(written.length, before)
    await dialog.getByRole('button', { name: zhCN['common.confirm'], exact: true }).click()
  }
  await page.getByRole('button', { name: '标签访问控制' }).click()
  const gateForm = page.locator('form').filter({ hasText: zhCN['policies.addGate'] })
  const targetFilter = gateForm.getByLabel(zhCN['policies.filter'])
  await targetFilter.fill('absent')
  assert.equal(await gateForm.locator('optgroup option').count(), 0)
  await targetFilter.fill('UNTAG')
  assert.equal(await gateForm.locator('optgroup option').count(), 1)
  await gateForm.locator('[name=target]').selectOption('l:6')
  await gateForm.getByRole('button', { name: zhCN['policies.addGate'] }).click()
  await page.getByRole('dialog').getByRole('button', { name: zhCN['common.cancel'] }).click()
  assert.ok(!written.some(([, p]) => p === '/admin/label-gates'))
  await confirm(page.getByRole('button', { name: '全局限制 :untag' }))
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
  await confirm(page.getByRole('button', { name: '删除规则' }))
  await page.getByText('尚无访问规则。').waitFor()
  await confirm(page.getByRole('button', { name: zhCN['policies.deleteGate'] }))
  await page.getByText(zhCN['policies.noGates']).waitFor()
  assert.deepEqual(written.slice(-4), [
    ['POST', '/admin/label-gates', { label_id: 6 }],
    [
      'POST',
      '/admin/label-rules',
      { group_id: 'g', library_id: 'lib', namespace_id: 4, effect: 'allow' },
    ],
    ['DELETE', '/admin/label-rules/rule', null],
    ['DELETE', '/admin/label-gates/gate', null],
  ])
  assert.deepEqual(errors, [])
})

test('paged reader scrubs once, offers progress conflict choices and respects keyboard, wheel and touch', async (t) => {
  const { origin, page } = await setup(t, { width: 1000, height: 800 }, 'en')
  const book = {
    id: 'a',
    title: 'Atlas',
    description: 'Sky',
    format: 'zip',
    labels: [],
    can_manage: true,
    page_count: 20,
    active_revision_id: 'r',
    pages: [],
  }
  const writes = []
  let cloud = 1,
    version = 1,
    conflict = false
  await page.route('**/api/v1/**', (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice(7)
    if (path === '/auth/me') return route.fulfill({ json: { id: 'u', role: 'manager' } })
    if (path === '/auth/csrf') return route.fulfill({ json: { csrf_token: 'token' } })
    if (path === '/me/preferences') return route.fulfill({ json: emptyPrefs })
    if (path === '/archives/a') return route.fulfill({ json: book })
    if (path.endsWith('/read-status'))
      return route.fulfill({ json: { read_status: req.postDataJSON().read_status } })
    if (path.endsWith('/progress')) {
      const body = req.postDataJSON()
      writes.push(body)
      if (conflict) {
        conflict = false
        cloud = 4
        version++
        return route.fulfill({ status: 409, json: { code: 'conflict' } })
      }
      assert.equal(body.row_version, version)
      cloud = body.current_page
      version++
    }
    if (path.endsWith('/open') || path.endsWith('/progress'))
      return route.fulfill({
        json: {
          revision_id: 'r',
          current_page: cloud,
          read_status: 'in_progress',
          row_version: version,
        },
      })
    return route.fulfill({ status: 404, json: {} })
  })
  await page.route('**/reader-settings', archiveSettingsFixture())
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="1600" height="1000"/>',
    }),
  )
  await page.goto(origin + '/read/a')
  const range = page.getByRole('slider'),
    readout = page.locator('.page-readout')
  await range.waitFor()
  await assertFitHeight(page, 1)
  await page.mouse.click(970, 400) // disabled RTL previous edge
  assert.equal(await range.inputValue(), '1')
  await page.mouse.click(500, 400)
  await assertBars(page, true)
  await page.keyboard.press('Shift+f')
  await page.locator('.reader[data-display-mode="web-fullscreen"]').waitFor()
  await assertBars(page, false)
  const canvas = page.locator('.canvas')
  const fullscreen = { x: 0, y: 0, ...page.viewportSize() }
  assert.deepEqual(await canvas.boundingBox(), fullscreen)
  for (const edge of [55, fullscreen.height - 55]) {
    await page.mouse.move(500, edge)
    await assertBars(page, true)
    assert.deepEqual(await canvas.boundingBox(), fullscreen)
    // Measure the 200 ms grace period separately from the CSS slide transition.
    const start = performance.now()
    await page.mouse.move(500, 400)
    await page.locator('.reader[data-bars-visible="false"]').waitFor({ timeout: 1000 })
    assert.ok(performance.now() - start >= 190, 'bars hid before the hover grace period')
    await assertBars(page, false)
  }
  await page.keyboard.press('Tab')
  await assertBars(page, true)
  await page.waitForFunction(() => document.activeElement.closest('.reader-head, .reader-foot'))
  // A mouse click or drag must not leave a permanent focus lock on the bars.
  for (const mode of ['web', 'native']) {
    if (mode === 'native') {
      await page.keyboard.press('f')
      await page.locator('.reader[data-display-mode="native-fullscreen"]').waitFor()
      assert.ok(await page.evaluate(() => document.fullscreenElement?.matches('.reader')))
    }
    await page.mouse.move(500, 2)
    await assertBars(page, true)
    await settingsButton(page).click()
    await page.mouse.move(300, 400)
    await page.waitForTimeout(420)
    await assertBars(page, true)
    await settingsButton(page).click()
    await page.mouse.move(500, 400)
    await assertBars(page, false)
    await page.mouse.move(500, fullscreen.height - 2)
    await assertBars(page, true)
    const track = await range.boundingBox()
    const x = track.x + track.width - 5
    await page.mouse.move(x, track.y + track.height / 2)
    await page.mouse.down()
    await page.mouse.move(x, 400)
    await page.waitForTimeout(420)
    await assertBars(page, true)
    await page.mouse.up()
    await assertBars(page, false)
    await page.mouse.move(500, fullscreen.height - 2)
    await assertBars(page, true)
    await readout.click()
    await page.getByRole('spinbutton').waitFor()
    await page.mouse.click(500, 400)
    await assertBars(page, false)
  }
  await page.keyboard.press('Shift+f')
  await page.locator('.reader[data-display-mode="web-fullscreen"]').waitFor()
  assert.equal(await page.evaluate(() => document.fullscreenElement), null)
  await page.keyboard.press('Escape')
  await assertBars(page, true)
  await assertFitHeight(page, 1)
  await page.keyboard.press('Escape')
  assert.equal(new URL(page.url()).pathname, '/read/a')
  await range.hover() // wait for the footer transition to finish
  const track = await range.boundingBox(),
    y = track.y + track.height / 2
  await page.mouse.move(track.x + track.width - 5, y)
  await page.mouse.down()
  await page.mouse.move(track.x + track.width * 0.2, y, { steps: 10 })
  const preview = Number(await range.inputValue())
  assert.ok(preview > 10, `preview ${preview} on track ${JSON.stringify(track)}`)
  assert.match(await readout.innerText(), new RegExp('^' + preview))
  await page.getByAltText('Page 1', { exact: true }).waitFor()
  assert.deepEqual(writes, [])
  conflict = true
  await page.mouse.up()
  await page.getByAltText(`Page ${preview}`).waitFor()
  const stay = page.getByRole('button', { name: 'Stay here' }),
    jump = page.getByRole('button', { name: 'Jump to page 4', exact: true })
  await jump.waitFor()
  assert.deepEqual(
    writes.map((p) => p.current_page),
    [preview],
  )
  assert.equal(await range.inputValue(), String(preview))
  const stayed = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await stay.click()
  await stayed
  assert.equal(cloud, preview)
  await readout.click()
  const number = page.getByRole('spinbutton', { name: 'Jump to page' })
  assert.equal(await page.locator('.reader-nav form').getAttribute('dir'), 'ltr')
  await number.press('Home')
  assert.equal(await range.inputValue(), String(preview))
  await number.fill('9')
  await number.press('Escape')
  assert.equal(await range.inputValue(), String(preview))
  await readout.click()
  conflict = true
  await number.fill('8')
  await number.press('Enter')
  await jump.waitFor()
  assert.equal(await range.inputValue(), '8')
  await jump.click()
  assert.equal(await range.inputValue(), '4')
  await page.keyboard.press('Shift+Space')
  assert.equal(await range.inputValue(), '3')
  await page.mouse.move(500, 400)
  await page.mouse.wheel(0, 90)
  await page.mouse.wheel(0, 90)
  await page.getByAltText('Page 4', { exact: true }).waitFor()
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: true })
  const swipe = async (dx, dy) => {
    await cdp.send('Input.dispatchTouchEvent', {
      type: 'touchStart',
      touchPoints: [{ x: 500, y: 400 }],
    })
    await cdp.send('Input.dispatchTouchEvent', {
      type: 'touchMove',
      touchPoints: [{ x: 500 + dx, y: 400 + dy }],
    })
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  }
  await page.keyboard.press('Shift+f')
  await assertBars(page, false)
  await cdp.send('Input.dispatchTouchEvent', {
    type: 'touchStart',
    touchPoints: [{ x: 500, y: 8 }],
  })
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  await assertBars(page, true)
  await page.getByRole('button', { name: 'Exit window view' }).click()
  await assertFitHeight(page, 1)
  await swipe(100, 5)
  await page.getByAltText('Page 5', { exact: true }).waitFor()
  await swipe(25, 0)
  await swipe(60, 90)
  assert.equal(await range.inputValue(), '5')
  await settingsButton(page).click()
  await page.getByRole('button', { name: 'Mark read' }).click()
  await page.getByRole('button', { name: 'Mark unread' }).waitFor()
  await page.getByLabel('Reading mode').selectOption('double')
  await page.getByLabel('Page scaling').selectOption('original')
  await page.keyboard.press('Escape')
  const rightAligned = () =>
    page.waitForFunction(() => {
      const el = document.querySelector('.stage')
      return (
        [...el.querySelectorAll('img')].every((img) => img.naturalWidth) &&
        el.scrollLeft > 0 &&
        el.scrollLeft === el.scrollWidth - el.clientWidth
      )
    })
  await rightAligned()
  // Wait for Chromium's inertial pan to finish before jumping to a new spread.
  await page.locator('.stage').evaluate((el) => {
    const start = el.scrollLeft
    el.addEventListener('scrollend', () => (window.panDone = el.scrollLeft < start))
  })
  await swipe(120, 0)
  await page.waitForFunction(() => window.panDone)
  assert.equal(await range.inputValue(), '5', 'pan must not advance a wide spread')
  await range.fill('8')
  await page.getByAltText('Page 8', { exact: true }).waitFor()
  await rightAligned()
  const native = page.getByRole('button', { name: 'Enter system fullscreen', exact: true })
  await native.click()
  await page.locator('.reader[data-display-mode="native-fullscreen"]').waitFor()
  await page.mouse.move(500, 10)
  await page.getByRole('button', { name: 'Exit system fullscreen', exact: true }).click()
  await native.waitFor()
  await page.getByRole('button', { name: 'Work details' }).click()
  const drawer = page.locator('aside.drawer')
  await drawer.waitFor()
  assert.ok(await drawer.evaluate((el) => el === document.activeElement))
  await page.keyboard.press('Escape')
  await drawer.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  const title = drawer.getByLabel('Title', { exact: true })
  await title.fill('Local title')
  for (const close of [
    () => page.keyboard.press('Escape'),
    () => clickDrawerBackdrop(page),
    () => page.keyboard.press('i'),
    () => page.getByRole('button', { name: 'Work details' }).click(),
  ]) {
    await close()
    const prompt = page.getByRole('dialog', { name: 'Discard unsaved metadata changes?' })
    await prompt.getByRole('button', { name: 'Keep draft and close' }).click()
    await drawer.waitFor({ state: 'detached' })
    await page.getByRole('button', { name: 'Work details' }).click()
    assert.equal(await title.inputValue(), 'Local title')
  }
  await page.keyboard.press('i')
  await page.keyboard.press('Escape') // cancel the confirmation, not the drawer
  assert.equal(await title.inputValue(), 'Local title')
  await page.getByRole('button', { name: 'Overview (O)' }).click()
  await page
    .getByRole('button', { name: 'Discard draft' })
    .and(page.locator('.dialog-actions .danger'))
    .click()
  await page
    .getByRole('dialog', { name: 'Overview' })
    .getByRole('button', { name: 'Close' })
    .click()
  await drawer.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Work details' }).click()
  assert.equal(await title.inputValue(), book.title)
})

test('local progress stays in this browser; double spreads swap together from the decoded cache', async (t) => {
  const { origin, page } = await setup(t, layoutViewports[1], 'en')
  const a = {
    id: 'a',
    library_id: 'lib',
    title: 'Atlas',
    active_revision_id: 'r',
    page_count: 10,
    format: 'zip',
    pages: Array.from({ length: 10 }, (_, i) => ({ page_no: i + 1, width: 10, height: 20 })),
    labels: [],
    current_page: 8,
    read_status: 'read',
    created_at: '2024-01-01',
  }
  const cloud = []
  await page.route('**/api/v1/**', (r) => {
    const req = r.request(),
      path = new URL(req.url()).pathname.slice(7)
    let json = { items: [], total: 0 }
    if (path === '/auth/me') json = { id: 'u', role: 'user' }
    if (path === '/auth/csrf') json = { csrf_token: 'token' }
    if (path === '/me/preferences')
      json = { ...emptyPrefs, reader_settings: { mode: 'double', cover_offset: false } }
    if (path === '/archives') json = { items: [a], total: 1 }
    if (path === '/archives/a') json = a
    if (/\/archives\/a\/(open|progress|read-status)$/.test(path)) {
      cloud.push(`${req.method()} ${path}`)
      json = { revision_id: 'r', current_page: 8, read_status: 'read', row_version: 1 }
    }
    return r.fulfill({ json })
  })
  await page.route('**/reader-settings', archiveSettingsFixture())
  await page.route('**/media/v1/**', (r) =>
    r.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="20"/>',
    }),
  )
  // Hold one half of the next spread *after* the HTTP response is in cache.
  await page.addInitScript(() => {
    const decode = HTMLImageElement.prototype.decode
    window.decoded = []
    const gate = new Promise((resolve) => {
      window.releaseDecode = resolve
    })
    HTMLImageElement.prototype.decode = async function () {
      await decode.call(this)
      window.decoded.push(this)
      if (/\/pages\/4$/.test(new URL(this.src).pathname)) await gate
    }
  })
  const defaults = origin + '/settings?tab=reader',
    toggle = page.getByLabel('Keep reading progress in this browser only')
  await page.goto(defaults)
  await toggle.check()
  await page.goto(origin)
  const card = page.locator('article[data-id="a"]'),
    bar = card.locator('progress')
  await card.waitFor()
  assert.equal(await bar.count(), 0, 'local mode masks cloud position')
  await card.locator('.book-title').click()
  const hero = page.locator('.overview-hero')
  await hero.getByText('Unread', { exact: true }).waitFor()
  await hero.getByRole('link', { name: 'Read', exact: true }).click()
  const slider = page.getByRole('slider'),
    images = page.locator('.sheets img')
  assert.equal(await slider.inputValue(), '1')
  const stage = await page.locator('.stage').elementHandle()
  await page.waitForFunction(() =>
    [3, 4].every((n) =>
      window.decoded.some(
        (img) => new URL(img.src).pathname.endsWith('/pages/' + n) && img.fetchPriority === 'low',
      ),
    ),
  )
  await assertFitHeight(page, 2)
  await slider.fill('3')
  const spread = () => images.evaluateAll((imgs) => imgs.map((img) => img.alt))
  assert.deepEqual(await spread(), ['Page 1', 'Page 2'])
  // A newer request wins even if the older decode finishes afterwards.
  await slider.fill('5')
  await page.getByAltText('Page 5', { exact: true }).waitFor()
  await page.evaluate(() => window.releaseDecode())
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
  )
  assert.deepEqual(await spread(), ['Page 5', 'Page 6'])
  assert.ok(await stage.evaluate((el) => el === document.querySelector('.stage')))
  assert.ok(await images.evaluateAll((imgs) => imgs.every((img) => img.decoding === 'sync')))
  assert.ok(await page.evaluate(() => window.decoded.every((img) => img.hasAttribute('src'))))
  assert.equal(
    await page.evaluate(
      () => window.decoded.filter((img) => new URL(img.src).pathname.endsWith('/pages/5')).length,
    ),
    1,
  )
  const overview = page.getByRole('link', { name: 'Overview', exact: true })
  async function resumeFromOverview(status) {
    await overview.click()
    await hero.getByText(status, { exact: true }).waitFor()
    const resume = hero.getByRole('link', { name: 'Continue reading' })
    assert.equal((await resume.innerText()).trim(), 'Continue')
    await resume.click()
    assert.equal(await slider.inputValue(), '5', 'resume local page, not cloud page 8')
  }
  await resumeFromOverview('In progress')
  await settingsButton(page).click()
  assert.ok(await toggle.isChecked())
  await page.getByRole('button', { name: 'Mark read' }).click()
  await page.keyboard.press('Escape')
  await resumeFromOverview('Read')
  await settingsButton(page).click()
  await page.getByRole('button', { name: 'Mark unread' }).click()
  await page.getByRole('button', { name: 'Mark read' }).waitFor()
  await page.keyboard.press('Escape')
  await overview.click()
  await page.getByRole('link', { name: 'Back to library' }).click()
  await bar.waitFor()
  assert.equal(await bar.getAttribute('value'), '5')
  await page.reload()
  await card.locator('.cover').click()
  assert.equal(await slider.inputValue(), '5')
  await page.goto(defaults)
  const clear = page
    .getByRole('button', { name: 'Clear local progress (1)' })
    .and(page.locator('.danger'))
  const prompt = page.getByRole('dialog', { name: 'Clear local progress (1)' })
  await clear.click()
  await prompt.getByText(/records: 1/).waitFor()
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  assert.ok(await clear.isEnabled())
  await clear.click()
  await prompt.getByRole('button', { name: 'Confirm' }).click()
  assert.ok(await page.getByRole('button', { name: 'Clear local progress (0)' }).isDisabled())
  await page.goto(origin + '/read/a')
  assert.equal(await slider.inputValue(), '1')
  assert.deepEqual(cloud, [])
  await settingsButton(page).click()
  // Switching modes remounts the session (including the checkbox).
  await toggle.click()
  await page.waitForFunction(() => document.querySelector('input[type=range]')?.value === '8')
  assert.deepEqual(cloud, ['POST /archives/a/open'])
})

test('Reader isolates archive overrides; explicit defaults survive CAS contention and restore on another archive', async (t) => {
  const { origin, page } = await setup(t, { width: 1000, height: 800 })
  let prefs = { ...emptyPrefs }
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
            page_count: 8,
            pages: Array.from({ length: 8 }, (_, i) => ({
              page_no: i + 1,
              width: 100,
              height: 100,
            })),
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
  const archiveRoute = archiveSettingsFixture()
  async function open(tab, id) {
    await tab.route('**/api/v1/**', fixture)
    await tab.route('**/reader-settings', archiveRoute)
    await tab.route('**/media/v1/**', (r) =>
      r.fulfill({
        contentType: 'image/svg+xml',
        body: '<svg xmlns="http://www.w3.org/2000/svg"/>',
      }),
    )
    await tab.goto(`${origin}/read/${id}`)
    await tab.getByRole('heading', { name: id, exact: true }).waitFor()
    await settingsButton(tab).click()
  }
  await open(page, 'a')
  const preload = page.getByLabel(zhCN['reader.preload'])
  assert.equal(await preload.inputValue(), '4')
  assert.equal(await preload.getAttribute('type'), 'number')
  const preloadWrites = []
  page.on('request', (req) => {
    if (req.url().endsWith('/reader-settings') && req.method() === 'PUT')
      preloadWrites.push(req.postDataJSON().settings.preload_pages)
  })
  await preload.fill('25')
  await page.getByRole('alert').filter({ hasText: zhCN['reader.preload.invalid'] }).waitFor()
  await preload.fill('')
  await preload.blur()
  assert.equal(await preload.inputValue(), '4')
  assert.deepEqual(preloadWrites, [])
  const offSaved = page.waitForResponse(
    (r) => r.url().endsWith('/reader-settings') && r.request().method() === 'PUT' && r.ok(),
  )
  await preload.fill('0')
  await offSaved

  // Start a fresh document so requests from the original lookahead cannot mask the off setting.
  const requested = new Set()
  page.on('request', (req) => {
    const match = new URL(req.url()).pathname.match(/\/pages\/(\d+)$/)
    if (match) requested.add(Number(match[1]))
  })
  await page.reload({ waitUntil: 'networkidle' })
  await settingsButton(page).click()
  assert.equal(await preload.inputValue(), '0')
  assert.deepEqual(requested, new Set([1]))
  await Promise.all([
    page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/pages/6')),
    preload.fill('6'),
  ])
  await page.waitForLoadState('networkidle')
  assert.deepEqual(requested, new Set([1, 2, 3, 4, 5, 6, 7]))
  const mode = page.getByLabel(zhCN['reader.mode'])
  assert.equal(await mode.inputValue(), 'single')
  assert.ok(!calls.some((call) => call.startsWith('PUT')))
  for (const viewport of layoutViewports) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
    assert.ok(
      await page
        .locator('.reader-settings-panel')
        .evaluate((el) => el.scrollWidth <= el.clientWidth),
    )
    await settingsButton(page).click()
    await page.locator('.reader-settings-panel').waitFor({ state: 'detached' })
    await page.locator('.canvas').click()
    await assertBars(page, true)
    await assertFitHeight(page, 1)
    for (const bar of await page.locator('.reader-head, .reader-nav').all()) {
      assert.ok(await bar.evaluate((el) => el.scrollWidth <= el.clientWidth))
    }
    await settingsButton(page).click()
  }
  await mode.selectOption('double')
  await page.getByRole('button', { name: zhCN['reader.coverAlone'], pressed: true }).click()
  await page.getByRole('button', { name: zhCN['reader.rtl'] }).click()
  await page.getByLabel(zhCN['reader.fit']).selectOption('width')
  await page.getByLabel(zhCN['reader.preset']).selectOption('desktop')
  await mode.selectOption('webtoon')
  const isolated = await page.context().newPage()
  await open(isolated, 'b')
  assert.equal(await isolated.getByLabel(zhCN['reader.mode']).inputValue(), 'single')
  await isolated.goto(`${origin}/read/a`)
  await settingsButton(isolated).click()
  assert.equal(await isolated.getByLabel(zhCN['reader.mode']).inputValue(), 'webtoon')
  assert.equal(await isolated.getByLabel(zhCN['reader.preset']).inputValue(), 'desktop')
  await isolated.close()
  assert.ok(!calls.some((call) => call.startsWith('PUT')))
  const start = calls.length
  await page.getByRole('button', { name: zhCN['reader.saveDefaults'] }).click()
  await page.getByText(zhCN['reader.saved'], { exact: true }).waitFor()
  assert.deepEqual(calls.slice(start), ['GET 0', 'PUT 0', 'GET 1', 'PUT 1'])
  assert.deepEqual(prefs.reader_settings, {
    mode: 'webtoon',
    direction: 'ltr',
    fit: 'width',
    preset: 'desktop',
    cover_offset: false,
    preload_pages: 6,
  })
  assert.deepEqual(prefs.ui_settings, { locale: 'ja' })

  // A fresh browser context cannot restore from archive A's memory or localStorage.
  const browser = page.context().browser()
  await page.context().close()
  const next = await browser.newPage({ locale: 'zh-CN' })
  next.setDefaultTimeout(5000)
  const beforeOpen = calls.length
  await open(next, 'b')
  const restoredMode = next.getByLabel(ja['reader.mode'])
  assert.equal(await restoredMode.inputValue(), 'webtoon')
  assert.equal(await next.getByLabel(ja['reader.preload']).inputValue(), '6')
  assert.equal(await next.getByLabel(ja['reader.fit']).inputValue(), 'width')
  assert.equal(await next.getByLabel(ja['reader.preset']).inputValue(), 'desktop')
  assert.equal(await next.getByRole('button', { name: ja['reader.ltr'] }).count(), 0)
  const reads = calls.slice(beforeOpen)
  assert.ok(reads.length && reads.every((call) => call === `GET ${prefs.row_version}`))
  // The cover toggle is visible only in double mode.
  await restoredMode.selectOption('double')
  await next.getByRole('button', { name: ja['reader.coverAlone'], pressed: false }).waitFor()
  const cleared = next.waitForResponse(
    (r) =>
      r.url().endsWith('/reader-settings') &&
      r.request().method() === 'PUT' &&
      !Object.keys(r.request().postDataJSON().settings).length,
  )
  await next.getByRole('button', { name: ja['reader.resetDefaults'] }).click()
  assert.deepEqual((await (await cleared).json()).settings, {})
  assert.equal(await restoredMode.inputValue(), 'webtoon')

  const globalVersion = prefs.row_version
  await next.goto(`${origin}/read/a`)
  await settingsButton(next).click()
  await restoredMode.selectOption('single')
  await next.getByRole('button', { name: ja['reader.saveDevice'] }).click()
  await next.getByText(ja['reader.deviceSaved'], { exact: true }).waitFor()
  const deviceCookie = async () =>
    (await next.context().cookies(origin)).find((c) => c.name === 'nitold_reader_device')
  assert.equal(JSON.parse(decodeURIComponent((await deviceCookie()).value)).mode, 'single')

  await next.goto(`${origin}/read/b`)
  await settingsButton(next).click()
  await next.getByText(ja['reader.deviceActive'], { exact: true }).waitFor()
  assert.equal(await restoredMode.inputValue(), 'single')
  await Promise.all([
    next.waitForResponse(
      (r) => r.url().endsWith('/reader-settings') && r.request().method() === 'PUT' && r.ok(),
    ),
    restoredMode.selectOption('double'),
  ])
  await next.reload()
  await settingsButton(next).click()
  assert.equal(await restoredMode.inputValue(), 'double')
  await next.getByRole('button', { name: ja['reader.clearDevice'] }).click()
  assert.equal(await deviceCookie(), undefined)
  assert.equal(await next.getByText(ja['reader.deviceActive'], { exact: true }).count(), 0)
  assert.equal(await restoredMode.inputValue(), 'double')
  await next.getByRole('button', { name: ja['reader.resetDefaults'] }).click()
  assert.equal(await restoredMode.inputValue(), 'webtoon')
  assert.equal(prefs.row_version, globalVersion)
})

test('M2 reader restores strip mode and loads only nearby tiles', async (t) => {
  const { page, origin } = await setup(t, { width: 800, height: 800 }),
    media = [],
    progress = [],
    errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  const a = {
    id: 'a',
    title: '长条',
    library_id: 'lib',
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
  let failNextPut = false,
    failSecondPage = true
  const prefWrites = []
  let prefs = {
    reader_settings: { mode: 'webtoon', fit: 'width', preset: 'desktop', other: 'keep' },
    ui_settings: { locale: 'zh-CN', theme: 'dark' },
    row_version: 2,
  }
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
      case 'GET /archives':
        json = { items: [a], total: 1 }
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
      default:
        errors.push(req.method() + ' ' + path)
        return route.fulfill({ status: 404, json: {} })
    }
    return route.fulfill({ json })
  })
  await page.route('**/reader-settings', archiveSettingsFixture())
  await page.route('**/media/v1/**', (route) => {
    media.push(route.request().url())
    if (media.length === 1) return route.abort('failed')
    if (failSecondPage && new URL(route.request().url()).pathname.endsWith('/pages/2')) {
      failSecondPage = false
      return route.abort('failed')
    }
    return route.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80"/>',
    })
  })
  await page.goto(origin + '/read/a')
  await page.waitForLoadState('networkidle')
  await settingsButton(page).click()
  assert.equal(await page.getByLabel('阅读模式').inputValue(), 'webtoon')
  await settingsButton(page).click()
  assert.deepEqual(
    media.map((v) => new URL(v).pathname),
    ['/media/v1/archives/a/revisions/r/pages/1/tiles/0'],
  )
  const retryTile = page.locator('.strip-error button')
  const tileFrame = page.locator('[data-page="1"]')
  const initialFrame = await tileFrame.boundingBox()
  await retryTile.click()
  await tileFrame
    .locator('img')
    .first()
    .evaluate((el) => el.decode())
  assert.equal((await tileFrame.boundingBox()).height, initialFrame.height)
  await retryTile.waitFor({ state: 'detached' })
  const strip = page.locator('.webtoon')
  await page.keyboard.press('Space')
  await page.waitForFunction(() => {
    const strip = document.querySelector('.webtoon')
    return Math.abs(strip.scrollTop - strip.clientHeight * 0.85) < 2
  })
  await settingsButton(page).click()
  const ratio = () =>
    strip.evaluate((el) => el.scrollTop / el.querySelector('[data-page="1"]').offsetHeight)
  const beforeWidth = await ratio()
  await page.getByLabel(zhCN['reader.webtoonWidth']).selectOption('640px')
  const afterWidth = await ratio()
  assert.ok(Math.abs(afterWidth - beforeWidth) < 0.0001, `${afterWidth} vs ${beforeWidth}`)
  await page.getByLabel(zhCN['reader.webtoonWidth']).selectOption('auto')
  await settingsButton(page).click()
  await page.locator('[aria-controls="reader-settings"]').blur()
  await page.keyboard.press('Shift+Space')
  await page.waitForFunction(() => document.querySelector('.webtoon').scrollTop === 0)
  const savedPage = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await page.locator('.webtoon').evaluate((el) => {
    el.scrollTop = el.querySelector('[data-page="2"]').offsetTop
  })
  await savedPage
  const secondFrame = page.locator('[data-page="2"]')
  const topBeforeRetry = await strip.evaluate((el) => el.scrollTop)
  await secondFrame.locator('.strip-error button').click()
  await secondFrame.locator('img').evaluate((el) => el.decode())
  assert.equal(await strip.evaluate((el) => el.scrollTop), topBeforeRetry)
  const end = page.locator('.webtoon-end')
  await end.getByText(zhCN['reader.endOfList']).waitFor()
  assert.deepEqual(progress, [2])
  // Let the debounced turn reach the fixture before reload tears down page routing.
  const savedTurn = page.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await page.keyboard.press('Home')
  assert.equal(await page.getByLabel('跳转到页码').inputValue(), '1')
  assert.equal(await page.locator('.webtoon').evaluate((el) => el.scrollTop), 0)
  await t.test('webtoon fit modes handle tiled and unmeasured pages', async () => {
    await settingsButton(page).click()
    const fit = page.getByLabel('页面缩放')
    await fit.selectOption('height')
    assert.ok((await secondFrame.boundingBox()).height <= (await strip.boundingBox()).height + 1)
    await fit.selectOption('width')
    for (const frame of [tileFrame, secondFrame]) {
      const { width } = await frame.boundingBox()
      assert.ok(width > 0 && width <= (await strip.boundingBox()).width)
    }
    await page.setViewportSize(layoutViewports[1])
    const unknown = page.locator('.webtoon [data-page="3"]')
    await unknown.scrollIntoViewIfNeeded()
    const img = unknown.locator('img[src]')
    await img.evaluate((el) => el.decode())
    for (const mode of ['original', 'height', 'width']) {
      await fit.selectOption(mode)
      const box = await img.boundingBox()
      assert.ok(box.height > 0 && Math.abs(box.width / box.height - 120 / 80) < 0.02)
    }
    await fit.selectOption('height')
  })
  const saved = page.getByText(zhCN['reader.saved'], { exact: true })
  assert.equal(prefWrites.length, 0)
  await page.getByRole('button', { name: zhCN['reader.saveDefaults'] }).click()
  await saved.waitFor()
  assert.deepEqual(prefWrites[0].ui_settings, { locale: 'zh-CN', theme: 'dark' })
  for (const [i, write] of prefWrites.entries()) {
    assert.equal(write.row_version, i + 2)
    if (i) assert.deepEqual(write.ui_settings, { locale: 'ja', theme: 'dark' })
  }
  assert.equal(prefs.reader_settings.fit, 'height')

  const before = prefWrites.length
  await page.getByLabel(zhCN['reader.mode']).selectOption('double')
  await page.getByRole('button', { name: zhCN['reader.coverAlone'], pressed: true }).click()
  await page.getByRole('button', { name: zhCN['reader.rtl'] }).click()
  await page.getByLabel(zhCN['reader.fit']).selectOption('width')
  await page.getByLabel(zhCN['reader.preset']).selectOption('original')
  assert.equal(prefWrites.length, before)
  await page.getByRole('button', { name: zhCN['reader.saveDefaults'] }).click()
  await saved.waitFor()
  assert.equal(prefWrites.length, before + 1)
  assert.deepEqual(prefs.reader_settings, {
    mode: 'double',
    preset: 'original',
    other: 'keep',
    webtoon_width: 'auto',
    webtoon_fit: 'height',
    direction: 'ltr',
    fit: 'width',
    cover_offset: false,
    preload_pages: 4,
  })
  await savedTurn
  await page.reload()
  await settingsButton(page).click()
  await page.getByRole('button', { name: ja['reader.coverAlone'], pressed: false }).waitFor()
  await page.getByRole('button', { name: ja['reader.ltr'] }).waitFor()
  assert.equal(await page.getByLabel(ja['reader.mode']).inputValue(), 'double')
  assert.equal(await page.getByLabel(ja['reader.fit']).inputValue(), 'width')
  assert.equal(await page.getByLabel(ja['reader.preset']).inputValue(), 'original')
  assert.equal(prefWrites.length, before + 1, 'restoration must not write')

  // A failed save stays retryable across a full navigation, not just a reader remount.
  failNextPut = true
  await page.getByLabel(ja['reader.mode']).selectOption('single')
  await page.getByRole('button', { name: ja['reader.saveDefaults'] }).click()
  await page.getByRole('alert').waitFor()
  await page.reload()
  await settingsButton(page).click()
  assert.equal(await page.getByLabel(ja['reader.mode']).inputValue(), 'single')
  assert.equal(prefs.reader_settings.mode, 'single')
  assert.deepEqual(errors, [])
})

test('Settings monitors a scan stream and applies only the previewed import run', async (t) => {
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
  const scanGate = Promise.withResolvers()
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
      case 'GET /admin/backup/stats':
        json = { libraries: 2, archives: 150, labels: 400, categories: 5, users: 3, groups: 1 }
        break
      case 'GET /admin/libraries':
        json = { items: [lib, { id: 'second', name: 'Second shelf', grants: [] }] }
        break
      case 'POST /libraries/lib/scan-jobs':
        await scanGate.promise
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
            ...(starts && new URL(req.url()).searchParams.get('library_id') !== 'second'
              ? [job]
              : []),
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
  const library = page
    .locator('section.panel')
    .filter({ has: page.getByRole('heading', { name: lib.name, exact: true }) })
  const scan = library.getByRole('button', { name: zhCN['libraries.startScan'] })
  await scan.click()
  assert.ok(await scan.isDisabled())
  await library.getByText(zhCN['libraries.scanning'], { exact: true }).waitFor()
  assert.ok(await library.getByRole('button', { name: zhCN['libraries.scanNow'] }).isDisabled())
  scanGate.resolve()
  await t.test(
    'Libraries reattaches to live SSE progress without horizontal overflow',
    async () => {
      const progress = page.getByLabel('后台任务进度')
      await page.getByText(/183 \/ 7024 · 2\.6%$/).waitFor()
      await page.getByRole('button', { name: zhCN['settings.tab.backup'] }).click()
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
      assert.ok(await scan.isDisabled())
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
      const view = cancelled.getByRole('button', { expanded: false })
      const viewSize = await controlSize(view)
      await view.click()
      await history.getByText('书库扫描 · 已取消', { exact: true }).waitFor()
      assert.deepEqual(
        await controlSize(cancelled.getByRole('button', { expanded: true })),
        viewSize,
      )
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
    .filter({ has: page.getByText(lib.name + ' ·', { exact: false }) })
    .getByRole('button', { name: '查看进度' })
    .waitFor()
  await page.goto(origin + '/settings?tab=importer')
  await page.getByRole('button', { name: zhCN['settings.tab.backup'], pressed: true }).waitFor()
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
  const categories = page.getByLabel(zhCN['importer.importCategories'], { exact: true }),
    visibility = page.getByLabel(zhCN['importer.visibility']),
    enabled = page.getByLabel(zhCN['importer.enable'])
  for (const change of ['library', 'file']) {
    await categories.check()
    await visibility.selectOption('global')
    await enabled.check()
    if (change === 'library') {
      await page.getByLabel(zhCN['categories.library']).selectOption('second')
    } else {
      await page.getByLabel(zhCN['importer.file']).setInputFiles({
        name: 'second.json',
        mimeType: 'application/json',
        buffer: Buffer.from('{}'),
      })
    }
    await page.getByRole('button', { name: zhCN['importer.preview'] }).click()
    assert.ok(!(await categories.isChecked()))
    await categories.check()
    assert.equal(await visibility.inputValue(), 'personal')
    assert.ok(!(await enabled.isChecked()))
  }
  await page.getByRole('button', { name: '确认导入' }).click()
  await page.getByText(/导入完成/).waitFor()
  assert.deepEqual(writes, [
    { import_categories: true, category_visibility: 'personal', enable_categories: false },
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
      case 'GET /labels': {
        prefix = url.searchParams
        const label =
          prefix.get('q') === 'fema big'
            ? { id: 2, namespace: 'female', name: 'big breasts' }
            : { id: 1, namespace: 'artist', name: 'alice' }
        json = {
          items: [
            { ...label, normalized_key: `${label.namespace}:${label.name}`, archive_count: 1 },
          ],
        }
        break
      }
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
  const search = page.locator('#search')
  for (const [query, expected] of [
    ['fema big', 'female:"big breasts" '],
    ['fema big ', 'female:"big breasts" '],
    ['artist:alice fema big', 'artist:alice female:"big breasts" '],
  ]) {
    await search.fill(query)
    if (query === 'fema big') {
      await search.press('Enter') // search first, then click back into the existing query
      await search.blur()
      await search.click({ position: { x: 120, y: 10 } })
    }
    await page.getByRole('option', { name: 'female:big breasts 1' }).click()
    assert.equal(prefix.get('q'), 'fema big')
    await page.waitForURL((url) => url.searchParams.get('q') === expected)
    assert.equal(await search.inputValue(), expected)
  }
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
  await page.getByRole('button', { name: '分类', exact: true, expanded: true }).click()
  await page.getByRole('button', { name: '分类', exact: true, expanded: false }).click()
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
  const remove = d.getByRole('button', { name: '删除', exact: true })
  const cancel = d.getByRole('button', { name: '取消' })
  const confirm = d.getByRole('button', { name: '确认删除' })
  const save = d.getByRole('button', { name: '保存' })
  await remove.press('Enter')
  await confirm.waitFor()
  assert.ok(await remove.isDisabled())
  assert.ok(await save.isHidden())
  assert.ok(await cancel.evaluate((el) => el === document.activeElement))
  assert.equal(writes.length, 3, 'must not delete until confirmed')
  await page.keyboard.press('Enter')
  await save.waitFor()
  assert.ok(await confirm.isHidden())
  const box = await remove.boundingBox()
  await page.mouse.dblclick(box.x + box.width / 2, box.y + box.height / 2)
  await confirm.waitFor()
  assert.equal(writes.length, 3, 'double clicking Delete must not confirm')
  await confirm.click()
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

test('theme is initialized before React, follows the system and persists overrides', async (t) => {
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
  await page.route('**/media/v1/**', (r) => r.fulfill({ status: 404, body: '' }))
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

async function assertSingleTagButtons(scope) {
  assert.equal(await scope.locator('button').filter({ hasText: /^−$/ }).count(), 0)
  assert.equal(await scope.getByRole('button', { name: /^Exclude\b/ }).count(), 0)
}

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
    page_count: 33,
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
  // Mount before layout, then reveal a narrow row without changing the labels.
  let hiddenLabels
  await page.route(
    '**/api/v1/archives?*',
    async (route) => {
      hiddenLabels = await page.addStyleTag({ content: '.card-labels { display: none }' })
      await route.fallback()
    },
    { times: 1 },
  )
  await page.goto(origin + '/?limit=12&offset=84')
  const pager = page.getByRole('navigation', { name: 'Bottom pagination' }),
    top = page.getByRole('navigation', { name: 'Top pagination' })
  await pager.locator('[aria-current="page"]').filter({ hasText: '8' }).waitFor()
  for (const nav of [top, pager]) {
    for (const name of ['Previous page', 'Next page']) {
      await nav.getByRole('button', { name, exact: true }).waitFor()
    }
  }
  const pageNumbers = async () =>
    (await pager.locator(':scope > :is(button, span)').allTextContents()).slice(1, -1)
  assert.deepEqual(await pageNumbers(), ['1', '…', '6', '7', '8', '9', '10', '…', '34'])
  const book = page.locator('.book').last()
  assert.equal(await page.locator('.book').first().getByRole('progressbar').count(), 0)
  await book.getByRole('progressbar').waitFor()
  const pages = book.locator('.book-meta > span[title]')
  assert.equal(await pages.textContent(), '1 / 33')
  assert.equal(await pages.getAttribute('title'), '1 / 33 pages')
  assert.equal(
    await page.locator('.book').first().locator('.book-meta > span[title]').textContent(),
    '0 / 33',
  )
  const row = book.locator('.card-labels')
  assert.equal(await row.evaluate((el) => el.clientWidth), 0)
  await row.evaluate((el) => (el.style.width = '60px'))
  await hiddenLabels.evaluate((el) => el.remove())
  await book.getByRole('button', { name: '3 more tags' }).waitFor()
  assert.equal(
    await row
      .locator(':scope > button')
      .evaluateAll((buttons) => new Set(buttons.map((b) => b.offsetTop)).size),
    2,
  )
  await row.evaluate((el) => el.style.removeProperty('width'))
  await book.getByRole('button', { name: '2 more tags' }).click()
  await book.locator('[popover]:popover-open').getByText('o', { exact: true }).waitFor()
  await page.setViewportSize({ width: 1280, height: 844 })
  const more = book.getByRole('button', { name: '2 more tags' }),
    popup = book.locator('[popover]:popover-open')
  await assertSingleTagButtons(popup)
  await page.keyboard.press('Escape')
  await popup.waitFor({ state: 'hidden' })
  await assertSingleTagButtons(book)
  const artist = book.getByRole('button', { name: 'Author', exact: true })
  assert.equal(await artist.getAttribute('title'), 'artist:Author')
  assert.match(await tagColor(artist), /^#[a-f0-9]{6}$/)
  for (const pressed of [true, false]) {
    await artist.click()
    await page.waitForURL((url) => url.searchParams.get('q') === (pressed ? 'artist:Author' : null))
    assert.equal(await artist.getAttribute('aria-pressed'), String(pressed))
  }
  // Reopen after each gesture to check both selection state and automatic dismissal.
  for (const [pressed, options, query] of [
    [false, {}, 'other:o'],
    [true, {}, ''],
    [false, { button: 'right' }, '-other:o'],
    [false, { button: 'right' }, ''],
    [false, { modifiers: ['Alt'] }, '-other:o'],
  ]) {
    await more.click()
    await popup.getByRole('button', { name: 'o', exact: true, pressed }).click(options)
    await page.waitForURL((url) => (url.searchParams.get('q') || '') === query)
    await popup.waitFor({ state: 'hidden' })
  }
  await top.getByText('1 / 1').waitFor()
  assert.equal(await pager.count(), 0)
  await page.getByRole('combobox', { name: 'Search works' }).fill('')
  const displayButton = page.getByRole('button', { name: 'Display settings' })
  const panel = page.locator('.display-panel:popover-open')
  const perPage = panel.getByLabel('Galleries per page')
  const columns = panel.getByLabel('Grid columns')
  assert.equal(await page.locator('.utility-row').getByLabel('Galleries per page').count(), 0)
  await displayButton.click()
  assert.equal(await perPage.inputValue(), '12')
  assert.equal(await columns.inputValue(), '0')
  await perPage.selectOption('48')
  await columns.selectOption('8')
  await page.keyboard.press('Escape')
  await panel.waitFor({ state: 'hidden' })
  await displayButton.click()
  assert.equal(await perPage.inputValue(), '12', 'Escape must discard the page size draft')
  assert.equal(await columns.inputValue(), '0', 'Escape must discard the column draft')
  await page.getByLabel('Tag priority').fill(' :Other:，\ngroup:; group')
  await page.getByLabel('Tags per card').selectOption('1')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await book.getByRole('button', { name: 'o', exact: true }).waitFor()
  // Ensure it was this submission (not the following per-page update) that
  // succeeded on the third fresh CAS snapshot.
  await page.waitForFunction(
    () => JSON.parse(localStorage.getItem('nitold.browser.u')).pending.length === 0,
  )
  assert.equal(prefs.row_version, 3)
  await displayButton.click()
  await perPage.selectOption('48')
  await columns.selectOption('8')
  await panel.getByRole('button', { name: 'Save', exact: true }).click()
  const grid = page.locator('.grid-books[data-columns="8"]')
  await grid.waitFor()
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 })
    assert.equal(
      await grid.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(' ').length),
      8,
    )
    await assertNoHorizontalOverflow(page)
  }
  await pager.locator('[aria-current="page"]').filter({ hasText: '1' }).waitFor()
  await top.getByText('1 / 9', { exact: true }).waitFor()
  assert.deepEqual(await pageNumbers(), ['1', '2', '3', '4', '5', '6', '7', '8', '9'])
  assert.equal(await top.locator('input').count(), 0)
  await pager.getByLabel('Page number').fill('999')
  assert.equal(await pager.getByLabel('Page number').inputValue(), '999')
  await pager.getByLabel('Page number').press('Enter')
  await pager.locator('[aria-current="page"]').filter({ hasText: '9' }).waitFor()
  assert.equal(new URL(page.url()).searchParams.get('offset'), '384')
  const order = page.getByRole('button', { name: 'Reverse sort order' })
  await order.click()
  await page.waitForURL((url) => url.searchParams.get('order') === 'asc')
  await savedBrowserSettings(page)
  await page.goto(origin + '/?category=c&offset=384')
  await pager.locator('[aria-current="page"]').filter({ hasText: '2' }).waitFor()
  assert.equal(new URL(page.url()).searchParams.get('offset'), '48')
  assert.deepEqual(prefs.ui_settings.browser, {
    viewMode: 'thumbnail',
    priority: ['other', 'group'],
    tagColors: {},
    maxTags: 1,
    hideTime: true,
    autoSaveMetadata: false,
    completedReopen: 'ask',
    sort: 'updated_at',
    order: 'asc',
    perPage: 48,
    columns: 8,
  })
  const views = page.getByRole('group', { name: 'Gallery view' })
  await views.getByRole('button', { name: 'Compact' }).click()
  const compact = page.locator('article.compact').last()
  await assertSingleTagButtons(compact)
  await compact.getByRole('button', { name: '4 more tags' }).click()
  await compact
    .locator(':popover-open')
    .getByRole('button', { name: 'artist:Author', exact: true })
    .waitFor()
  await page.keyboard.press('Escape')
  await views.getByRole('button', { name: 'Thumbnails' }).click()
  offline = true
  await page.reload()
  await book.getByRole('button', { name: 'o', exact: true }).waitFor()
  await displayButton.click()
  assert.equal(await perPage.inputValue(), '48')
  assert.equal(await columns.inputValue(), '8')
  // A different signed-in user on the same browser has no offline cache yet.
  userId = 'other'
  await page.goto(origin + '/')
  await artist.waitFor()
  await displayButton.click()
  assert.equal(await perPage.inputValue(), '24')
  assert.equal(await columns.inputValue(), '0')
})

test('read-only batch downloads use the original for one work and a server URL for several', async (t) => {
  const requests = []
  const pending = Promise.withResolvers()
  const singleUrl = '/media/v1/archives/a/download'
  const batchUrl = '/media/v1/downloads/selection.zip'
  // Chromium's native download requests bypass page.route().
  const downloads = {
    name: 'test-archive-downloads',
    configurePreviewServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url !== singleUrl && req.url !== batchUrl) return next()
        res.writeHead(200, { 'Content-Type': 'application/zip' })
        res.end(req.url === singleUrl ? 'original' : 'batch')
      })
    },
  }
  const { page, origin } = await setupReaderCatalog(t, {}, [5, 5, 5], [downloads])
  await page.route('**/api/v1/archives/download', async (route) => {
    const req = route.request()
    requests.push([req.method(), req.postDataJSON()])
    if (requests.length === 1) {
      await pending.promise
      return route.fulfill({ status: 503, json: { code: 'unavailable' } })
    }
    return route.fulfill({ json: { url: batchUrl } })
  })
  await page.goto(origin + '/?limit=3')
  const bar = page.locator('.batch-bar')
  const download = async (trigger) => {
    await bar.getByRole('button', { name: trigger, exact: true }).click()
    await bar
      .locator('.batch-menu:popover-open')
      .getByRole('button', { name: 'Download', exact: true })
      .click()
  }
  await page.getByLabel('Select Work a').click()
  const [single] = await Promise.all([page.waitForEvent('download'), download('Actions')])
  assert.equal(single.url(), origin + singleUrl)
  assert.equal(readFileSync(await single.path(), 'utf8'), 'original')
  assert.deepEqual(requests, [])
  await resizeCatalog(page, 1280)
  await page.getByLabel('Select Work b').click()
  await download('More')
  await bar.getByRole('status').waitFor()
  assert.ok(await bar.getByRole('button', { name: 'More' }).isDisabled())
  pending.resolve()
  await bar.getByRole('alert').waitFor()
  const [batch] = await Promise.all([page.waitForEvent('download'), download('More')])
  assert.equal(batch.url(), origin + batchUrl)
  assert.equal(readFileSync(await batch.path(), 'utf8'), 'batch')
  assert.deepEqual(requests, Array(2).fill(['POST', { archive_ids: ['a', 'b'] }]))
  assert.equal(await bar.getByRole('alert').count(), 0)
})

test('gallery search, four layouts, cross-page selection and atomic batch actions', async (t) => {
  const { page, origin } = await setup(t, { width: 1280, height: 900 }, 'en'),
    errors = [],
    writes = [],
    queries = [],
    batchRequests = []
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
    can_manage: i < 3 || i === 5,
    active_revision_id: 'rev-' + i,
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
    if (['/plugins/configs', '/categories', '/categories/memberships'].includes(path))
      batchRequests.push(path)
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
        return json({
          items: [
            {
              id: 'tagger',
              plugin_key: 'test.tagger',
              library_id: null,
              name: 'Tagger',
              enabled: true,
            },
            {
              id: 'main',
              plugin_key: 'test.main',
              library_id: null,
              name: 'Metadata',
              enabled: true,
            },
          ],
        })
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
        const c = {
          ...body,
          id: body.name === 'Cross-library' ? 'cross' : 'created',
          can_edit: true,
          enabled: true,
        }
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
    clearQuery = btn('Clear search query', page.locator('.search-wrap')),
    view = page.getByRole('group', { name: 'Gallery view' }),
    bar = page.locator('.batch-bar'),
    top = page.getByRole('navigation', { name: 'Top pagination' }),
    bottom = page.getByRole('navigation', { name: 'Bottom pagination' })
  await page.goto(origin + '/?limit=3')
  await page.locator('article.book').first().waitFor()
  assert.equal(await page.locator('.filters .chips button').count(), 0)
  await search.fill('a')
  await btn('Save search as dynamic category').waitFor()
  await clearQuery.click()
  assert.equal(await search.inputValue(), '')
  assert.ok(await search.evaluate((el) => el === document.activeElement))
  for (const width of [390, 1280]) {
    await resizeCatalog(page, width)
    for (const mode of ['minimal', 'compact', 'extended', 'thumbnail']) {
      const segment = view.getByRole('button', {
        name: mode === 'thumbnail' ? 'Thumbnails' : mode,
        exact: false,
      })
      await segment.click()
      assert.equal(await segment.getAttribute('aria-pressed'), 'true')
      const row = page.locator(mode === 'thumbnail' ? 'article.book' : 'article.' + mode).first()
      await row.waitFor()
      if (mode === 'minimal' || mode === 'compact') {
        assert.equal(await row.locator('a[href^="/read/"]').count(), 0)
        assert.doesNotMatch(await row.locator('.card-tools').textContent(), /▶/)
      } else {
        assert.equal(
          await row.getByLabel('Read Alpha', { exact: true }).getAttribute('href'),
          '/read/0',
        )
      }
      if (mode !== 'minimal')
        assert.match(await tagColor(row.locator('.pill').first()), /^#[a-f0-9]{6}$/)
      assert.equal(await row.locator('.book-title').getAttribute('href'), '/archives/0')
      assert.equal(
        await row.locator('a[href="/archives/0"]').count(),
        1,
        'only the title opens details',
      )
      const tools = row.locator('.card-tools')
      const peers = await tools.locator('button:visible, a:visible').all()
      assert.equal(peers.length, 4)
      const size = await tools.evaluate((el) =>
        getComputedStyle(el).getPropertyValue('--compact-size').trim(),
      )
      for (const peer of peers) assert.equal(await assertBordered(peer), size)
      const edit = tools.getByRole('link', { name: 'Edit', exact: true })
      assert.equal(await edit.getAttribute('href'), '/archives/0?tab=edit')
      assert.equal(await edit.getAttribute('title'), 'Edit')
      const download = tools.getByRole('link', { name: 'Download', exact: true })
      assert.equal(await download.getAttribute('href'), '/media/v1/archives/0/download')
      assert.equal(await download.getAttribute('download'), '')
      await assertNoHorizontalOverflow(page)
      if (mode === 'extended') {
        await assertSingleTagButtons(row)
        assert.deepEqual(await row.locator('.tag-group strong').allTextContents(), [
          'artist',
          'group',
        ])
      }
      if (['minimal', 'compact'].includes(mode) && width === 1280) {
        const title = row.locator('.work-title')
        await title.evaluate((el) => el.scrollIntoView({ block: 'end' }))
        // Shorten the viewport to put this row at its lower edge even on a short page.
        const rect = await title.boundingBox()
        await page.setViewportSize({ width, height: Math.ceil(rect.y + rect.height + 10) })
        await title.hover()
        await row.locator('.hover-cover-up').waitFor()
        assert.ok(
          await row
            .locator('.hover-cover')
            .evaluate(
              (el) =>
                el.getBoundingClientRect().bottom <=
                el.parentElement.getBoundingClientRect().top + 1,
            ),
        )
        await page.setViewportSize({ width, height: 900 })
      }
    }
  }
  const suggestion = page.getByRole('option', { name: 'parody:touhou project 3' })
  await search.focus()
  assert.equal(await search.getAttribute('aria-expanded'), 'false')
  await search.fill('   ')
  assert.equal(await search.getAttribute('aria-expanded'), 'false')
  for (const q of ['artist:a', 'artist:a, ']) {
    await search.focus()
    await search.fill(q)
    await suggestion.waitFor() // test after empty-prefix results have arrived
    await search.press('Tab')
    assert.equal(await search.inputValue(), q)
    assert.ok(await clearQuery.evaluate((el) => el === document.activeElement))
  }
  await search.fill('')
  await search.press('ArrowDown')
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
  await suggestion.waitFor()
  await search.press('ArrowDown')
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
  const count = (n) => bar.locator('.batch-count').filter({ hasText: `${n} selected` })
  const menu = bar.locator('.batch-menu:popover-open')
  async function menuAction(name, trigger = 'More') {
    await btn(trigger, bar).click()
    await btn(name, menu).click()
    await menu.waitFor({ state: 'hidden' })
  }
  await page.setViewportSize({ width: 1280, height: 900 })
  const requests = batchRequests.length
  await multi.click()
  await count(0).waitFor()
  assert.equal(await page.locator('.view-actions').count(), 0)
  assert.equal(
    await btn('Select page').count(),
    1,
    'no duplicate selection control outside the bar',
  )
  for (const label of ['Clear selection', 'Batch categories', 'Edit tags', 'More'])
    assert.ok(await btn(label, bar).isDisabled())
  for (const label of ['Select page', 'Invert page', 'Exit'])
    assert.ok(await btn(label, bar).isEnabled())
  assert.equal(batchRequests.length, requests)
  await page.setViewportSize({ width: 1280, height: 320 })
  await page.evaluate(() => scrollTo(0, 140))
  assert.ok(await page.evaluate(() => scrollY > 100))
  await btn('Exit', bar).click({ trial: true })
  await page.evaluate(() => scrollTo(0, 0))
  await page.setViewportSize({ width: 1280, height: 900 })
  // Pointer events pass through the muted controls; keyboard activation is captured too.
  const first = page.locator('article').first()
  const writeCount = writes.length
  for (const target of [
    first.locator('.card-labels .pill').first(),
    first.locator('.card-tools button').first(),
    first.locator('.card-tools a[href$="?tab=edit"]'),
    first.locator('.card-tools a[download]'),
    title(0),
    first.locator('.cover'),
  ]) {
    const rect = await target.boundingBox()
    await page.mouse.click(rect.x + rect.width / 2, rect.y + rect.height / 2)
    await count(1).waitFor()
    await target.press('Enter')
    await count(0).waitFor()
    assert.equal(page.url(), catalogUrl)
    assert.equal(await page.locator('dialog[open], :popover-open').count(), 0)
  }
  assert.equal(writes.length, writeCount)
  await btn('Select page', bar).click()
  await count(3).waitFor()
  await btn('Clear selection', bar).click()
  await count(0).waitFor()
  assert.equal(await page.locator('article :checked').count(), 0)
  await title(1).click()
  await btn('Exit', bar).click()
  await multi.waitFor()
  assert.ok(!(await check(1).isChecked()))
  await check(0).click()
  await count(1).waitFor()
  await page.keyboard.press('Escape')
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
  await page.setViewportSize({ width: 390, height: 844 })
  await check(0).waitFor()
  await page.waitForFunction(
    () => document.querySelector('.category-fold[inert]')?.offsetHeight === 0,
  )
  await check(0).click()
  await count(1).waitFor()
  await title(2).click({ modifiers: ['Shift'] })
  await count(3).waitFor()
  await assertNoHorizontalOverflow(page)
  await menuAction('Clear selection', 'Select')
  await count(0).waitFor()
  assert.ok(await btn('Actions', bar).isDisabled())
  await menuAction('Select page', 'Select')
  await count(3).waitFor()
  await menuAction('Edit tags', 'Actions')
  await dialog.getByLabel('Add tag').waitFor()
  await page.keyboard.press('Escape')
  await count(3).waitFor()
  await menuAction('Batch categories', 'Actions')
  await dialog.getByLabel('Filter categories').waitFor()
  await btn('Close', dialog).click()
  await page.setViewportSize({ width: 1280, height: 900 })
  await btn('Next page', top).click()
  await top.getByText('2 / 2', { exact: true }).waitFor()
  await bottom.locator('[aria-current="page"]').filter({ hasText: '2' }).waitFor()
  await btn('3 selected (3 on other pages)', bar).waitFor()
  await title(0).click()
  await count(4).click()
  await page.getByRole('button', { name: 'Deselect Delta' }).click()
  await count(3).waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('checkbox', { name: 'Select Delta' }).click()
  await count(4).click()
  await page.getByRole('button', { name: 'Deselect Delta' }).waitFor()
  await page.keyboard.press('Escape')
  await count(4).waitFor()
  assert.equal(await page.locator(':popover-open').count(), 0)
  await btn('Batch categories', bar).click()
  const shelf = dialog.getByRole('checkbox', { name: 'Shelf' })
  await shelf.waitFor()
  assert.ok(await shelf.evaluate((e) => e.indeterminate))
  await shelf.click()
  await dialog.getByRole('checkbox', { name: 'Shelf', checked: true }).waitFor()
  assert.deepEqual(members.c, ['0', '1', '2'])
  await dialog.getByLabel('Filter categories').fill('missing')
  assert.equal(await shelf.count(), 0)
  await dialog.getByLabel('Filter categories').fill('')
  const other = dialog.getByRole('group', { name: 'Other' })
  await other.getByLabel('New category').fill('New shelf')
  await btn('Create & add', other).click()
  await other.getByRole('checkbox', { name: 'New shelf', checked: true }).waitFor()
  assert.deepEqual(members.created, ['3'])
  await page.keyboard.press('Escape')
  // Both plugins are available for a single library and a cross-library selection.
  await check(2).click()
  await menuAction('Run plugin')
  await dialog.getByLabel('Configuration').waitFor()
  assert.equal(await dialog.getByRole('combobox').count(), 1)
  assert.doesNotMatch(await dialog.innerText(), /Run mode|Dry run|Auto-apply changes/i)
  assert.deepEqual(await dialog.locator('select').first().locator('option').allTextContents(), [
    'Tagger',
    'Metadata',
  ])
  await page.keyboard.press('Escape')
  await check(2).click()
  await menuAction('Run plugin')
  assert.equal(await dialog.getByLabel('Run mode').count(), 0)
  const delay = dialog.getByRole('spinbutton', { name: /Delay between works/ })
  assert.equal(await delay.inputValue(), '8')
  await delay.fill('-1')
  await btn('Start batch', dialog).click()
  assert.ok(!writes.some(([k]) => k === 'POST /plugins/batch'))
  await delay.fill('2.5')
  assert.equal(await dialog.getByRole('option', { name: 'Metadata' }).count(), 1)
  await checkPluginLayout(page)
  await btn('Start batch', dialog).click()
  await dialog.getByText(/Batch job queued/).waitFor()
  assert.equal(await dialog.locator('.plugin-form .actions').count(), 0)
  assert.equal(
    await dialog.getByRole('link', { name: /Background jobs/ }).getAttribute('href'),
    '/settings?tab=jobs&job=batch-job',
  )
  assert.deepEqual(writes.find(([k]) => k === 'POST /plugins/batch')[1], {
    config_id: 'tagger',
    archive_ids: ['0', '1', '2'],
    dry_run: false,
    delay_ms: 2500,
  })
  await btn('Close', dialog).click()
  await menuAction('Run plugin')
  assert.equal(await delay.inputValue(), '2.5')
  const pluginConfig = dialog.getByLabel('Configuration')
  await pluginConfig.selectOption('main')
  assert.equal(await delay.inputValue(), '8')
  await delay.fill('0')
  await btn('Start batch', dialog).click()
  await dialog.getByText(/Batch job queued/).waitFor()
  await btn('Close', dialog).click()
  await menuAction('Run plugin')
  assert.equal(await pluginConfig.inputValue(), 'main')
  assert.equal(await delay.inputValue(), '0')
  await pluginConfig.selectOption('tagger')
  assert.equal(await delay.inputValue(), '2.5')
  await page.keyboard.press('Escape')
  await btn('Edit tags (3/4)', bar).click()
  const batchTag = dialog.getByLabel('Add tag')
  await dialog.locator('.inline-form').getByRole('button', { name: 'Add', exact: true }).waitFor()
  assert.deepEqual(await dialog.locator('.dialog-actions button').allTextContents(), [
    'Cancel',
    'Save',
  ])
  assert.ok(await dialog.locator('.dialog-actions .primary').isDisabled())
  await batchTag.focus()
  assert.equal(await batchTag.getAttribute('aria-expanded'), 'false')
  await batchTag.press('Tab')
  assert.ok(await batchTag.evaluate((el) => el !== document.activeElement))
  assert.ok(await btn('Save', dialog).isDisabled(), 'tabbing away must not queue a tag')
  await batchTag.fill('parody:to')
  await dialog.getByRole('option').waitFor()
  await batchTag.press('ArrowDown')
  await batchTag.press('Tab')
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
  await title(0).hover()
  assert.equal(await page.locator('.hover-cover').count(), 0)
  await btn('Invert page', bar).click()
  await count(2).waitFor()
  await page.keyboard.press('Escape')
  await bar.waitFor({ state: 'detached' })
  const workCheck = page.getByRole('checkbox', { name: 'Select Delta' })
  await workCheck.click()
  assert.ok(await workCheck.evaluate((el) => el === document.activeElement))
  await page.keyboard.press('Control+a')
  await count(1).waitFor() // checkbox still has focus
  await page.evaluate(() => window.getSelection().removeAllRanges())
  await btn('Exit', bar).press('Control+a')
  await count(3).waitFor()
  await menuAction('Favorite')
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(writes.find(([k]) => k === 'PUT /archives/batch-favorite')[1], {
    archive_ids: ['3', '4', '5'],
    is_favorite: true,
  })
  await multi.press('Meta+a')
  await count(3).waitFor()
  await page.keyboard.press('Escape')
  await bar.waitFor({ state: 'detached' })
  await btn('Multi-select').click()
  await title(1).click()
  await menuAction('Mark read')
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(writes.find(([k]) => k === 'PUT /archives/batch-read-status')[1], {
    archive_ids: ['4'],
    read_status: 'read',
  })
  await page.evaluate(() => localStorage.setItem('nitold:local-progress-mode:u', '1'))
  for (const status of ['read', 'unread']) {
    await multi.press('Control+a')
    await count(3).waitFor()
    await menuAction(`Mark ${status}`)
    await multi.waitFor()
    const entries = await page.evaluate(() =>
      JSON.parse(localStorage.getItem('nitold:local-progress:u')),
    )
    assert.deepEqual(Object.keys(entries), ['3', '4', '5'])
    assert.ok(Object.values(entries).every((entry) => entry.read_status === status))
  }
  assert.equal(writes.filter(([k]) => k === 'PUT /archives/batch-read-status').length, 1)
  await page.goto(origin + '/?category=c&limit=2')
  await btn('Adjust order').click()
  const rows = dialog.locator('.order-list li')
  await rows.last().locator('.drag-handle').dragTo(rows.first())
  await dialog.locator('li').first().filter({ hasText: 'Gamma' }).waitFor()
  await btn('Cancel', dialog).click()
  assert.deepEqual(members.c, ['0', '1', '2'])
  await btn('Adjust order').click()
  await dialog.getByLabel('Move Gamma up').click()
  await dialog.locator('.dialog-actions button.primary').filter({ hasText: 'Save' }).click()
  await dialog.waitFor({ state: 'detached' })
  assert.deepEqual(members.c, ['0', '2', '1'])
  await check(0).click()
  await menuAction('Remove membership')
  await bar.waitFor({ state: 'detached' })
  assert.deepEqual(members.c, ['2', '1'])
  await page.goto(
    origin +
      '/?library_id=l&sort=title&limit=2&offset=2&category=c&q=pages:25&newonly=1&untaggedonly=1',
  )
  await page.getByLabel('Favorites only').check()
  await clearQuery.click()
  await page.waitForFunction(() => !new URLSearchParams(location.search).has('q'))
  assert.ok(new URL(page.url()).search.includes('category=c'))
  assert.equal(new URL(page.url()).searchParams.get('favonly'), '1')
  await page.locator('article').first().waitFor()
  assert.ok(queries.includes('new:true AND untag AND favorite:true AND category:"c"'))
  await btn('Clear').click()
  await page.waitForURL((url) => url.search === '?library_id=l&sort=title&limit=2')
  const toggle = page.locator('.category-head button[aria-expanded]')
  const before = await page.locator('.catalog-results').boundingBox()
  await toggle.click()
  assert.ok((await page.locator('.catalog-results').boundingBox()).width > before.width)
  await page.setViewportSize(layoutViewports[0])
  await page.goto(origin + '/?library_id=l&category=c&favonly=1')
  await page.getByRole('button', { name: /Categories · Shelf/, expanded: false }).waitFor()
  await toggle.click()
  await btn('All works').click()
  await page.getByRole('button', { name: /Categories/, expanded: false }).waitFor()
  await toggle.click()
  // The row can have a stable box while the mobile fold still clips the click target.
  await page.locator('.category-fold:not([inert])').evaluate(async (el) => {
    await Promise.all(el.getAnimations().map((animation) => animation.finished))
  })
  await page
    .locator('.category-row button')
    .filter({ has: page.getByText('Shelf', { exact: true }) })
    .click()
  await page.getByRole('button', { name: /Categories · Shelf/, expanded: false }).waitFor()
  await btn('New category').click()
  await dialog.getByLabel('Target library').selectOption('other')
  await dialog.getByLabel('Name', { exact: true }).fill('Cross-library')
  await btn('Create', dialog).click()
  await page.waitForURL(
    (url) =>
      url.searchParams.get('category') === 'cross' &&
      url.searchParams.get('library_id') === 'other',
  )
  assert.equal(await library.inputValue(), 'other')
  await page.getByRole('button', { name: /Categories · Cross-library/, expanded: false }).waitFor()
  assert.deepEqual(errors, [])
})

test('expired sessions return to local deep links and the account menu omits personal annotations', async (t) => {
  const { page, origin } = await setup(t, layoutViewports[0], 'en')
  const user = { id: 'u', name: 'Reader', role: 'user' },
    deep = '/?q=sky&favonly=1#results'
  let signedIn = false
  await page.route('**/api/v1/**', (r) => {
    const path = new URL(r.request().url()).pathname.slice(7)
    if (path === '/auth/me')
      return r.fulfill({
        status: signedIn ? 200 : 401,
        json: signedIn ? user : { code: 'unauthenticated' },
      })
    if (path === '/auth/login') {
      signedIn = true
      return r.fulfill({ json: { user, csrf_token: 'token' } })
    }
    if (path === '/me/preferences') return r.fulfill({ json: emptyPrefs })
    return r.fulfill({ json: { items: [], total: 0 } })
  })
  async function login() {
    await page.getByLabel('Username').fill('reader')
    await page.getByLabel('Password').fill('password')
    await page.getByRole('button', { name: /Sign in/ }).click()
  }
  await page.goto(origin + deep)
  await page.waitForURL((url) => url.pathname === '/login' && url.searchParams.get('next') === deep)
  await login()
  await page.waitForURL(origin + deep)
  await openAccount(page)
  assert.doesNotMatch(await page.locator('#account-menu').innerText(), /bookmarks?|personal note/i)
  for (const next of ['//outside.example', '/login?again']) {
    await page.goto(origin + '/login?' + new URLSearchParams({ next }))
    await login()
    await page.waitForURL(origin + '/')
  }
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
  await page.getByRole('button', { name: 'Create library' }).click()
  const create = page.getByRole('dialog', { name: 'Create library' })
  await create.getByLabel('Name', { exact: true }).fill('Draft')
  await assertNoHorizontalOverflow(page)
  await create.getByRole('button', { name: 'Cancel' }).click()
  await create.waitFor({ state: 'detached' })
  const click = (name) => panel.getByRole('button', { name, exact: true }).click()
  await click('Edit')
  const name = panel.getByLabel('Name', { exact: true })
  await name.fill('Discard me')
  await click('Cancel')
  await click('Edit')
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
  await panel
    .getByRole('dialog')
    .getByText('Original files on disk will not be deleted or modified.')
    .waitFor()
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

const maintenanceLibraries = [
  { id: 'read', name: 'Read only', can_manage: false },
  { id: 'lib', name: 'Main shelf', can_manage: true },
  { id: 'second', name: 'Second shelf', can_manage: true },
]
const cacheStats = {
  used_bytes: 4096,
  quota_bytes: 1048576,
  thumb_recipe_count: 30,
  recipe_count: 42,
  blob_count: 38,
}
const backupStats = { libraries: 2, archives: 150, labels: 400, categories: 5, users: 3, groups: 1 }
async function maintenanceFixture(t, role, libraries = maintenanceLibraries) {
  const fixture = { starts: [], clears: [], exports: [], requests: [], job: null, stream: null }
  const progress = { done: 2, total: 8, generated: 1, skipped: 1, failed: 0, current: 'Atlas' }
  // Leave the stream open: a disconnect must not accidentally trigger the terminal refresh.
  const sse = {
    name: 'test-cover-stream',
    configurePreviewServer(server) {
      server.middlewares.use((req, res, next) => {
        if (!/^\/api\/v1\/jobs\/cover-\d+\/events$/.test(req.url)) return next()
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        res.write(`event: covers.progress\ndata: ${JSON.stringify(progress)}\n\n`)
        fixture.stream = res
      })
    },
  }
  const { origin, page } = await setup(t, layoutViewports[1], 'en', [sse])
  await page.route('**/api/v1/**', (route) => {
    const req = route.request(),
      url = new URL(req.url()),
      path = url.pathname.slice(7)
    fixture.requests.push(path)
    const json = (body, status = 200) => route.fulfill({ json: body, status })
    switch (req.method() + ' ' + path) {
      case 'GET /auth/me':
        return json({ id: 'u', role })
      case 'POST /auth/csrf':
        return json({ csrf_token: 'token' })
      case 'GET /me/preferences':
        return json(emptyPrefs)
      case 'GET /admin/libraries':
      case 'GET /libraries':
        return json({ items: libraries })
      case 'GET /cache/stats':
        return json(cacheStats)
      case 'GET /jobs':
        assert.equal(url.searchParams.get('limit'), '10')
        return json({ items: fixture.job ? [fixture.job] : [] })
      case 'POST /jobs/covers': {
        const body = req.postDataJSON()
        fixture.starts.push(body)
        fixture.job = {
          id: `cover-${fixture.starts.length}`,
          kind: 'covers.generate',
          library_id: body.library_id,
          status: 'running',
          attempt: 1,
          max_attempts: 1,
          progress: 0,
          created_at: '2026-01-01T01:00:00Z',
        }
        return json({ job: fixture.job }, 202)
      }
      case 'GET /jobs/' + fixture.job?.id + '/events':
        return route.continue()
      case 'GET /jobs/' + fixture.job?.id:
        return json(fixture.job)
      case 'POST /jobs/' + fixture.job?.id + '/cancel':
        fixture.job.status = 'cancelled'
        return json(fixture.job)
      case 'POST /cache/clear':
        fixture.clears.push(req.postDataJSON())
        return json({ removed_recipes: 9, removed_blobs: 7, freed_bytes: 2048 })
      case 'GET /admin/backup/stats':
        return json(backupStats)
      case 'GET /admin/backup/export':
        fixture.exports.push(Object.fromEntries(url.searchParams))
        return route.fulfill({
          headers: {
            'Content-Disposition': `attachment; filename="${url.searchParams.get('format')}-nightly.json"`,
          },
          json: { archives: [] },
        })
      default:
        return json({}, 404)
    }
  })
  return { origin, page, fixture }
}

for (const role of ['admin', 'manager']) {
  test(`Thumbnails & Cache scopes generation and cleanup for ${role}`, async (t) => {
    const { origin, page, fixture } = await maintenanceFixture(t, role)
    const admin = role === 'admin'
    await page.goto(origin + '/settings?tab=thumbnails')
    await page.getByText('4 KB / 1 MB', { exact: true }).waitFor()
    const meter = page.locator('.cache-meter')
    assert.equal(await meter.getAttribute('max'), '1048576')
    assert.equal(await meter.getAttribute('value'), '4096')
    assert.deepEqual(await page.locator('.maintenance-stats dd').allTextContents(), [
      '30',
      '42',
      '38',
    ])
    const scope = page.getByLabel('Library scope'),
      button = (name) => page.getByRole('button', { name, exact: true })
    assert.deepEqual(
      await scope.locator('option').allTextContents(),
      admin
        ? ['All libraries', 'Read only', 'Main shelf', 'Second shelf']
        : ['Main shelf', 'Second shelf'],
    )
    assert.equal(await scope.inputValue(), admin ? '' : 'lib')
    const clearAll = 'Clear all',
      generate = button('Generate missing')
    assert.equal(await button(clearAll).count(), admin ? 1 : 0)
    await checkResponsiveLayout(page)
    const refreshed = (action) =>
      Promise.all([page.waitForResponse((r) => r.url().endsWith('/cache/stats')), action()])
    await refreshed(() => button('Refresh').click())
    await generate.click()
    const live = page.getByText('Total 8 · Generated 1 · Skipped 1 · Failed 0', { exact: true })
    await live.waitFor()
    assert.deepEqual(fixture.starts, [
      admin ? { force: false } : { force: false, library_id: 'lib' },
    ])
    assert.equal(
      await page.getByRole('link', { name: /Background jobs/ }).getAttribute('href'),
      '/settings?tab=jobs&job=cover-1',
    )
    await page.reload()
    await live.waitFor()
    assert.ok(await generate.isDisabled())
    assert.ok(await button('Regenerate all').isDisabled())
    await page.getByText('Current archive: Atlas').waitFor()
    const report = {
      total: 8,
      generated: 5,
      skipped: 2,
      failed: 1,
      errors: ['atlas: source_missing'],
    }
    // The worker emits its report before the queue persists the terminal snapshot.
    fixture.stream.write(`event: covers.completed\ndata: ${JSON.stringify({ report })}\n\n`)
    await page.getByText('Total 8 · Generated 5 · Skipped 2 · Failed 1').waitFor()
    await page.getByText(report.errors[0]).waitFor()
    await refreshed(() => {
      Object.assign(fixture.job, { status: 'succeeded', progress: 1, result: report })
      fixture.stream.write('event: succeeded\ndata: {}\n\n')
    })
    await scope.selectOption('second')
    async function confirm(name, detail, writes, action) {
      const before = writes.length
      await button(name).click()
      const dialog = page.getByRole('dialog', { name })
      await dialog.getByText(detail).waitFor()
      assert.equal(writes.length, before)
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      assert.equal(writes.length, before)
      await button(name).click()
      await action(() => dialog.getByRole('button', { name: 'Confirm' }).click())
    }
    await confirm('Regenerate all', /Second shelf/, fixture.starts, (click) => click())
    await live.waitFor()
    assert.deepEqual(fixture.starts[1], { force: true, library_id: 'second' })
    await refreshed(() => button('Cancel job').click())
    await confirm('Clear covers', /Second shelf/, fixture.clears, refreshed)
    await page
      .getByRole('status')
      .filter({ hasText: 'Removed 9 recipes and 7 blobs. Freed 2 KB.' })
      .waitFor()
    assert.deepEqual(fixture.clears, [{ scope: 'thumbs', library_id: 'second' }])
    if (admin) {
      await confirm(
        clearAll,
        /converted reader pages across all libraries/,
        fixture.clears,
        refreshed,
      )
      assert.deepEqual(fixture.clears[1], { scope: 'all' })
      await scope.selectOption('')
      await confirm('Clear covers', /All libraries/, fixture.clears, refreshed)
      assert.deepEqual(fixture.clears[2], { scope: 'thumbs' })
    } else assert.ok(!fixture.requests.some((path) => path.startsWith('/admin/')))
  })
}

for (const role of ['admin', 'manager']) {
  test(`Missing Galleries filters, confirms and deletes within ${role} scope`, async (t) => {
    const { origin, page } = await maintenanceFixture(t, role, maintenanceLibraries.slice(0, 2))
    const admin = role === 'admin'
    let items = Array.from({ length: 52 }, (_, i) => ({
      id: `missing-${i}`,
      title: `Volume ${i}`,
      library_id: i === 2 ? 'read' : 'lib',
      library_name: i === 2 ? 'Read only' : 'Main shelf',
      last_path: `/shelf/${i < 2 ? 'old-folder' : 'other'}/${'long'.repeat(35)}.cbz`,
      page_count: 12,
      label_count: 2,
      updated_at: '2026-01-01T12:00:00Z',
    }))
    const reads = [],
      writes = []
    await page.route('**/api/v1/archives/missing**', (route) => {
      const req = route.request(),
        url = new URL(req.url())
      if (req.method() === 'GET') {
        const { library_id, q = '', offset, limit } = Object.fromEntries(url.searchParams)
        reads.push({ library_id, q })
        const rows = items.filter(
          (item) =>
            (!library_id || item.library_id === library_id) &&
            (item.title.includes(q) || item.last_path.includes(q)),
        )
        return route.fulfill({
          json: { items: rows.slice(+offset, +offset + +limit), total: rows.length },
        })
      }
      const body = req.postDataJSON(),
        before = items.length
      writes.push([url.pathname, body])
      items = body.archive_ids
        ? items.filter((item) => !body.archive_ids.includes(item.id))
        : items.filter((item) => body.library_id && item.library_id !== body.library_id)
      return route.fulfill({ json: { deleted: before - items.length } })
    })
    await page.clock.install()
    await page.goto(origin + '/settings?tab=general')
    const button = (name) => page.getByRole('button', { name, exact: true })
    await button('Missing Galleries').click()
    const scope = page.getByLabel('Library scope'),
      search = page.getByLabel('Search by title or last path')
    const row = page.locator('.missing-row')
    await row.first().waitFor()
    assert.deepEqual(
      await scope.locator('option').allTextContents(),
      admin ? ['All libraries', 'Read only', 'Main shelf'] : ['Main shelf'],
    )
    assert.equal(await scope.inputValue(), admin ? '' : 'lib')
    assert.equal(await row.count(), 50)
    await assertArchiveActions(page)
    assert.equal(await row.filter({ hasText: 'Read only' }).count(), admin ? 1 : 0)
    await checkResponsiveLayout(page)
    await button('Next page').click()
    await page.getByText('Volume 51', { exact: true }).waitFor()
    await button('Previous page').click()
    await page.getByText('Volume 0', { exact: true }).waitFor()
    if (admin) await scope.selectOption('lib')
    await row.first().getByRole('checkbox').check()
    await page.clock.pauseAt(new Date(Date.now() + 1000))
    await search.press('o')
    assert.equal(await row.count(), 0)
    assert.ok(await button('Select page').isDisabled())
    assert.ok(await button('Delete permanently (0)').isDisabled())
    assert.ok(await button('Delete all').isDisabled())
    assert.ok(await button('Next page').isHidden())
    await search.pressSequentially('ld-folder')
    await page.clock.resume()
    await page.getByText('2 missing', { exact: true }).waitFor()
    assert.deepEqual(
      reads.filter(({ q }) => q),
      [{ library_id: 'lib', q: 'old-folder' }],
    )
    assert.ok(await button('Delete permanently (0)').isDisabled())
    await button('Select page').click()
    assert.equal(await row.locator('input:checked').count(), 2)
    await button('Clear selection').click()
    await row.getByText('Volume 0', { exact: true }).click()
    assert.ok(await row.nth(0).getByRole('checkbox').isChecked())
    await row.nth(1).getByText(items[1].last_path).click()
    assert.ok(await row.nth(1).getByRole('checkbox').isChecked())
    const dialog = page.getByRole('dialog')
    await button('Delete permanently (2)').click()
    await dialog.getByText(/metadata, tags and reading progress/).waitFor()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await button('Delete permanently (2)').click()
    // Even a programmatic search edit behind the modal invalidates its captured IDs.
    await search.evaluate((input) => {
      input.setRangeText('Volume 10', 0, input.value.length)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await dialog.waitFor({ state: 'detached' })
    await page.getByText('1 missing', { exact: true }).waitFor()
    await search.fill('old-folder')
    await page.getByText('2 missing', { exact: true }).waitFor()
    assert.ok(await button('Delete permanently (0)').isDisabled())
    assert.deepEqual(writes, [])
    await button('Select page').click()
    await button('Delete permanently (2)').click()
    await dialog.getByRole('button', { name: 'Confirm' }).click()
    await page.getByText('Missing galleries deleted: 2.').waitFor()
    assert.deepEqual(writes, [
      ['/api/v1/archives/missing/delete', { archive_ids: ['missing-0', 'missing-1'] }],
    ])
    assert.ok(await button('Delete permanently (0)').isDisabled())
    if (admin) await scope.selectOption('')
    await search.fill('Volume 10')
    await page.getByText('1 missing', { exact: true }).waitFor()
    await button('Delete all').click()
    await dialog
      .getByText(
        admin
          ? /All libraries, regardless of the search filter/
          : /Main shelf, regardless of the search filter/,
      )
      .waitFor()
    assert.equal(writes.length, 1)
    await dialog.getByRole('button', { name: 'Confirm' }).click()
    await page.getByText(`Missing galleries deleted: ${admin ? 50 : 49}.`).waitFor()
    assert.deepEqual(writes[1], [
      '/api/v1/archives/missing/clear',
      admin ? {} : { library_id: 'lib' },
    ])
    assert.ok(await button('Delete all').isDisabled())
    await search.fill('')
    await page.getByText(/restored automatically/).waitFor()
    if (!admin) assert.ok(reads.every((r) => r.library_id === 'lib'))
  })
}

for (const role of ['admin', 'manager']) {
  test(`Recycle bin scopes, countdowns, restore and irreversible deletion for ${role}`, async (t) => {
    const { origin, page, fixture } = await maintenanceFixture(t, role)
    const admin = role === 'admin'
    const start = Date.now()
    await page.clock.install({ time: new Date(start) })
    let items = Array.from({ length: 51 }, (_, i) => ({
      id: `bin-${i}`,
      title: `Volume ${i}`,
      library_id: 'lib',
      library_name: 'Main shelf',
      last_path: `/shelf/${i < 2 ? 'series' : 'other'}/${'long'.repeat(35)}.cbz`,
      page_count: 12,
      label_count: 2,
      trashed_at: '2026-01-01T12:00:00Z',
      expires_at: admin ? new Date(start + 2.5 * 3600000).toISOString() : null,
    }))
    const reads = [],
      writes = []
    let failure
    await page.route('**/api/v1/archives/trash**', (route) => {
      const req = route.request(),
        url = new URL(req.url())
      if (req.method() === 'GET') {
        const { library_id, q = '', offset, limit } = Object.fromEntries(url.searchParams)
        reads.push({ library_id, q, offset, limit })
        const rows = items.filter(
          (item) =>
            (!library_id || item.library_id === library_id) &&
            (item.title.includes(q) || item.last_path.includes(q)),
        )
        return route.fulfill({
          json: {
            items: rows.slice(+offset, +offset + +limit),
            total: rows.length,
            retention_seconds: admin ? 30 * 86400 : 0,
          },
        })
      }
      const body = req.postDataJSON(),
        before = items.length
      writes.push([req.method(), url.pathname, body])
      if (failure) return route.fulfill({ status: 403, json: { code: failure } })
      items = items.filter((item) =>
        body.archive_ids
          ? !body.archive_ids.includes(item.id)
          : body.library_id && body.library_id !== item.library_id,
      )
      const count = before - items.length
      return route.fulfill({
        json: url.pathname.endsWith('/restore') ? { restored: count } : { deleted: count },
      })
    })
    await page.goto(origin + '/settings?tab=general')
    const button = (name) => page.getByRole('button', { name, exact: true })
    await button('Recycle bin').click()
    const scope = page.getByLabel('Library scope'),
      search = page.getByRole('searchbox')
    const rows = page.locator('.trash-row'),
      modal = page.locator('dialog[open]')
    await page.getByText('51 in bin', { exact: true }).waitFor()
    await assertArchiveActions(page)
    assert.deepEqual(reads[0], {
      library_id: admin ? undefined : 'lib',
      q: '',
      limit: '50',
      offset: '0',
    })
    assert.deepEqual(
      await scope.locator('option').allTextContents(),
      admin
        ? ['All libraries', 'Read only', 'Main shelf', 'Second shelf']
        : ['Main shelf', 'Second shelf'],
    )
    assert.equal(await rows.count(), 50)
    await rows
      .first()
      .getByText(/12 pages · 2 tags · Moved to bin/)
      .waitFor()
    if (admin) {
      await page.getByText(/30 days.*source files on disk/).waitFor()
      await rows.first().getByText('Automatic deletion in 2 hours').waitFor()
      await page.clock.fastForward(3600000)
      await rows.first().getByText('Automatic deletion in 1 hour', { exact: true }).waitFor()
    } else {
      await page.getByText(/Automatic cleanup is off/).waitFor()
      assert.equal(await rows.locator('time').count(), 0)
    }
    await checkResponsiveLayout(page)
    await scope.selectOption('second')
    await page.getByText('The recycle bin is empty.').waitFor()
    assert.ok(await button('Empty').isDisabled())
    await scope.selectOption(admin ? '' : 'lib')
    await button('Next page').click()
    await rows.getByText('Volume 50', { exact: true }).waitFor()
    const restore = button('Restore')
    assert.equal(await restore.getAttribute('type'), 'button')
    failure = 'forbidden'
    await restore.click()
    await page.getByRole('alert').filter({ hasText: 'You do not have permission' }).waitFor()
    assert.ok(!(await rows.getByRole('checkbox').isChecked()))
    failure = null
    await restore.click()
    await page.getByText('Galleries restored: 1.').waitFor()
    await rows.getByText('Volume 0', { exact: true }).waitFor()
    assert.equal(await button('Previous page').count(), 0)
    assert.deepEqual(writes.at(-1), [
      'POST',
      '/api/v1/archives/trash/restore',
      { archive_ids: ['bin-50'] },
    ])
    await rows.first().getByRole('checkbox').check()
    await page.clock.pauseAt(new Date((await page.evaluate(() => Date.now())) + 1000))
    await search.fill('series')
    assert.equal(await rows.count(), 0)
    for (const name of ['Restore selected (0)', 'Delete permanently (0)', 'Empty'])
      assert.ok(await button(name).isDisabled())
    await page.clock.resume()
    await page.getByText('2 in bin').waitFor()
    await button('Select page').click()
    await button('Clear selection').click()
    assert.equal(await rows.locator('input:checked').count(), 0)
    await button('Select page').click()
    await button('Restore selected (2)').click()
    await page.getByText('Galleries restored: 2.').waitFor()
    assert.deepEqual(writes.at(-1), [
      'POST',
      '/api/v1/archives/trash/restore',
      { archive_ids: ['bin-0', 'bin-1'] },
    ])
    await search.fill('Volume 10')
    await page.getByText('1 in bin', { exact: true }).waitFor()
    await rows.getByText('Volume 10', { exact: true }).click()
    const remove = button('Delete permanently (1)')
    await remove.click()
    await modal.getByText(/source files from disk.*cannot be undone/).waitFor()
    await modal.getByRole('button', { name: 'Cancel' }).click()
    assert.equal(writes.length, 3)
    failure = 'trash_storage_readonly'
    await remove.click()
    await modal.locator('.dialog-actions .danger').click()
    await page.getByRole('alert').filter({ hasText: 'Storage is read-only' }).waitFor()
    failure = null
    await remove.click()
    await modal.locator('.dialog-actions .danger').click()
    await page.getByText('Galleries permanently deleted: 1.').waitFor()
    assert.deepEqual(writes.at(-1), [
      'POST',
      '/api/v1/archives/trash/delete',
      { archive_ids: ['bin-10'] },
    ])
    await search.fill('Volume 11')
    await page.getByText('1 in bin', { exact: true }).waitFor()
    const empty = button('Empty')
    await empty.click()
    await modal
      .getByText(
        admin
          ? /All libraries, including galleries outside/
          : /Main shelf, including galleries outside/,
      )
      .waitFor()
    await modal.getByText(/source files from disk.*cannot be undone/).waitFor()
    await modal.getByRole('button', { name: 'Cancel' }).click()
    assert.equal(writes.length, 5)
    failure = 'trash_delete_failed'
    await empty.click()
    await modal.locator('.dialog-actions .danger').click()
    await page.getByRole('alert').filter({ hasText: 'Could not delete the source files' }).waitFor()
    failure = null
    await empty.click()
    await modal.locator('.dialog-actions .danger').click()
    await page.getByText('Galleries permanently deleted: 47.').waitFor()
    assert.deepEqual(writes.at(-1), [
      'POST',
      '/api/v1/archives/trash/empty',
      { library_id: admin ? null : 'lib' },
    ])
    assert.ok(await empty.isDisabled())
    if (!admin) {
      assert.ok(reads.every((r) => ['lib', 'second'].includes(r.library_id)))
      assert.ok(!fixture.requests.some((path) => path.startsWith('/admin/')))
    }
  })
}

test('manager without manageable libraries does not request missing archives, trash or cache stats', async (t) => {
  const { origin, page, fixture } = await maintenanceFixture(
    t,
    'manager',
    maintenanceLibraries.slice(0, 1),
  )
  await page.goto(origin + '/settings?tab=thumbnails')
  await page.getByText('No libraries to manage.').waitFor()
  await page.getByRole('button', { name: 'Missing Galleries' }).click()
  await page.getByText('No libraries to manage.').waitFor()
  await page.getByRole('button', { name: 'Recycle bin' }).click()
  await page.getByText('No libraries to manage.').waitFor()
  assert.ok(!fixture.requests.includes('/archives/trash'))
  assert.ok(!fixture.requests.includes('/archives/missing'))
  assert.ok(!fixture.requests.includes('/cache/stats'))
  assert.equal(await page.getByRole('button', { name: 'Clear covers' }).count(), 0)
})

test('Backup & Restore shows the database summary and downloads scoped JSON attachments', async (t) => {
  const { origin, page, fixture } = await maintenanceFixture(t, 'admin')
  await page.goto(origin + '/settings?tab=backup')
  await page.locator('.maintenance-stats').waitFor()
  assert.deepEqual(
    await page.locator('.maintenance-stats dd').allTextContents(),
    Object.values(backupStats).map(String),
  )
  await Promise.all([
    page.waitForResponse((r) => r.url().endsWith('/backup/stats')),
    page.getByRole('button', { name: 'Refresh' }).click(),
  ])
  await page.getByText('PostgreSQL full backup reference').click()
  await page.getByText(/^pg_restore --/).waitFor()
  for (const format of ['nitold', 'lrr']) {
    const card = page.getByRole('region', {
      name: format === 'nitold' ? /Nitold metadata/ : /LANraragi-compatible/,
    })
    await card.getByLabel('Library scope').selectOption(format === 'nitold' ? 'second' : 'lib')
    if (format === 'nitold') await card.getByLabel('Include my personal data').check()
    const [download] = await Promise.all([
      page.waitForEvent('download'),
      card.getByRole('button', { name: 'Download backup' }).click(),
    ])
    assert.equal(download.suggestedFilename(), `${format}-nightly.json`)
    await card.getByRole('status').filter({ hasText: download.suggestedFilename() }).waitFor()
  }
  assert.deepEqual(fixture.exports, [
    { format: 'nitold', include_personal: '1', library_id: 'second' },
    { format: 'lrr', library_id: 'lib' },
  ])
  await checkResponsiveLayout(page)
})

test('Gallery Display previews, syncs and resets tag color rules across routes', async (t) => {
  const { page, origin } = await setup(t, layoutViewports[1], 'en')
  let prefs = emptyPrefs
  await page.route('**/media/v1/**', (route) =>
    route.fulfill({
      contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg"/>',
    }),
  )
  await page.route('**/api/v1/**', (route) => {
    const req = route.request()
    const path = new URL(req.url()).pathname.slice(7)
    if (path === '/auth/me') return route.fulfill({ json: { id: 'u', role: 'user' } })
    if (path === '/auth/csrf') return route.fulfill({ json: { csrf_token: 'token' } })
    if (path === '/me/preferences') {
      if (req.method() === 'PUT')
        prefs = { ...req.postDataJSON(), row_version: prefs.row_version + 1 }
      return route.fulfill({ json: prefs })
    }
    if (path === '/archives') {
      const labels = [{ id: 1, namespace: 'artist', name: 'Sky', normalized_key: 'artist:sky' }]
      const book = { id: 'a', title: 'Atlas', format: 'zip', page_count: 33, labels }
      return route.fulfill({ json: { items: [book], total: 1 } })
    }
    return route.fulfill({ json: { items: [] } })
  })
  const panel = page.getByRole('region', { name: 'Tag colors' })
  const artist = panel.getByLabel('Color for artist', { exact: true })
  const preview = (name) => panel.getByText(name, { exact: true })
  const synced = () =>
    page.waitForFunction(() => {
      const cache = JSON.parse(localStorage.getItem('nitold.browser.u'))
      return cache && !cache.pending.length
    })
  await page.goto(origin + '/settings?tab=display')
  const defaultColor = await artist.inputValue()
  const reset = panel.getByRole('button', { name: 'Reset color for artist', exact: true })
  assert.equal(await panel.locator('.tag-color-rule button').count(), 0)
  await artist.fill('#125678')
  await reset.waitFor()
  assert.equal(await tagColor(preview('artist')), '#125678')
  await panel.getByLabel('Namespace or full tag').fill('Artist:Sky')
  await panel.getByLabel('New rule color').fill('#bb4387')
  await panel.getByRole('button', { name: 'Add rule' }).click()
  assert.equal(await tagColor(preview('artist:sky')), '#bb4387')
  await synced()
  assert.deepEqual(prefs.ui_settings.browser.tagColors, {
    artist: '#125678',
    'artist:sky': '#bb4387',
  })
  await page.getByRole('link', { name: /Back to library/ }).click()
  const sky = page.getByRole('button', { name: 'Sky', exact: true })
  assert.equal(await tagColor(sky), '#bb4387')
  await page.evaluate(() => localStorage.removeItem('nitold.browser.u'))
  await page.goto(origin + '/settings?tab=display')
  const remove = panel.getByRole('button', { name: 'Delete color rule for artist:sky' })
  await remove.click()
  assert.equal(await preview('artist:sky').count(), 0)
  assert.equal(await tagColor(preview('artist')), '#125678')
  await reset.press('Enter')
  assert.equal(await reset.count(), 0)
  assert.ok(await artist.evaluate((el) => el === document.activeElement))
  assert.equal(await artist.inputValue(), defaultColor)
  await artist.fill('#445566')
  await panel.getByRole('button', { name: 'Restore default colors' }).click()
  assert.equal(await tagColor(preview('artist')), defaultColor)
  await synced()
  assert.deepEqual(prefs.ui_settings.browser.tagColors, {})
  await page.getByRole('link', { name: /Back to library/ }).click()
  assert.equal(await tagColor(sky), defaultColor)
})

for (const role of ['user', 'manager', 'admin']) {
  test(`Settings navigation and defaults for ${role}`, async (t) => {
    const { origin, page } = await setup(t, layoutViewports[1], 'en')
    let prefs = { ...emptyPrefs, reader_settings: { fit: 'original' } }
    const adminRequests = []
    await page.route('**/api/v1/**', (route) => {
      const req = route.request(),
        path = new URL(req.url()).pathname.slice(7)
      if (path.startsWith('/admin/')) adminRequests.push(path)
      if (path === '/auth/me')
        return route.fulfill({ json: { id: 'u', role, login: 'sam', name: 'Sam Reader' } })
      if (path === '/auth/csrf') return route.fulfill({ json: { csrf_token: 'token' } })
      if (path === '/me/preferences') {
        if (req.method() === 'PUT') {
          const next = req.postDataJSON()
          if (next.row_version !== prefs.row_version)
            return route.fulfill({ status: 409, json: {} })
          prefs = { ...next, row_version: next.row_version + 1 }
        }
        return route.fulfill({ json: prefs })
      }
      return route.fulfill({ json: { items: [], total: 0 } })
    })
    const catalog = origin + '/?q=atlas'
    await page.goto(catalog)
    await openSettings(page, 'Settings')
    await page.waitForURL(origin + '/settings')
    const nav = page.locator('.settings-nav'),
      content = page.locator('.settings-content')
    const groups = ['Personal'],
      tabs = ['Appearance & Language', 'Gallery Display', 'Reader Defaults']
    if (role !== 'user') {
      groups.push('Library & Maintenance')
      tabs.push(
        'Libraries and scans',
        'Thumbnails & Cache',
        'Missing Galleries',
        'Recycle bin',
        'Background jobs',
      )
    }
    if (role === 'admin') {
      groups.push('Administration')
      tabs.push(
        'Users and groups',
        'Tag access policies',
        'Backup & Restore',
        'Plugins',
        'System & TLS',
      )
    }
    await nav.waitFor()
    assert.deepEqual(await nav.getByRole('heading').allTextContents(), groups)
    assert.deepEqual(await nav.getByRole('button').allTextContents(), tabs)
    assert.equal(
      await nav.getByRole('button', { pressed: true }).textContent(),
      role === 'user' ? tabs[0] : tabs[3],
    )
    const picker = nav.getByRole('combobox', { name: 'Settings' })
    assert.equal(await picker.count(), 0)
    await assertNoHorizontalOverflow(page)
    await page.setViewportSize(layoutViewports[0])
    await assertNoHorizontalOverflow(page)
    const autoSave = content.getByRole('checkbox', { name: 'Auto-save metadata' })
    if (role !== 'user') {
      assert.equal(await nav.getByRole('button').count(), 0)
      assert.deepEqual(
        await picker.locator('optgroup').evaluateAll((els) => els.map((el) => el.label)),
        groups,
      )
      assert.deepEqual(await picker.locator('option').allTextContents(), tabs)
      assert.equal(await picker.inputValue(), 'libraries')
      await picker.selectOption('general')
      await page.waitForURL(origin + '/settings?tab=general')
      assert.equal(await autoSave.isChecked(), false)
      await assertNoHorizontalOverflow(page)
      await page.setViewportSize(layoutViewports[1])
      assert.equal(await nav.getByRole('button', { pressed: true }).textContent(), tabs[0])
      await page.getByRole('link', { name: 'Back to library' }).click()
      await page.waitForURL(catalog)
      if (role === 'manager') assert.deepEqual(adminRequests, [])
      return
    }
    assert.equal(await picker.count(), 0)
    assert.deepEqual(await nav.getByRole('button').allTextContents(), tabs)
    await content.getByText('Username: sam').waitFor()
    assert.equal(await autoSave.count(), 0)
    await content.getByLabel('Theme').waitFor()
    await content.getByLabel('Interface language').waitFor()
    await nav.getByRole('button', { name: tabs[1] }).click()
    await checkResponsiveLayout(page)
    await content.getByLabel('Gallery view').selectOption('compact')
    await content.getByLabel('Grid columns').selectOption('6')
    await content.getByLabel('Galleries per page').selectOption('48')
    await content.getByLabel('Tag priority').fill(':OTHER:, artist, other')
    await page.waitForFunction(() => {
      const cache = JSON.parse(localStorage.getItem('nitold.browser.u'))
      return cache.settings.priority.join() === 'other,artist' && !cache.pending.length
    })
    const browser = prefs.ui_settings.browser
    assert.deepEqual(
      [browser.viewMode, browser.columns, browser.perPage, browser.priority],
      ['compact', 6, 48, ['other', 'artist']],
    )
    await nav.getByRole('button', { name: tabs[2] }).click()
    const global = page.getByRole('region', { name: 'Global Account Defaults' })
    const device = page.getByRole('region', { name: 'This Device Defaults' })
    const preload = global.getByRole('spinbutton', { name: 'Preload pages' })
    assert.equal(await preload.inputValue(), '4')
    await preload.fill('-1')
    await global.getByRole('alert').waitFor()
    await global.getByRole('button', { name: 'Save as global defaults' }).click()
    await global.getByText('Defaults synced').waitFor()
    assert.equal(prefs.reader_settings.preload_pages, 4)
    await preload.fill('6')
    assert.equal(await global.getByLabel('Page scaling').inputValue(), 'original')
    await checkResponsiveLayout(page)
    await global.getByLabel('Reading mode').selectOption('double')
    await global.getByRole('button', { name: 'Save as global defaults' }).click()
    await global.getByRole('status').getByText('Defaults synced').waitFor()
    assert.equal(prefs.reader_settings.mode, 'double')
    assert.deepEqual(prefs.ui_settings.browser, browser)
    const version = prefs.row_version
    const disclosure = device.locator('details.device-defaults-disclosure')
    assert.equal(await disclosure.evaluate((el) => el.open), false)
    assert.ok(await device.getByLabel('Keep reading progress in this browser only').isVisible())
    assert.ok(await device.getByRole('button', { name: 'Clear local progress (0)' }).isVisible())
    await disclosure.locator('summary').click()
    await device.getByLabel('Reading mode').selectOption('webtoon')
    await device.getByLabel('Maximum reading width').selectOption('800px')
    await device.getByRole('button', { name: 'Save for this device' }).click()
    await device.getByText('Device defaults active').waitFor()
    const cookie = (await page.context().cookies()).find((c) => c.name === 'nitold_reader_device')
    assert.equal(JSON.parse(decodeURIComponent(cookie.value)).webtoon_width, '800px')
    await page.reload()
    assert.equal(await global.getByLabel('Reading mode').inputValue(), 'double')
    assert.equal(await preload.inputValue(), '6')
    assert.equal(await disclosure.evaluate((el) => el.open), true)
    assert.equal(await device.getByLabel('Reading mode').inputValue(), 'webtoon')
    await device.getByRole('button', { name: 'Clear device defaults' }).click()
    assert.equal(await disclosure.evaluate((el) => el.open), false)
    await disclosure.locator('summary').click()
    assert.equal(await device.getByLabel('Reading mode').inputValue(), 'double')
    assert.ok(!(await page.context().cookies()).some((c) => c.name === 'nitold_reader_device'))
    assert.equal(prefs.row_version, version)
    await page.goBack()
    assert.equal(page.url(), catalog)
    await page.goto(origin + '/admin?tab=system')
    await page.waitForURL(origin + '/settings?tab=system')
    await content.getByRole('heading', { name: tabs[0] }).waitFor()
    assert.deepEqual(adminRequests, [])
  })
}

test('Settings preserves catalog history, isolates directory errors and confirms permission changes', async (t) => {
  const { page, origin } = await setup(t, { width: 1280, height: 800 }, 'en')
  const lib = { id: 'lib', name: 'Main shelf', grants: [{ id: 'grant', user_id: 'reader' }] }
  const person = {
    id: 'reader',
    login: 'sam',
    name: 'Sam Reader',
    role: 'user',
    status: 'active',
    groups: [],
  }
  const job = {
    id: 'older',
    kind: 'plugin.batch',
    library_id: 'lib',
    status: 'succeeded',
    progress: 1,
    attempt: 1,
    max_attempts: 1,
    created_at: '2026-01-01T00:00:00Z',
  }
  let offline = true,
    recent = false
  const writes = [],
    release = Promise.withResolvers()
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.slice(7)
    const json = (json) => route.fulfill({ json }),
      items = (...items) => json({ items })
    switch (`${req.method()} ${path}`) {
      case 'GET /auth/me':
        return json({ id: 'boss', role: 'admin' })
      case 'POST /auth/csrf':
        return json({ csrf_token: 'token' })
      case 'GET /me/preferences':
        return json(emptyPrefs)
      case 'GET /archives':
        return json({ items: [], total: 0 })
      case 'GET /libraries':
      case 'GET /admin/libraries':
        return items(lib)
      case 'GET /admin/users':
        return offline ? route.fulfill({ status: 503, json: {} }) : items(person)
      case 'GET /jobs':
        return recent ? items(job) : items()
      case 'GET /jobs/older':
        return json(job)
      case 'PATCH /admin/users/reader/role':
        writes.push(path)
        await release.promise
        person.role = req.postDataJSON().role
        return json(person)
      case 'PATCH /admin/users/reader/disable': {
        const retry = writes.includes(path)
        writes.push(path)
        if (!retry) return route.fulfill({ status: 403, json: { code: 'forbidden' } })
        person.status = 'disabled'
        return route.fulfill({ status: 204 })
      }
      case 'DELETE /admin/libraries/lib/grants/grant':
        writes.push(path)
        lib.grants = []
        return route.fulfill({ status: 204 })
      default:
        return items()
    }
  })
  const catalog = origin + '/?q=atlas&library_id=lib',
    button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  await page.goto(catalog)
  await page.locator('.empty h2').waitFor()
  assert.equal(await page.locator('.pager-bottom').count(), 0)
  assert.equal(await page.getByRole('link', { name: 'Settings', exact: true }).count(), 0)
  await openSettings(page, 'Settings')
  const history = await page.evaluate(() => window.history.length)
  const details = page.locator('details').filter({ hasText: 'Library permissions' })
  await button('Scan now').waitFor()
  assert.ok(await button('Background scan').isEnabled())
  assert.equal(await page.getByRole('alert').count(), 0)
  await details.locator('summary').click()
  await details.getByRole('alert').waitFor()
  offline = false
  await button('Retry', details).click()
  const dialog = page.getByRole('dialog')
  await button('Revoke access').click()
  await dialog.getByText('Main shelf · User · sam').waitFor()
  assert.equal(writes.length, 0)
  await button('Confirm', dialog).click()
  await details.getByText('Library permissions (0)').waitFor()
  await button('Users and groups').click()
  const filter = page.getByLabel('Filter users'),
    role = page.locator('select[aria-label="Role for sam"]')
  await filter.fill('absent')
  assert.equal(await role.count(), 0)
  await filter.fill('READER')
  await role.selectOption('manager')
  await dialog.getByText('User → Manager').waitFor()
  assert.equal(await role.inputValue(), 'user')
  assert.equal(writes.length, 1)
  await button('Cancel', dialog).click()
  await role.selectOption('manager')
  await button('Confirm', dialog).click()
  const toast = page.locator('.console-toast')
  await toast.getByText('Working, please wait…').waitFor()
  const animation = () =>
    toast.locator('.pulse').evaluate((el) => getComputedStyle(el).animationName)
  assert.equal(await animation(), 'pulse')
  await page.emulateMedia({ reducedMotion: 'reduce' })
  assert.equal(await animation(), 'none')
  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight))
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 600 })
    assert.ok(
      await toast.evaluate((el) => {
        const r = el.getBoundingClientRect()
        return (
          getComputedStyle(el).position === 'fixed' &&
          r.bottom <= innerHeight &&
          r.top >= 0 &&
          (innerWidth > 600 || Math.abs(r.x + r.width / 2 - innerWidth / 2) < 1)
        )
      }),
    )
  }
  release.resolve()
  await toast.getByText('Changes saved').waitFor()
  assert.equal(await role.inputValue(), 'manager')
  await button('Close', toast).click()
  await toast.locator('.toast-item').waitFor({ state: 'detached' })
  await button('Disable').click()
  await dialog.getByText('Disable sam?').waitFor()
  assert.equal(writes.length, 2)
  await button('Confirm', dialog).click()
  await toast.getByRole('alert').waitFor()
  await button('Close', toast).click()
  await toast.getByRole('alert').waitFor({ state: 'detached' })
  await button('Disable').click()
  await button('Confirm', dialog).click()
  await toast.getByText('Changes saved').waitFor()
  assert.ok(await button('Disable').isDisabled())
  assert.equal(writes.length, 4)
  await button('Background jobs').click()
  await Promise.all([
    page.waitForResponse((r) => {
      const url = new URL(r.url())
      return url.pathname === '/api/v1/jobs' && url.searchParams.get('library_id') === 'lib'
    }),
    page.getByRole('combobox', { name: 'Library', exact: true }).selectOption('lib'),
  ])
  const back = page.getByRole('link', { name: /Back to library/ })
  assert.equal(await back.getAttribute('href'), new URL(catalog).pathname + new URL(catalog).search)
  assert.equal(await page.evaluate(() => window.history.length), history)
  await page.goBack()
  assert.equal(page.url(), catalog)
  await page.goForward()
  await back.click()
  assert.equal(page.url(), catalog)
  for (recent of [false, true]) {
    // Simulate restoring a legacy history entry, including its real catalog return state.
    await openSettings(page, 'Settings')
    await page.evaluate(() =>
      history.replaceState(history.state, '', '/admin?tab=jobs&job=older#monitor'),
    )
    await page.reload()
    await page.waitForURL(origin + '/settings?tab=jobs&job=older#monitor')
    assert.equal(await back.getAttribute('href'), '/?q=atlas&library_id=lib')
    await page
      .locator('.job-header')
      .getByText(/Main shelf ·/)
      .waitFor()
    await page.locator('.scan-report').getByText('Batch plugin run · Succeeded').waitFor()
    assert.ok(
      await page.locator('.job-header button').evaluate((el) => el === document.activeElement),
    )
    assert.equal(await page.locator('.job-item').count(), 1)
    await page.goBack()
    assert.equal(page.url(), catalog)
  }
})

const pluginJobFixture = {
  id: '1804d23d-5dae-49f1-8c00-a1a28a520001',
  kind: 'plugin.batch',
  status: 'running',
  progress: 0,
  attempt: 1,
  max_attempts: 1,
  cancel_requested: false,
  created_at: '2026-01-01T00:00:00Z',
}

async function pluginJobRoutes(page, fixture) {
  const base = '/jobs/' + fixture.job.id
  await page.route('**/api/v1/**', (route) => {
    const url = new URL(route.request().url()),
      path = url.pathname.slice(7)
    const json = (json, status = 200) => route.fulfill({ json, status })
    switch (path) {
      case '/auth/me':
        return json({ id: 'u', role: 'manager' })
      case '/me/preferences':
        return json(emptyPrefs)
      case '/jobs':
        return json({ items: [fixture.job, ...(fixture.otherJobs ?? [])] })
      case base:
        fixture.jobReads++
        return json(fixture.job)
      case base + '/events':
        fixture.streamReads++
        return route.continue()
      case '/plugins/runs':
        fixture.runReads++
        assert.equal(route.request().method(), 'GET')
        assert.deepEqual(Object.fromEntries(url.searchParams), {
          job_id: fixture.job.id,
          limit: '200',
        })
        return fixture.denied ? json({ code: 'forbidden' }, 403) : json({ items: fixture.runs })
      default:
        return json({ items: [] })
    }
  })
}

test('Jobs shows live and reopened batch plugin runs from the authorized endpoint', async (t) => {
  const id = pluginJobFixture.id,
    other = '1804d23d-5dae-49f1-8c00-a1a28a520002',
    title = 'Night Atlas ' + 'stars'.repeat(36)
  const markup = '<img src="/fixture-not-an-image">',
    unscoped = 'fixture log for another job',
    streamOnly = 'fixture log from stream only',
    filtered = 'fixture field not displayed'
  const preview = {
    id: 'preview-run',
    job_id: id,
    archive_id: 'atlas',
    archive_title: title,
    status: 'running',
    apply_status: 'none',
    logs: [
      {
        level: 'info',
        message: markup,
        fields: {
          candidates: 2,
          cached: false,
          authorization: filtered,
          nested: { value: filtered },
        },
      },
    ],
  }
  const unrelated = { ...preview, id: 'unrelated', job_id: other, archive_title: unscoped }
  const fixture = {
    job: { ...pluginJobFixture },
    otherJobs: [{ ...pluginJobFixture, id: other }],
    runs: [preview, unrelated, preview],
    runReads: 0,
    streamReads: 0,
    jobReads: 0,
  }
  let stream
  const send = (type, payload) =>
    stream.write(`event: job_event\ndata: ${JSON.stringify({ event_type: type, payload })}\n\n`)
  const events = {
    name: 'test-plugin-job-stream',
    configurePreviewServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url !== `/api/v1/jobs/${id}/events`) return next()
        stream = res
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        for (let i = 0; i < 24; i++) {
          send('plugin.log', { run_id: preview.id, log: { level: 'info', message: streamOnly } })
          send('plugin.progress', { done: 1, total: 3, failed: 0, changed: 1, unchanged: 0 })
        }
      })
    },
  }
  const { page, origin } = await setup(t, layoutViewports[0], 'en', [events])
  await page.clock.install()
  await pluginJobRoutes(page, fixture)
  const url = origin + '/settings?tab=jobs'
  await page.goto(url)
  const rows = page.locator('.job-item'),
    panel = page.locator('.scan-report'),
    runRows = panel.locator('.plugin-job-run'),
    run = runRows.filter({ hasText: title }),
    logs = run.locator('.plugin-logs')
  await rows.nth(1).waitFor()
  assert.equal(fixture.runReads, 0)
  assert.equal(fixture.streamReads, 0)
  const viewRuns = rows.first().getByRole('button', { name: 'View runs', exact: true })
  const viewSize = await controlSize(viewRuns)
  await viewRuns.click()
  assert.deepEqual(
    await controlSize(rows.first().getByRole('button', { name: 'Hide runs', exact: true })),
    viewSize,
  )
  await panel.getByText('Processed 1 / 3 · Failed 0 · With changes 1 · Unchanged 0').waitFor()
  await run.locator('summary').getByText('Running', { exact: true }).waitFor()
  assert.equal(await runRows.count(), 1)
  assert.equal(await logs.count(), 0, 'closed runs should not mount log bodies')
  await run.locator('summary').click()
  await logs.getByRole('listitem').getByText(markup, { exact: false }).waitFor()
  await logs.getByText('INFO', { exact: true }).waitFor()
  await logs.getByText('Candidates: 2', { exact: true }).waitFor()
  assert.doesNotMatch(await logs.innerText(), /candidates=2|cached=false/)
  await logs.locator('summary').click()
  await logs.getByText('candidates=2', { exact: true }).waitFor()
  await logs.getByText('cached=false', { exact: true }).waitFor()
  assert.equal(await logs.locator('img').count(), 0)
  for (const excluded of [unscoped, streamOnly, filtered])
    assert.equal(await panel.getByText(excluded, { exact: false }).count(), 0)
  assert.ok(
    fixture.jobReads <= 2 && fixture.runReads <= 2,
    'events must not trigger a request per step',
  )
  await checkResponsiveLayout(page)

  const complete = {
    ...preview,
    status: 'succeeded',
    apply_status: 'preview',
    patch_diff: { before: { title: 'Old title' }, patch: { title: 'New title' } },
    logs: [{ level: 'info', message: 'Preview created' }],
  }
  const missed = {
    id: 'miss-run',
    job_id: id,
    archive_id: 'no-match',
    archive_title: 'No match fixture',
    status: 'succeeded',
    // Simulate an older successful but empty preview without a changed flag.
    apply_status: 'preview',
    logs: [{ level: 'warn', message: 'No exact match' }],
    patch_diff: { before: {}, patch: {} },
  }
  // The live list updates without another event or losing an open disclosure.
  fixture.runs = [missed, complete]
  const cancelSize = await controlSize(
    panel.getByRole('button', { name: 'Cancel job', exact: true }),
  )
  fixture.job.cancel_requested = true
  await page.clock.fastForward(5100)
  const requested = panel.getByRole('button', { name: 'Cancellation requested', exact: true })
  assert.deepEqual(await controlSize(requested), cancelSize)
  assert.ok(await requested.isDisabled())
  await logs.getByText('Preview created').waitFor()
  await run.locator('summary').getByText('Preview', { exact: true }).waitFor()
  await run.getByText('New title').waitFor()
  const failed = {
    id: 'failed-run',
    job_id: id,
    archive_id: 'old-archive-id',
    status: 'failed',
    apply_status: 'none',
    error_code: 'parse_error',
    logs: [
      {
        level: 'info',
        message: 'NeoEHentai lookup',
        fields: { stage: 'title', event: 'miss', reason: 'search_warning', candidates: 0 },
      },
      {
        level: 'error',
        message: 'NeoEHentai lookup failed',
        fields: {
          stage: 'cover_hash',
          event: 'error',
          host: 'exhentai.org',
          code: 'invalid_search_results',
          reason: 'links_wrong_host',
          httpStatus: 200,
          igneous: filtered,
        },
      },
    ],
  }
  fixture.runs = [failed, missed, { ...complete, apply_status: 'applied' }]
  fixture.job = {
    ...fixture.job,
    status: 'failed',
    progress: 1,
    result: { done: 3, total: 3, failed: 1, changed: 1, unchanged: 1 },
  }
  stream.write(`event: status\ndata: ${JSON.stringify(fixture.job)}\n\n`)
  await panel.getByText('Processed 3 / 3 · Failed 1 · With changes 1 · Unchanged 1').waitFor()
  await run.getByText('Applied', { exact: true }).waitFor()
  const failure = runRows.filter({ hasText: 'old-archive-id' })
  await failure.locator('summary').click()
  await failure
    .getByRole('alert')
    .filter({ hasText: /result links were invalid/ })
    .waitFor()
  await failure.getByText(/The site flagged the search terms/).waitFor()
  await failure.getByText('Search by cover hash', { exact: true }).waitFor()
  assert.doesNotMatch(await failure.innerText(), /links_wrong_host|httpStatus=200/)
  await failure.locator('.plugin-logs summary').click()
  await failure.getByText('reason=links_wrong_host', { exact: true }).waitFor()
  assert.ok(!(await failure.innerText()).includes(filtered))
  const noMatch = runRows.filter({ hasText: 'No match fixture' })
  await noMatch.locator('summary').getByText('Succeeded', { exact: true }).waitFor()
  await noMatch.locator('summary').getByText('Unchanged', { exact: true }).waitFor()
  assert.equal(await noMatch.locator('summary').getByText('Preview', { exact: true }).count(), 0)
  await noMatch.locator('summary').click()
  await noMatch.getByText('No changes').waitFor()
  await noMatch.getByText('No exact match').waitFor()

  // Reopen via the same link the start dialog gives, without an EventSource.
  const streams = fixture.streamReads
  await page.goto(url + '&job=' + id)
  await run.locator('summary').click()
  await logs.getByText('Preview created').waitFor()
  assert.equal(fixture.streamReads, streams)
  await page.reload()
  await run.locator('summary').click()
  await logs.getByText('Preview created').waitFor()
  assert.equal(fixture.streamReads, streams)

  fixture.denied = true
  await page.clock.fastForward(10_100)
  const alert = panel.getByRole('alert')
  await alert.getByText('You do not have permission to do that.').waitFor()
  assert.equal(await runRows.count(), 0, 'revocation must remove previously rendered details')
  fixture.denied = false
  fixture.runs = [{ ...complete, logs: [] }]
  await alert.getByRole('button', { name: 'Retry' }).click()
  await run.locator('summary').click()
  await run.getByText('No logs available for this run.').waitFor()
  assert.equal(await logs.count(), 0)
})

for (const [locale, dict] of [
  ['zh-CN', zhCN],
  ['ja', ja],
]) {
  test(`Jobs explains cleared legacy plugin records in ${locale}`, async (t) => {
    const { page, origin } = await setup(t, layoutViewports[0], locale)
    const id = pluginJobFixture.id
    const fixture = {
      job: { ...pluginJobFixture, status: 'succeeded', progress: 1, result: { completed: 4 } },
      runs: [],
      runReads: 0,
      streamReads: 0,
      jobReads: 0,
    }
    await pluginJobRoutes(page, fixture)
    await page.goto(origin + '/settings?tab=jobs')
    await page.getByRole('button', { name: dict['jobs.plugin.view'] }).click()
    const panel = page.locator('.scan-report')
    await panel.getByText(dict['jobs.plugin.noRuns']).waitFor()
    await panel.getByText(dict['jobs.plugin.runs'], { exact: true }).waitFor()
    await panel
      .getByText(dict['jobs.plugin.counts'].replace('{{done}}', '4').replace(/{{\w+}}/g, '—'))
      .waitFor()
    await assertNoHorizontalOverflow(page)
    assert.equal(fixture.streamReads, 0)
  })
}
