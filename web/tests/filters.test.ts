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

test('autocomplete replaces the whole editing span but only searches up to the caret', () => {
  // before and after must survive replacement; | marks the caret inside the span.
  for (const [before, span, after, prefix] of [
    ['', 'fema big|', '', 'fema big'],
    ['', 'fema| big', '', 'fema'],
    ['', '|fema big', '', ''],
    ['', 'fema big |', '', 'fema big'],
    ['', '-fema big|', '', 'fema big'],
    ['', '-fema big |', '', 'fema big'],
    ['artist:alice ', 'fema big|', '', 'fema big'],
    ['artist:alice ', 'fema big |', '', 'fema big'],
    ['artist:alice ', '|', '', ''],
    ['artist:a, ', 'fema big|', '', 'fema big'],
    ['artist:a, ', '|', '', ''],
    ['new:true OR ', 'artist:al|', '', 'artist:al'],
    ['parody:"touhou project" ', 'fema big|', '', 'fema big'],
    ['artist:a, ', '-parody:"touhou pro|', '', 'parody:touhou pro'],
    ['and (not ', 'big| breasts', ')', 'big'],
    ['-rating:r18  ', 'big breasts|', ',artist:a', 'big breasts'],
    ['"a, (b) \\"c\\""$ ', 'big breasts|', '', 'big breasts'],
    ['', 'artist:| ', '(unrelated)', 'artist:'],
  ]) {
    const q = before + span.replace('|', '') + after
    assert.deepEqual(
      editingTerm(q, before.length + span.indexOf('|')),
      {
        start: before.length,
        end: q.length - after.length,
        negative: span.startsWith('-'),
        prefix,
      },
      before + span + after,
    )
  }
  assert.deepEqual(editingTerm('fema big', -1), editingTerm('fema big', 0))
  assert.deepEqual(editingTerm('artist:a ', 100), editingTerm('artist:a ', 9))
})
