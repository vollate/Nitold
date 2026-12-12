import assert from 'node:assert/strict'
import test from 'node:test'
import { isReaderEdge, shouldShowBars } from '../src/reader/useReaderDisplay.ts'

test('both reader edges include 56px and use reader-relative coordinates', () => {
  const rect = { top: 100, height: 600 }
  for (const y of [100, 156, 644, 700]) assert.equal(isReaderEdge(y, rect), true)
  for (const y of [99, 157, 400, 643, 701]) assert.equal(isReaderEdge(y, rect), false)
})

test('short readers cap each hot zone at one quarter of the height', () => {
  const rect = { top: 0, height: 120 }
  for (const y of [30, 90]) assert.equal(isReaderEdge(y, rect), true)
  for (const y of [31, 60, 89]) assert.equal(isReaderEdge(y, rect), false)
  assert.equal(isReaderEdge(0, { top: 0, height: 0 }), false)
})

test('normal mode always shows both bars; either fullscreen mode needs an active trigger', () => {
  const idle = { atEdge: false, hovering: false, locked: false }
  assert.equal(shouldShowBars('normal', idle), true)
  for (const mode of ['web-fullscreen', 'native-fullscreen'] as const) {
    assert.equal(shouldShowBars(mode, idle), false)
    for (const trigger of Object.keys(idle)) {
      assert.equal(shouldShowBars(mode, { ...idle, [trigger]: true }), true, `${mode}: ${trigger}`)
    }
    assert.equal(shouldShowBars(mode, { atEdge: true, hovering: true, locked: true }), true)
  }
})
