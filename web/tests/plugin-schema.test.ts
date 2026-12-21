import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import {
  accessLevel,
  allDeclaredGrants,
  composeCookie,
  cookieDraft,
  preferredLogin,
  configDefaults,
  schemaFields,
} from '../src/console/pluginSchema.ts'

test('access level follows manifest declarations rather than configured grants', () => {
  for (const [name, expected] of [
    ['eh-login', 'r'],
    ['neo-ehentai', 'rw'],
    ['date-added', 'rw'],
  ]) {
    const path = new URL(`../../internal/plugins/builtin/${name}/plugin.json`, import.meta.url)
    assert.equal(accessLevel(JSON.parse(readFileSync(path, 'utf8')).capabilities), expected)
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

test('prefer enabled scoped login, then enabled global, never link a disabled provider', () => {
  const first = { id: 'first', enabled: false, library_id: null },
    global = { ...first, id: 'global', enabled: true },
    scoped = { ...global, id: 'local', library_id: 'lib' }
  assert.equal(preferredLogin([first, global, scoped], 'lib'), 'local')
  assert.equal(preferredLogin([first, global], 'lib'), 'global')
  assert.equal(preferredLogin([first], 'lib'), '')
  assert.equal(preferredLogin([], 'lib'), '')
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
