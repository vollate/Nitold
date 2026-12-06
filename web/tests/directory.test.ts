import test from 'node:test'
import assert from 'node:assert/strict'
import { targetOptions, textFilter } from '../src/console/directory.ts'

const labels = [
  {
    id: 1,
    namespace_id: 3,
    namespace: 'artist',
    name: 'Atlas',
    normalized_key: 'artist:atlas',
    is_system: false,
  },
  {
    id: 2,
    namespace_id: 3,
    namespace: 'artist',
    name: 'Sky',
    normalized_key: 'artist:sky',
    is_system: false,
  },
  {
    id: 3,
    namespace_id: 1,
    namespace: '',
    name: 'untag',
    normalized_key: ':untag',
    is_system: true,
  },
]

test('target search matches canonical labels and unique namespace names independently', () => {
  const unnamed = '(no namespace)'
  assert.deepEqual(targetOptions(labels, '  ', unnamed), {
    tags: labels,
    namespaces: [
      [3, 'artist'],
      [1, unnamed],
    ],
  })
  assert.deepEqual(targetOptions(labels, ' Artist ', unnamed), {
    tags: labels.slice(0, 2),
    namespaces: [[3, 'artist']],
  })
  assert.deepEqual(targetOptions(labels, 'ATLAS', unnamed), { tags: [labels[0]], namespaces: [] })
  assert.deepEqual(targetOptions(labels, 'no namespace', unnamed), {
    tags: [],
    namespaces: [[1, unnamed]],
  })
  assert.deepEqual(targetOptions(labels, 'missing', unnamed), { tags: [], namespaces: [] })
})

test('directory search accepts a partial login or display name without case sensitivity', () => {
  const entry = 'Sam Reader night-owl'
  for (const query of ['', ' SAM ', 'owl', 'read']) assert.ok(textFilter(query)(entry))
  assert.ok(!textFilter('absent')(entry))
})
