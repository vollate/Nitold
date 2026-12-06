import test from 'node:test'
import assert from 'node:assert/strict'
import type { MouseEvent } from 'react'
import { backdropClick } from '../src/backdrop.ts'

test('only a physical click on the dialog outside its border box counts as a backdrop click', () => {
  const dialog = { getBoundingClientRect: () => ({ left: 10, top: 20, right: 50, bottom: 60 }) }
  const click = (clientX: number, clientY: number, detail = 1, target = dialog) =>
    backdropClick({
      currentTarget: dialog,
      target,
      clientX,
      clientY,
      detail,
    } as unknown as MouseEvent<HTMLDialogElement>)
  for (const [x, y] of [
    [9, 30],
    [50, 30],
    [30, 19],
    [30, 60],
  ])
    assert.ok(click(x, y))
  for (const [x, y] of [
    [10, 20],
    [49, 59],
    [30, 30],
    [0, 0],
  ])
    assert.ok(!click(x, y))
  assert.ok(!click(1, 1, 0))
  assert.ok(!click(1, 1, 1, { ...dialog }))
})
