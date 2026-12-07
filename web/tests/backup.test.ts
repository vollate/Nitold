import test from 'node:test'
import assert from 'node:assert/strict'
import { admin, ApiError } from '../src/api/client.ts'

test('backup export only includes explicitly selected options', () => {
  assert.equal(
    admin.backupExportUrl({ format: 'lrr', include_personal: false, library_id: '' }),
    '/api/v1/admin/backup/export?format=lrr',
  )
  assert.equal(
    admin.backupExportUrl({ format: 'nitold', include_personal: true, library_id: 'a/b' }),
    '/api/v1/admin/backup/export?format=nitold&include_personal=1&library_id=a%2Fb',
  )
})

test('backup download preserves attachment contents and filename and reports failed exports', async (t) => {
  let response = new Response('{"archives":[]}', {
    headers: { 'Content-Disposition': 'attachment; filename="nightly backup.json"' },
  })
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, '/api/v1/admin/backup/export?format=lrr')
    assert.equal(init.credentials, 'same-origin')
    return response
  })
  const download = () => admin.downloadBackup({ format: 'lrr' })
  const { blob, filename } = await download()
  assert.equal(filename, 'nightly backup.json')
  assert.equal(await blob.text(), '{"archives":[]}')
  response = new Response('{}')
  assert.equal((await download()).filename, 'lrr-backup.json')
  response = Response.json({ code: 'forbidden' }, { status: 403 })
  await assert.rejects(
    download,
    (e) => e instanceof ApiError && e.status === 403 && e.code === 'forbidden',
  )
})
