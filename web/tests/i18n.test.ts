import test, { after, before } from 'node:test'
import assert from 'node:assert/strict'
import { globSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { createServer, type ViteDevServer } from 'vite'
import { matchBrowserLocale, normalizeLocalePreference, resolveLocale } from '../src/i18n/detect.ts'
import { en } from '../src/i18n/locales/en.ts'
import { zhCN } from '../src/i18n/locales/zh-CN.ts'
import { ja } from '../src/i18n/locales/ja.ts'
import type { Translate } from '../src/i18n/types.ts'
import { failureAdvice, runSteps } from '../src/plugins/runLog.ts'

// node --test strips .ts types but cannot load .tsx. Load the public entry
// through the project's Vite transformer, in middleware mode (no HTTP listener).
let vite: ViteDevServer
let i18n: typeof import('../src/i18n/index.tsx')
before(async () => {
  vite = await createServer({
    configFile: false,
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  i18n = (await vite.ssrLoadModule('/src/i18n/index.tsx')) as typeof i18n
})
after(async () => {
  await vite?.close()
})

test('browser matching uses the first supported primary language and defaults to English', () => {
  for (const tag of ['zh', 'zh-CN', 'zh-Hans', 'zh-TW', 'ZH-hAnT-HK'])
    assert.equal(matchBrowserLocale([tag]), 'zh-CN')
  for (const tag of ['ja', 'ja-JP', 'JA-jp']) assert.equal(matchBrowserLocale([tag]), 'ja')
  for (const tags of [['en-US'], ['en-GB'], ['fr-FR'], ['de'], ['ko-KR'], [''], [], undefined])
    assert.equal(matchBrowserLocale(tags), 'en')
  assert.equal(matchBrowserLocale(['de-DE', 'zh-CN']), 'zh-CN')
  assert.equal(matchBrowserLocale(['en-US', 'ja']), 'en')
  assert.equal(matchBrowserLocale(['jargon', 'zhong', 'ja-JP', 'en']), 'ja')
})

test('only exact supported cloud/stored values override the browser, in that order', () => {
  const resolve = (cloudPreference?: string, storedPreference?: string) =>
    resolveLocale({ cloudPreference, storedPreference, browserLanguages: ['zh-TW'] })
  assert.equal(resolve('ja', 'en'), 'ja')
  for (const cloud of ['auto', 'ja-JP', undefined]) assert.equal(resolve(cloud, 'en'), 'en')
  assert.equal(resolve('en', 'auto'), 'en')
  assert.equal(resolve('auto', 'auto'), 'zh-CN')
  assert.equal(resolveLocale({ storedPreference: 'auto', browserLanguages: ['ko-KR'] }), 'en')
  assert.equal(resolve(undefined, 'zh-tw'), 'zh-CN')
  assert.equal(resolveLocale({}), 'en')
  for (const raw of [null, false, {}, 'ja-JP', 'EN', '', 'auto'])
    assert.equal(normalizeLocalePreference(raw), 'auto')
  for (const raw of ['en', 'zh-CN', 'ja']) assert.equal(normalizeLocalePreference(raw), raw)
})

test('dictionaries contain the same nonempty messages and interpolation parameters', () => {
  const params = (s: string) => (s.match(/{{\w+}}/g) ?? []).sort()
  for (const dict of [ja, zhCN]) {
    assert.deepEqual(Object.keys(dict).sort(), Object.keys(en).sort())
    for (const key of Object.keys(en) as (keyof typeof en)[]) {
      assert.ok(dict[key].trim(), key)
      assert.deepEqual(params(dict[key]), params(en[key]), key)
    }
  }
})

test('archive action labels match the shared glossary in every locale', () => {
  const labels = (key: keyof typeof en) => [en[key], zhCN[key], ja[key]]
  assert.deepEqual(labels('common.delete'), ['Delete', '删除', '削除'])
  assert.deepEqual(labels('common.deletePermanently'), [
    'Delete permanently ({{count}})',
    '永久删除（{{count}}）',
    '完全に削除（{{count}}）',
  ])
  assert.deepEqual(labels('trash.emptyBin'), ['Empty', '清空', '空にする'])
  assert.deepEqual(labels('trash.restore'), ['Restore', '恢复', '復元'])
  assert.deepEqual(labels('gallery.download'), ['Download', '下载', 'ダウンロード'])
  assert.deepEqual(labels('plugin.run.short'), ['Plugin', '插件', 'プラグイン'])
  assert.deepEqual(labels('common.run'), ['Run', '运行', '実行'])
})

test('Han text in src is confined to locale dictionaries', () => {
  const src = new URL('../src/', import.meta.url)
  const files = globSync('**/*', { cwd: src, exclude: ['i18n/locales/**'], withFileTypes: true })
  for (const file of files.filter((entry) => entry.isFile())) {
    const path = join(file.parentPath, file.name)
    assert.doesNotMatch(readFileSync(path, 'utf8'), /\p{Script=Han}/u, path)
  }
})

test('translate interpolates literal values and uses English for missing translations', async () => {
  assert.equal(i18n.translate('ja', 'reader.tile', { page: 2, tile: 3 }), '2 ページ・タイル 3')
  assert.equal(i18n.translate('en', 'browser.read', { title: '$& {{title}}' }), 'Read $& {{title}}')
  const { ja: runtimeJa } = await vite.ssrLoadModule('/src/i18n/locales/ja.ts')
  const saved = runtimeJa['reader.page']
  try {
    delete runtimeJa['reader.page']
    assert.equal(i18n.translate('ja', 'reader.page', { page: 4 }), 'Page 4')
  } finally {
    runtimeJa['reader.page'] = saved
  }
})

test('run steps retain conditions, translate results and prefer specific page diagnostics in each locale', () => {
  for (const locale of ['en', 'zh-CN', 'ja'] as const) {
    const t: Translate = (key, params) => i18n.translate(locale, key, params)
    const lookup = { level: 'info', message: 'NeoEHentai lookup' } as const
    const steps = runSteps(t, [
      {
        ...lookup,
        fields: {
          stage: 'title',
          event: 'start',
          host: 'exhentai.org',
          languageFiltered: true,
          expunged: false,
        },
      },
      {
        ...lookup,
        fields: { stage: 'title', event: 'miss', reason: 'search_warning', candidates: 0 },
      },
      { ...lookup, fields: { stage: 'title', event: 'fallback', reason: 'without_language' } },
      { ...lookup, fields: { stage: 'cover_hash', event: 'start' } },
      {
        level: 'warn',
        message: 'Custom plugin message',
        fields: { stage: 'title', event: 'hit', other: 'raw data' },
      },
    ])
    assert.equal(steps.length, 4)
    assert.equal(steps[0].text, `${t('step.title')} · ${t('step.warning')}`)
    assert.equal(
      steps[0].detail,
      ['ExHentai', t('step.language'), t('step.normal'), t('step.candidates', { count: 0 })].join(
        ' · ',
      ),
    )
    assert.ok(steps[1].text.includes(t('step.relax')))
    assert.equal(steps[2].badge, t('step.start'))
    assert.equal(steps[3].badge, t('step.warn'))
    assert.equal(steps[3].text, 'Custom plugin message')
    assert.doesNotMatch(JSON.stringify(steps), /raw data|NeoEHentai lookup|languageFiltered/)
    for (const [reason, key] of [
      ['missing_search_form', 'failure.form'],
      ['links_wrong_host', 'failure.links'],
      ['cloudflare_challenge', 'failure.challenge'],
      ['parse_exception', 'failure.parser'],
      ['unfiltered_empty', 'failure.noResults'],
    ] as const) {
      assert.equal(
        failureAdvice(
          t,
          [
            {
              level: 'error',
              message: 'NeoEHentai lookup failed',
              fields: { code: 'invalid_search_results', pageKind: reason },
            },
          ],
          'parse_error',
        ),
        t(key),
      )
    }
    for (const code of [
      'invalid_search_results',
      'invalid_search_response',
      'authentication_required',
      'access_denied',
      'rate_limited',
      'network_timeout',
      'network_error',
      'query_too_long',
      'api_error',
      'gallery_error',
      'invalid_gallery_reference',
      'request_denied',
      'bound_request_denied',
      'login_unavailable',
    ]) {
      assert.ok(failureAdvice(t, [], code), code)
    }
    assert.equal(failureAdvice(t, [], 'constructor'), undefined)
  }
})

test('API error codes take precedence over status and untranslated server messages', () => {
  const t: Translate = (key, params) => i18n.translate('ja', key, params)
  assert.equal(
    i18n.formatApiError({ code: 'account_disabled', status: 401 }, t),
    ja['errors.account_disabled'],
  )
  assert.equal(i18n.formatApiError({ code: 'other', status: 403 }, t), ja['errors.forbidden'])
  assert.equal(i18n.formatApiError({ status: 502 }, t), t('errors.http', { status: 502 }))
  assert.equal(i18n.formatApiError(new TypeError('Failed to fetch'), t), ja['errors.unknown'])
  assert.equal(i18n.formatApiError(null, t), ja['errors.unknown'])
})

test('saving the locale refetches and re-merges on conflict, at most once', async (ctx) => {
  let reads = 0,
    writes = 0,
    alwaysConflict = false
  const snapshot = () => ({
    ui_settings: { theme: `theme-${reads}`, locale: 'ja' },
    reader_settings: { zoom: reads },
    row_version: reads,
  })
  ctx.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (url === '/api/v1/auth/csrf') return Response.json({ csrf_token: 'csrf' })
    assert.equal(url, '/api/v1/me/preferences')
    if (init.method === 'GET') {
      reads++
      return Response.json(snapshot())
    }
    assert.equal(init.method, 'PUT')
    const body = JSON.parse(String(init.body))
    assert.deepEqual(body, {
      ...snapshot(),
      ui_settings: { ...snapshot().ui_settings, locale: 'auto' },
    })
    writes++
    return writes === 1 || alwaysConflict
      ? Response.json({ code: 'conflict' }, { status: 409 })
      : Response.json(body)
  })
  assert.equal((await i18n.saveCloudLocale('auto')).row_version, 2)
  assert.equal(writes, 2)
  alwaysConflict = true
  await assert.rejects(i18n.saveCloudLocale('auto'), { status: 409 })
  assert.equal(writes, 4)
  assert.equal(reads, 4)
})
