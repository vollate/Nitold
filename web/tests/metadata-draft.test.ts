import test from 'node:test'
import assert from 'node:assert/strict'
import {
  editLabel,
  labelKey,
  metadataPatch,
  pruneDraft,
  reconcileDraft,
  type MetadataDraft,
} from '../src/archive/metadataDraft.ts'

const archive = { title: 'Atlas', description: 'Guide' }
const labels = ['artist:sky', ':blue'].map((normalized_key, id) => ({
  id,
  normalized_key,
  namespace: normalized_key.split(':')[0],
  name: normalized_key.split(':')[1],
  is_system: false,
}))
function edit(draft: MetadataDraft, raw: string, add = true) {
  const next = editLabel(labels, draft, raw, add)
  assert.notEqual(typeof next, 'string')
  return next as MetadataDraft
}

test('label keys match ParseLabel and protect system labels', () => {
  assert.equal(labelKey('　ＡＲＴ : Straße　'), 'art:strasse')
  assert.equal(labelKey(' ns:A:B '), 'ns:a:b')
  assert.equal(labelKey('ΟΣ'), ':οσ')
  assert.equal(labelKey(' Blue '), labelKey(' : BLUE '))
  for (const raw of ['untag', ':untag', ' : ＵＮＴＡＧ '])
    assert.equal(editLabel(labels, {}, raw, true), 'system_label_immutable')
  assert.deepEqual(edit({}, 'artist:untag').addLabels, ['artist:untag'])
})

test('existing and staged labels deduplicate; opposite operations cancel', () => {
  const draft = { title: 'New' }
  assert.equal(edit(draft, ' Artist : SKY '), draft)
  assert.equal(edit(draft, 'Blue'), draft)
  const added = edit(draft, ' Red ')
  assert.deepEqual(added.addLabels, ['Red'])
  assert.equal(edit(added, ':red'), added)
  const removed = edit(added, 'blue', false)
  assert.deepEqual(removed.removeLabels, [':blue'])
  const restored = edit(removed, ':BLUE')
  assert.deepEqual(metadataPatch(archive, restored, true).patch, {
    title: 'New',
    add_labels: ['Red'],
  })
  assert.deepEqual(metadataPatch(archive, edit(restored, 'red', false), true).patch, {
    title: 'New',
  })
})

test('plugin refresh retires matching draft values without losing unrelated edits', () => {
  const updated = { ...archive, labels }
  const draft = pruneDraft(updated, {
    title: 'Atlas',
    description: 'Edited',
    addLabels: ['blue', 'Red'],
    removeLabels: ['x:y', 'artist:sky'],
  })
  assert.deepEqual(draft, {
    description: 'Edited',
    addLabels: ['Red'],
    removeLabels: ['artist:sky'],
  })
  assert.equal(pruneDraft(updated, draft), draft)
})

test('a patch includes only changed and visible fields; invalid title stays dirty', () => {
  const draft = {
    title: '  New  ',
    description: '',
    addLabels: ['artist:moon'],
    removeLabels: [':blue'],
  }
  const { patch } = metadataPatch(archive, draft, true)
  assert.deepEqual(patch, {
    title: 'New',
    description: '',
    add_labels: ['artist:moon'],
    remove_labels: [':blue'],
  })
  assert.deepEqual(reconcileDraft(draft, draft, patch), {})
  assert.deepEqual(metadataPatch(archive, { ...archive, description: '' }, false).patch, {})
  assert.equal(metadataPatch(archive, archive, true).dirty, false)
  const invalid = { ...draft, title: '   ' }
  const partial = metadataPatch(archive, invalid, false)
  assert.deepEqual(partial.patch, {
    add_labels: draft.addLabels,
    remove_labels: draft.removeLabels,
  })
  assert.deepEqual(reconcileDraft(invalid, invalid, partial.patch), {
    title: '   ',
    description: '',
  })
  assert.equal(metadataPatch(archive, { title: '' }, true).dirty, true)
})

test('reconciliation preserves later edits and reverses in-flight tag operations that were undone', () => {
  const snapshot = {
    title: 'New',
    description: 'About',
    addLabels: ['Red', 'x:y'],
    removeLabels: [':blue'],
  }
  const { patch } = metadataPatch(archive, snapshot, true)
  const current = {
    ...snapshot,
    title: 'New ',
    addLabels: ['x:y', 'white'],
    removeLabels: ['artist:sky'],
  }
  assert.deepEqual(reconcileDraft(current, snapshot, patch), {
    title: 'New ',
    addLabels: ['white', ':blue'],
    removeLabels: ['artist:sky', ':red'],
  })
  assert.deepEqual(reconcileDraft({ ...snapshot, description: 'More' }, snapshot, patch), {
    description: 'More',
  })
})
