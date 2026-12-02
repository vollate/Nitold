import test from 'node:test'
import assert from 'node:assert/strict'
import { editingTerm, filterTerms, toggleFilter } from '../src/filters.ts'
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
  assert.deepEqual(filterTerms('artist:a, -"parody:a, b"$, -(x,y)'), [
    'artist:a',
    '-"parody:a, b"$',
    '-(x,y)',
  ])
  const q = 'a,-parody:"two words",b'
  assert.deepEqual(editingTerm(q, q.indexOf('ords')), {
    start: 2,
    end: q.lastIndexOf(','),
    negative: true,
    prefix: 'parody:two w',
  })
  assert.equal(toggle('untag AND new:true', 'untag'), 'new:true')
  assert.equal(toggle('title:"two words" -artist:a', 'artist:a'), 'title:"two words" artist:a')
  assert.equal(toggle('NOT (untag OR new:true)', 'untag'), '(NOT (untag OR new:true)) untag')
})
