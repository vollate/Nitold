import test from 'node:test'
import assert from 'node:assert/strict'
import { lastPluginId, pluginChoices, rememberPlugin } from '../src/plugins/lastPlugin.ts'
import type { RunnableConfig, RunnableConfigList } from '../src/api/types.ts'

test('remembered plugin is scoped to the user and storage failures are non-fatal', (t) => {
  const events = new EventTarget()
  const values = new Map<string, string>()
  const storage = {
    getItem: (k: string) => values.get(k) ?? null,
    setItem: (k: string, v: string) => values.set(k, v),
  }
  for (const [key, value] of Object.entries({ window: events, localStorage: storage })) {
    const original = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => {
      if (original) Object.defineProperty(globalThis, key, original)
      else Reflect.deleteProperty(globalThis, key)
    })
  }
  let notified = 0
  events.addEventListener('nitold:last-plugin-change', () => notified++)
  rememberPlugin('alice', 'foo')
  assert.equal(values.get('nitold.lastPluginConfig.alice'), 'foo')
  assert.equal(lastPluginId('bob'), null)
  rememberPlugin('bob', 'bar')
  assert.equal(notified, 2)
  assert.equal(lastPluginId('alice'), 'foo')
  storage.setItem = storage.getItem = () => {
    throw new Error('blocked')
  }
  rememberPlugin('bob', 'foo')
  assert.equal(lastPluginId('bob'), null)
})

test('only eligible remembered configurations can be preselected or run without input', () => {
  const first = { id: 'a', enabled: true } as RunnableConfig
  const last = { id: 'z', enabled: true, library_id: null } as RunnableConfig
  const targets = [{ library_id: 'lib' }]
  const data: RunnableConfigList = {
    runtime: { enabled: true, available: true },
    items: [first, last],
  }
  const choices = (id: string | null = last.id) => pluginChoices(data, targets, id)
  for (const id of [null, 'deleted']) {
    assert.equal(choices(id).preferred, first)
    assert.equal(choices(id).quick, undefined)
  }
  assert.equal(choices().preferred, last)
  assert.equal(choices().quick, last)
  for (const key of ['enabled', 'available'] as const) {
    data.runtime[key] = false
    assert.equal(choices().quick, undefined)
    data.runtime[key] = true
  }
  last.input_schema = { type: 'object', properties: { url: { type: 'string' } }, required: ['url'] }
  assert.equal(choices().preferred, last)
  assert.equal(choices().quick, undefined)
  last.input_schema.required = []
  assert.equal(choices().quick, last)
  for (const invalid of [
    { ...last, enabled: false },
    { ...last, library_id: 'lib' },
    { ...last, types: ['login'] as RunnableConfig['types'] },
  ]) {
    data.items = [first, invalid]
    assert.equal(choices().preferred, first)
    assert.equal(choices().quick, undefined)
  }
  data.items = [first, last]
  targets.push({ library_id: 'other' })
  assert.equal(choices().preferred, last)
  assert.equal(choices().quick, last)
  assert.equal(choices(first.id).quick, first)
})
