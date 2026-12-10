import test from 'node:test'
import assert from 'node:assert/strict'
import { spread, lookahead } from '../src/reader/pages.ts'
import { ProgressWriter } from '../src/reader/sync.ts'
const initial = {
  revision_id: 'r',
  current_page: 3,
  furthest_page: 4,
  read_status: 'in_progress' as const,
  row_version: 12,
}
test('spreads partition a manifest, including isolated covers and trailing single pages', () => {
  for (const double of [false, true])
    for (const offset of [false, true])
      for (let total = 1; total < 10; total++) {
        const seen = []
        for (let p = 1; p <= total;) {
          const s = spread(p, total, double, offset)
          seen.push(...s)
          assert.deepEqual(spread(s.at(-1)!, total, double, offset), s)
          p = s.at(-1)! + 1
        }
        assert.deepEqual(
          seen,
          Array.from({ length: total }, (_, i) => i + 1),
        )
      }
})
test('lookahead bounds forward pages and only includes a previous page when enabled', () => {
  assert.deepEqual(lookahead(4, 5, 12), [6, 7, 8, 9, 3])
  assert.deepEqual(lookahead(4, 5, 12, 0), [])
  assert.deepEqual(lookahead(4, 5, 12, 1), [6, 3])
  assert.deepEqual(lookahead(4, 5, 12, 3), [6, 7, 8, 3])
  assert.deepEqual(lookahead(4, 5, 12, 5), [6, 7, 8, 9, 10, 3])
  assert.deepEqual(lookahead(4, 5, 12, -1), [])
  assert.deepEqual(lookahead(4, 5, 12, 1.5), [6, 7, 8, 9, 3])
  assert.deepEqual(
    lookahead(1, 1, 100, 21),
    Array.from({ length: 20 }, (_, i) => i + 2),
  )
  assert.deepEqual(lookahead(1, 1, 1), [])
  assert.deepEqual(lookahead(3, 4, 5, 5), [5, 2])
  assert.deepEqual(lookahead(4, 5, 5, 5), [3])
})
test('progress is coalesced and serialized; leaving flush uses latest CAS version', async () => {
  const sent = []
  let finish
  const gate = new Promise<void>((r) => (finish = r))
  const w = new ProgressWriter(
    initial,
    async (p, keep) => {
      sent.push([p.current_page, p.row_version, keep])
      await gate
      return { ...initial, ...p, row_version: p.row_version + 1 }
    },
    () => assert.fail(),
    () => {},
    () => assert.fail(),
  )
  w.turn(4)
  w.turn(5)
  const first = w.flush()
  w.turn(10)
  const leaving = w.flush(true)
  finish()
  await Promise.all([first, leaving])
  assert.deepEqual(sent, [
    [5, 12, false],
    [10, 13, true],
  ])
})
test('a progress conflict does not replay turns queued while fetching the cloud position', async () => {
  const gate = Promise.withResolvers<typeof initial>()
  const pages: number[] = []
  const notices: number[] = []
  const writer = new ProgressWriter(
    initial,
    async (p) => {
      pages.push(p.current_page)
      throw { status: 409 }
    },
    () => gate.promise,
    (p, conflict) => {
      if (conflict) notices.push(p.current_page)
    },
    () => assert.fail(),
  )
  writer.turn(5)
  const first = writer.flush()
  writer.turn(6)
  gate.resolve({ ...initial, current_page: 2, row_version: 13 })
  await first
  await writer.flush()
  assert.deepEqual(notices, [2])
  assert.deepEqual(pages, [5])
})

test('409 adopts authoritative progress and future turns use its version', async () => {
  let conflict = true,
    adopted = false
  const w = new ProgressWriter(
    initial,
    async (p) => {
      if (conflict) {
        conflict = false
        throw { status: 409 }
      }
      assert.equal(p.row_version, 15)
      return { ...initial, row_version: 16 }
    },
    async () => ({ ...initial, current_page: 7, row_version: 15 }),
    (p, adopt) => {
      if (adopt) {
        adopted = true
        assert.equal(p.current_page, 7)
      }
    },
    () => assert.fail(),
  )
  w.turn(9)
  await w.flush()
  assert.ok(adopted)
  w.turn(8)
  await w.flush()
})
