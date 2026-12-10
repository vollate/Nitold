import { beforeEach, test } from 'node:test'
import assert from 'node:assert/strict'
import {
  clearLocalProgress,
  countLocalProgress,
  isLocalProgressEnabled,
  markLocalReadStatus,
  readAllLocalProgress,
  readLocalProgress,
  setLocalProgressEnabled,
  updateLocalPage,
  subscribeLocalProgress,
  writeLocalProgress,
} from '../src/reader/localProgress.ts'

let storage: Map<string, string>
beforeEach(() => {
  storage = new Map()
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => storage.set(k, v),
      removeItem: (k: string) => storage.delete(k),
    },
  })
  Object.defineProperty(globalThis, 'window', { configurable: true, value: new EventTarget() })
})

test('mode and entries are isolated by account and notify subscribers', () => {
  let changes = 0
  const stop = subscribeLocalProgress(() => changes++)
  setLocalProgressEnabled('a', true)
  assert.equal(storage.get('nitold:local-progress-mode:a'), '1')
  assert.equal(isLocalProgressEnabled('a'), true)
  assert.equal(isLocalProgressEnabled('b'), false)
  updateLocalPage('a', 'book', 'r', 3, 4)
  updateLocalPage('b', 'book', 'r', 4, 4)
  clearLocalProgress('a')
  assert.equal(countLocalProgress('a'), 0)
  assert.equal(readLocalProgress('a', 'book'), null)
  assert.equal(readLocalProgress('b', 'book')?.current_page, 4)
  assert.equal(isLocalProgressEnabled('a'), true)
  setLocalProgressEnabled('a', false)
  assert.ok(!storage.has('nitold:local-progress-mode:a'))
  assert.equal(changes, 5)
  stop()
  clearLocalProgress('b')
  assert.equal(changes, 5)
})

test('turns clamp position, keep the high water mark and mark the last page read', () => {
  const turn = (p: number) => updateLocalPage('a', 'book', 'r', p, 5)
  assert.equal(turn(-3).current_page, 1)
  const last = turn(9)
  assert.equal(last.current_page, 5)
  assert.equal(last.read_status, 'read')
  const back = turn(3)
  assert.equal(back.furthest_page, 5)
  assert.equal(back.read_status, 'in_progress')
  for (const status of ['read', 'unread'] as const) {
    const entry = markLocalReadStatus('a', 'book', 'r', status, 5)
    assert.equal(entry.current_page, 3)
    assert.equal(entry.furthest_page, 5)
    assert.equal(entry.read_status, status)
    assert.deepEqual(readLocalProgress('a', 'book'), entry)
  }
})

test('invalid JSON and malformed entries do not mask subsequent writes', () => {
  for (const raw of ['{', 'null', '[]', '{"bad": {"current_page": false}}']) {
    storage.set('nitold:local-progress:a', raw)
    assert.equal(countLocalProgress('a'), 0)
    assert.equal(readLocalProgress('a', 'toString'), null)
    updateLocalPage('a', 'book', 'r', 3, 3)
    assert.equal(countLocalProgress('a'), 1)
  }
})

test('overflow evicts by timestamp rather than insertion order', () => {
  const entry = updateLocalPage('a', 'book', 'r', 1, 5)
  storage.set(
    'nitold:local-progress:a',
    JSON.stringify(
      Object.fromEntries(
        Array.from({ length: 5000 }, (_, i) => [`book${i}`, { ...entry, updated_at: 5000 - i }]),
      ),
    ),
  )
  writeLocalProgress('a', 'new', entry)
  const entries = readAllLocalProgress('a')
  assert.equal(Object.keys(entries).length, 5000)
  assert.equal(entries.book4999, undefined)
  assert.ok(entries.book0 && entries.new)
})

test('blocked storage does not silently switch the session to cloud mode', () => {
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    get: () => {
      throw new Error('blocked')
    },
  })
  setLocalProgressEnabled('private', true)
  assert.ok(isLocalProgressEnabled('private'))
  const entry = updateLocalPage('private', 'book', 'r', 2, 10)
  assert.deepEqual(readLocalProgress('private', 'book'), entry)
  clearLocalProgress('private')
  assert.equal(countLocalProgress('private'), 0)
})
