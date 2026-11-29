// Run against the production bundle with a local Chromium. Routes are fixtures;
// this checks the browser's network contract, not server ACL enforcement.
import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { chromium } from 'playwright-core'
import { preview } from 'vite'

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
  const page = await browser.newPage({ viewport, locale })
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

async function checkRenameLayout(page) {
  const initial = page.viewportSize()
  for (const viewport of [
    { width: 390, height: 844 },
    { width: 1280, height: 900 },
  ]) {
    await page.setViewportSize(viewport)
    await assertNoHorizontalOverflow(page)
  }
  await page.setViewportSize(initial)
}

const emptyPrefs = { reader_settings: {}, ui_settings: {}, row_version: 0 }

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
  let version = 7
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
  await page.getByLabel('添加标签').fill('artist:alice')
  await page.getByRole('button', { name: '添加', exact: true }).click()
  await page.getByText('artist:alice', { exact: false }).first().waitFor()
  assert.equal(await page.getByText(':untag', { exact: true }).count(), 0)
  assert.deepEqual(writes.at(-1), { add_labels: ['artist:alice'] })
  await page.getByRole('button', { name: '关闭 ×' }).click()
  await page.getByRole('link', { name: '← 书库' }).click()
  const card = page.getByRole('article')
  await card.getByRole('button', { name: '重命名「星图」' }).click()
  await card.getByLabel('标题').fill('新星图')
  await checkRenameLayout(page)
  await card.getByRole('button', { name: '保存', exact: true }).click()
  await card.getByRole('link', { name: '新星图', exact: true }).waitFor()
  assert.deepEqual(writes.at(-1), { title: '新星图' })
  await page.getByRole('link', { name: '控制台' }).click()
  await page.getByRole('button', { name: '触发扫描' }).click()
  await page.getByText('扫描摘要').waitFor()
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
    await checkRenameLayout(page)
    await row.getByRole('button', { name: '保存', exact: true }).click()
    await page.getByRole('listitem').getByText(newName, { exact: true }).waitFor()
    assert.deepEqual(written.at(-1), ['PATCH', path, { name: newName }])
  }
  await page.getByRole('button', { name: '生成 7 天邀请码' }).click()
  assert.equal(await page.getByLabel('邀请码（仅本次显示）').inputValue(), 'generated-token')
  await page.getByRole('button', { name: '标签访问控制' }).click()
  await page.getByRole('button', { name: '全局限制 :untag' }).click()
  await page.getByText('全部书库 / :untag', { exact: true }).waitFor()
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
    page_count: 2,
    is_favorite: false,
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
    ],
  }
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
        json = prefs = { ...req.postDataJSON(), row_version: 4 }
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
        const normal = await strip.locator('.strip-page:not(.strip-tiled)').boundingBox()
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
    await fit.selectOption('height')
  })
  await page.getByRole('button', { name: '保存为阅读默认值' }).click()
  await page.getByText('默认设置已同步').waitFor()
  assert.deepEqual(
    prefWrites.map((p) => [p.row_version, p.ui_settings]),
    [
      [2, { locale: 'zh-CN', theme: 'dark' }],
      [3, { locale: 'ja', theme: 'dark' }],
    ],
  )
  assert.deepEqual(prefs.reader_settings, {
    mode: 'webtoon',
    preset: 'desktop',
    other: 'keep',
    direction: 'rtl',
    fit: 'height',
  })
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
    }
  page.on('pageerror', (e) => errors.push(e.message))
  let upload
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
      case 'GET /admin/libraries':
        json = { items: [lib] }
        break
      case 'POST /libraries/lib/scan-jobs':
        json = { job }
        break
      case 'GET /jobs/job/events':
        return route.fulfill({
          contentType: 'text/event-stream',
          body: 'id: 1\nevent: scan.progress\ndata: {"payload":{"done":2,"total":5,"created":2}}\n\n',
        })
      case 'GET /jobs/job':
        json = job
        break
      case 'POST /jobs/job/cancel':
        job.status = 'cancelled'
        job.cancel_requested = true
        json = job
        break
      case 'GET /jobs':
        json = { items: [job] }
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
  await page.getByText(/发现 5 · 新增 2/).waitFor()
  assert.equal(await page.getByLabel('后台任务进度').getAttribute('value'), '0.4')
  await page.getByRole('button', { name: '取消任务' }).click()
  await page.getByText('书库扫描 · 已取消').waitFor()
  await page.getByRole('button', { name: '后台任务', exact: true }).click()
  await page.getByRole('button', { name: '查看进度' }).waitFor()
  await page.getByRole('button', { name: 'LANraragi 导入' }).click()
  await page.getByLabel('目标书库').selectOption('lib')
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
  await page.getByRole('button', { name: '待读', exact: true }).click()
  await page.getByText('已加入', { exact: true }).waitFor()
  await page.getByRole('button', { name: '分类 ▸', exact: true }).click()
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
  await checkRenameLayout(page)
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
  for (const [index, flag] of ['🌐', '🇺🇸', '🇨🇳', '🇯🇵'].entries())
    assert.ok(options[index].startsWith(flag + ' '))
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
    await page.goto(origin + '/register')
    await assertSwitcherFits(select)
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
  const stored = () => page.evaluate(() => localStorage.getItem('qi.locale'))
  const heading = (lang, name) =>
    page.locator(`html[lang="${lang}"]`).getByRole('heading', { name, exact: true }).waitFor()
  const isPut = (req) => req.method() === 'PUT' && req.url() === origin + '/api/v1/me/preferences'
  await page.goto(origin + '/login')
  await page.getByLabel('Interface language').selectOption('en')
  assert.equal(await stored(), 'en')
  await page.goto(origin)
  await heading('zh-CN', '书库浏览') // cloud wins over local en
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
        return route.fulfill({ json: { items: [] } })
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
  await click('Save')
  await panel.getByRole('heading', { name: 'New name' }).waitFor()
  assert.deepEqual(patches, [{ name: 'New name', root_path: 'new', default_label_visible: false }])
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
