import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { pluginOptions } from '../src/console/pluginOptions.ts'
import { zhCN } from '../src/i18n/locales/zh-CN.ts'
import type { Translate } from '../src/i18n/types.ts'
import {
  accessLevel,
  allDeclaredGrants,
  composeCookie,
  cookieDraft,
  configDefaults,
  loginProviders,
  schemaFields,
} from '../src/console/pluginSchema.ts'

function builtin(name: string) {
  const path = new URL(`../../internal/plugins/builtin/${name}/plugin.json`, import.meta.url)
  return JSON.parse(readFileSync(path, 'utf8'))
}

test('access level follows manifest declarations rather than configured grants', () => {
  for (const [name, expected] of [
    ['eh-login', 'r'],
    ['neo-ehentai', 'rw'],
    ['date-added', 'rw'],
  ]) {
    assert.equal(accessLevel(builtin(name).capabilities), expected)
  }
  assert.equal(
    accessLevel({ 'metadata.write': [], 'labels.write': { namespaces: ['artist'] } }),
    'r',
  )
  assert.equal(accessLevel({ 'labels.write': { remove: true } }), 'rw')
})

test('config defaults include only declared defaults, including falsy values', () => {
  const defaults = { enabled: false, count: 0, title: '', nullable: null, list: [1] }
  assert.deepEqual(
    configDefaults({
      properties: {
        ...Object.fromEntries(Object.entries(defaults).map(([k, v]) => [k, { default: v }])),
        missing: { type: 'boolean' },
        invalid: null,
      },
    }),
    defaults,
  )
  assert.deepEqual(configDefaults({}), {})
})

test('schema fields preserve order, humanize names and keep titles, options and falsy defaults', () => {
  assert.deepEqual(schemaFields(), [])
  assert.deepEqual(
    schemaFields({
      properties: {
        useExhentai: { type: 'boolean', default: false },
        useJapaneseTitle: { type: 'boolean' },
        verifyExhentai: { type: 'boolean' },
        extraCategories: { type: 'integer', default: 0 },
        date_added: { type: 'string', default: '' },
        ratio: { type: 'number', title: 'Scale (%)', description: 'Multiplier' },
        namespace: { enum: ['date_added', 'timestamp'], default: 'date_added' },
        unknown: { type: 'object' },
        invalid: null,
      },
    }),
    [
      { name: 'useExhentai', label: 'Use Exhentai', kind: 'boolean', defaultValue: false },
      { name: 'useJapaneseTitle', label: 'Use Japanese Title', kind: 'boolean' },
      { name: 'verifyExhentai', label: 'Verify Exhentai', kind: 'boolean' },
      { name: 'extraCategories', label: 'Extra Categories', kind: 'integer', defaultValue: 0 },
      { name: 'date_added', label: 'Date Added', kind: 'string', defaultValue: '' },
      { name: 'ratio', label: 'Scale (%)', description: 'Multiplier', kind: 'number' },
      {
        name: 'namespace',
        label: 'Namespace',
        kind: 'enum',
        options: ['date_added', 'timestamp'],
        defaultValue: 'date_added',
      },
    ],
  )
})

test('grant all copies only declared permissions, without aliasing manifest arrays', () => {
  const caps = {
    http: { domains: ['EXAMPLE.com'], methods: ['GET'], other: true },
    'archive.read': ['meta'],
    'metadata.write': ['title'],
    'labels.write': { add: true, remove: false, namespaces: ['', 'artist'] },
    unexpected: true,
  }
  const grants = allDeclaredGrants(caps)
  assert.deepEqual(grants, {
    http: { domains: ['EXAMPLE.com'], methods: ['GET'] },
    'archive.read': ['meta'],
    'metadata.write': ['title'],
    'labels.write': { add: true, remove: false, namespaces: ['', 'artist'] },
  })
  grants.http.domains.pop()
  grants['labels.write'].namespaces.pop()
  assert.equal(caps.http.domains.length, 1)
  assert.equal(caps['labels.write'].namespaces.length, 2)
  assert.deepEqual(allDeclaredGrants({}), {})
})

test('cookie fields retain order, skip empty values and preserve equals signs', () => {
  assert.equal(
    composeCookie([
      ['member', '42'],
      ['optional', ''],
      ['hash', 'abc='],
    ]),
    'member=42; hash=abc=',
  )
})

test('blank cookie drafts skip rotation; partial replacements are rejected', () => {
  assert.equal(cookieDraft([['member', '']], ['member']), undefined)
  assert.throws(
    () => cookieDraft([['member', '42']], ['member', 'hash']),
    (err) => err === 'plugin.incompleteCookie',
  )
  assert.equal(
    cookieDraft(
      [
        ['member', '42'],
        ['hash', 'abc'],
      ],
      ['member', 'hash'],
    ),
    'member=42; hash=abc',
  )
})

const t: Translate = (key, params) => zhCN[key].replace('{{count}}', String(params?.count))
const neo = builtin('neo-ehentai')
const neoFields = schemaFields(neo.configSchema)

test('only compatible global login configurations can be linked, with disabled links identifiable', () => {
  const login = builtin('eh-login')
  const plugins = [login, login, { ...login, id: 'other.login' }, neo].map((manifest, i) => ({
    id: String(i),
    plugin_key: manifest.id,
    manifest,
    version: manifest.version,
  }))
  const configs = plugins.map((plugin, i) => ({
    plugin_id: plugin.id,
    id: 'config-' + i,
    enabled: i !== 1,
    library_id: null,
  }))
  const withLegacy = [{ ...configs[0], id: 'old', library_id: 'one' }, ...configs]
  assert.deepEqual(loginProviders(login, plugins, withLegacy), [])
  assert.deepEqual(loginProviders(builtin('date-added'), plugins, withLegacy), [])
  assert.deepEqual(
    loginProviders(neo, plugins, withLegacy).map((p) => [p.id, p.enabled]),
    [
      ['config-0', true],
      ['config-1', false],
    ],
  )
  assert.deepEqual(loginProviders(neo, plugins, withLegacy.slice(0, 1)), [])
})

test('NeoEHentai summarizes the actual draft while keeping all declared options reachable', () => {
  const defaults = configDefaults(neo.configSchema)
  const groups = pluginOptions(neo.id, neoFields, defaults, t)
  assert.deepEqual(
    groups.map((g) => [g.title, g.summary]),
    [
      ['搜索与匹配', 'E-Hentai'],
      ['封面搜索', '关闭'],
      ['标题与标签', '覆盖标题 · 4 种标签'],
    ],
  )
  assert.deepEqual(
    groups[1].fields.map((f) => f.name),
    ['useCoverSearch'],
  )
  const draft = Object.freeze({
    ...defaults,
    useExhentai: true,
    strictMatch: true,
    useCoverSearch: true,
    allowCoverUpload: true,
    overwriteTitle: false,
    includeRatingTag: true,
    extra: 'unchanged',
  })
  const active = pluginOptions(neo.id, neoFields, draft, t)
  assert.deepEqual(
    active.map((g) => g.summary),
    ['ExHentai · 已自定义', '允许上传缩略图', '保留原标题 · 5 种标签 · 已自定义'],
  )
  assert.deepEqual(
    active.flatMap((g) => g.fields.map((f) => f.name)).sort(),
    Object.keys(neo.configSchema.properties).sort(),
  )
  assert.match(
    active[1].fields.find((f) => f.name === 'allowCoverUpload')!.description!,
    /发送封面缩略图/,
  )
})

test('cover search follows legacy defaults and retains inactive upload preferences', () => {
  const cover = (values: Record<string, unknown>) => pluginOptions(neo.id, neoFields, values, t)[1]
  assert.equal(cover({}).fields[0].value, false)
  assert.equal(cover({ searchByCoverFirst: true }).fields[0].value, true)
  const paused = cover({ useCoverSearch: false, searchByCoverFirst: true, allowCoverUpload: true })
  assert.equal(paused.summary, '关闭 · 保留偏好')
  assert.equal(paused.fields[0].value, false)
  assert.deepEqual(
    paused.fields.slice(1).map((f) => [f.disabled, f.value]),
    [
      [true, true],
      [true, true],
    ],
  )
})

test('short built-in forms are localized while other schemas keep their labels and order', () => {
  const login = builtin('eh-login')
  const date = builtin('date-added')
  for (const [manifest, expected] of [
    [login, ['验证 ExHentai 登录']],
    [date, ['时间标签命名空间', '覆盖已有时间标签']],
  ]) {
    const sections = pluginOptions(manifest.id, schemaFields(manifest.configSchema), {}, t)
    assert.equal(sections.length, 1)
    assert.equal(sections[0].title, undefined)
    assert.deepEqual(
      sections[0].fields.map((f) => f.label),
      expected,
    )
  }
  const fields = schemaFields({
    properties: {
      enabled: { type: 'boolean', title: 'Toggle this' },
      useCoverSearch: { type: 'boolean', title: 'Custom field' },
    },
  })
  for (const id of ['third.party', neo.id])
    assert.deepEqual(pluginOptions(id, fields, {}, t), [
      { fields: fields.map((f) => ({ ...f, value: undefined })) },
    ])
})

test('cookie fields cannot introduce another cookie or header', () => {
  for (const char of [';', '\r', '\n']) {
    assert.throws(
      () => composeCookie([['member', `123${char}extra=value`]]),
      (err) => err === 'plugin.invalidCookieField',
    )
  }
  assert.throws(() => composeCookie([['member; extra', 'value']]))
  assert.throws(() => composeCookie([['optional', '']]))
})
