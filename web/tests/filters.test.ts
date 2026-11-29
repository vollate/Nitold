import test from 'node:test'
import assert from 'node:assert/strict'
import { filterTerms, toggleFilter } from '../src/filters.ts'
test('quick filters intersect boolean queries without rewriting quoted or negative terms', () => {
  const toggle = (q: string, t: string) => toggleFilter(filterTerms(q), t)
  assert.equal(
    toggle('artist:a OR title:"OR"', 'favorite:true'),
    '(artist:a OR title:"OR") favorite:true',
  )
  assert.equal(
    toggle('(artist:a OR title:"OR") favorite:true', 'favorite:true'),
    '(artist:a OR title:"OR")',
  )
  assert.equal(toggle('untag AND new:true', 'untag'), 'new:true')
  assert.equal(toggle('title:"two words" -artist:a', 'artist:a'), 'title:"two words" artist:a')
  assert.equal(toggle('NOT (untag OR new:true)', 'untag'), '(NOT (untag OR new:true)) untag')
})
