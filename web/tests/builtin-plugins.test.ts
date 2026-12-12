import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import login from '../../internal/plugins/builtin/eh-login/index.js'
import neo from '../../internal/plugins/builtin/neo-ehentai/index.js'
import dateAdded from '../../internal/plugins/builtin/date-added/index.js'

// Use the trusted harness implementation, not a DOM library with richer selectors.
const harness = readFileSync(new URL('../../internal/plugins/harness.js', import.meta.url), 'utf8')
const parser = harness.slice(
  harness.indexOf('const entities ='),
  harness.indexOf('const archive ='),
)
const parse = Function(`${parser}\nreturn parseHTML;`)()
const api = 'https://api.e-hentai.org/api.php'
const gallery = {
  title: 'English &amp; Title',
  title_jpn: '日本語 &#x26; 名',
  tags: ['artist:Alice', 'ARTIST:alice', 'plain', 'other:a:b', 'unknown:no'],
  category: 'Manga',
  posted: '1234',
  uploader: 'Example',
  rating: '4.5',
}
const good = { gmetadata: [gallery] }
const thumb = { bytes: new Uint8Array([97, 98, 99]), mime: 'image/webp' }
function response(body: unknown, type = 'text/html', url?: string) {
  return {
    ok: true,
    url,
    headers: { 'content-type': type },
    text: async () => String(body),
    json: async () => body,
  }
}
function setup(responses: ReturnType<typeof response>[], meta = {}) {
  const calls: { url: string; options: any }[] = [],
    warnings: string[] = []
  let covers = 0
  Object.assign(globalThis, {
    nitold: {
      archive: {
        getMeta: async () => ({ title: '', labels: [], ...meta }),
        readCoverThumb: async () => {
          covers++
          return thumb
        },
      },
      http: {
        fetch: async (url: string, options: any) => {
          calls.push({ url, options })
          const r = responses.shift()
          assert.ok(r, 'unexpected HTTP request')
          return { ...r, url: r.url ?? url }
        },
      },
      html: { parse },
      log: { warn: (msg: string) => warnings.push(msg) },
    },
  })
  return { calls, warnings, covers: () => covers }
}

for (const [name, body, type, ok, message] of [
  ['gallery', '<html><title>ExHentai.org</title></html>', 'text/html', true, /verified/],
  ['Sad Panda image', 'PNG', 'image/png', false, /Sad Panda/],
  ['Sad Panda empty', ' ', 'text/html', false, /Sad Panda/],
  [
    'ban',
    'Your IP address has been temporarily banned',
    'text/html',
    false,
    /IP temporarily banned/,
  ],
] as const)
  test(`EHLogin: ${name}`, async () => {
    const { calls } = setup([response(body, type)])
    const r = await login({ config: {} })
    assert.equal(r.ok, ok)
    assert.match(r.message, message)
    assert.equal(calls[0].url, 'https://exhentai.org/')
    assert.equal(calls[0].options.credentials, 'plugin-bound')
  })
test('EHLogin verifies the E-Hentai settings page, not a login redirect or a logged-out page', async () => {
  const url = 'https://e-hentai.org/uconfig.php'
  for (const [body, final, ok] of [
    ['<title>My Settings</title>', url, true],
    ['You need to be logged in', url, false],
    ['Settings', 'https://e-hentai.org/login.php', false],
  ] as const) {
    const { calls } = setup([response(body, 'text/html', final)])
    assert.equal((await login({ config: { verifyExhentai: false } })).ok, ok)
    assert.equal(calls[0].url, url)
    assert.equal(calls[0].options.credentials, 'plugin-bound')
  }
})
test('NeoEHentai fetches gdata directly and constructs a deduplicated, namespace-limited patch', async () => {
  const { calls } = setup([response(good)])
  const patch = await neo({
    config: { useJapaneseTitle: true, includeRatingTag: true },
    input: { url: 'https://e-hentai.org/g/123/abc/' },
  })
  assert.deepEqual(
    calls.map((c) => c.url),
    [api],
  )
  assert.equal(calls[0].options.method, 'POST')
  assert.deepEqual(JSON.parse(calls[0].options.body), {
    method: 'gdata',
    gidlist: [[123, 'abc']],
    namespace: 1,
  })
  assert.equal(patch.title, '日本語 & 名')
  assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/123/abc/')
  assert.deepEqual(
    patch.addLabels.map((l: any) => `${l.namespace}:${l.value}`),
    [
      'artist:Alice',
      ':plain',
      'other:a:b',
      'source:e-hentai.org/g/123/abc',
      'category:manga',
      'uploader:Example',
      'timestamp:1234',
      'rating:4.5',
    ],
  )
})
test('NeoEHentai repairs only whole, reversible Latin-1 misreads of CJK uploader names', async () => {
  const misread = (name: string) => Buffer.from(name, 'utf8').toString('latin1')
  async function uploader(value: string) {
    setup([response({ gmetadata: [{ uploader: value, title: 'å£°', tags: ['artist:å£°'] }] })])
    const patch = await neo({ config: { includeSourceTag: false }, input: { url: '123/abc' } })
    assert.equal(patch.title, 'å£°')
    assert.deepEqual(patch.addLabels[0], { namespace: 'artist', value: 'å£°' })
    return patch.addLabels[1].value
  }
  for (const name of [
    '横声在中央',
    '桜声',
    '中',
    '声',
    '한글',
    'FR春風',
    '你',
    '内',
    '情',
    'ラーメン',
    'ユーザー',
    'スター',
    '桜・声',
    '【汉化】',
    '「桜声」',
    '（中文）',
    '『桜』〜〆　声',
    'ＡＢＣ',
    '１２３',
    'ﾕｰｻﾞｰ',
    '人',
    '赵',
    '麺',
    '說',
    '庵',
    '媪',
    'FR人',
  ]) {
    assert.equal(await uploader(name), name)
    assert.equal(await uploader(misread(name)), name)
    assert.equal(await uploader(`\t\r\n ${misread(name)} \t\r\n`), name)
  }
  for (const name of [
    'Café',
    'Müller',
    'Björk',
    'über',
    'éäöå',
    'Ã©',
    misread('声\tA'),
    'æ ̈å£°å ̈ä ̧æå ̈',
    'å£°æ',
    'å£°猫',
    'å£°À¯',
    'å£°í\u00a0\u0080',
    misread('声�'),
    misread('\ufeff声'),
    '%E4%B8%AD',
    'A&amp;B',
  ])
    assert.equal(await uploader(name), name)
})

test('NeoEHentai recognizes explicit short URLs and existing archive references without searching', async () => {
  const url = 'exhentai.org/g/123/abc'
  for (const [input, meta] of [
    [{ galleryUrl: '123/abc' }, {}],
    [{ url }, {}],
    [{}, { sourceUrl: url }],
    [{}, { labels: [{ namespace: 'source', value: url }] }],
    [{}, { title: `prefix ${url} suffix` }],
    [{}, { displayName: `${url}.zip` }],
  ]) {
    const { calls } = setup([response(good)], meta)
    const patch = await neo({ config: {}, input })
    assert.deepEqual(
      calls.map((c) => c.url),
      [api],
    )
    assert.equal(patch.title, 'English & Title')
  }
})
test('NeoEHentai retries a stripped title and scores visible anchor text, not result order', async () => {
  const { calls } = setup(
    [
      response('<p>No hits</p>'),
      response(
        '<a href="/g/1/a/">Lovely</a><a href="https://e-hentai.org/g/2/b/"><span>Lovely Book</span></a>',
      ),
      response(good),
    ],
    { title: '[Group] Lovely Book (v2) 【EN】.cbz' },
  )
  const patch = await neo({
    config: { languageFilter: 'english', includeExpunged: true, extraCategories: 3 },
    input: {},
  })
  assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/2/b/')
  assert.equal(
    new URL(calls[0].url).searchParams.get('f_search'),
    '[Group] Lovely Book (v2) 【EN】.cbz language:"english"',
  )
  const q = new URL(calls[1].url).searchParams
  assert.equal(q.get('f_search'), 'Lovely Book language:"english"')
  assert.equal(q.get('f_sh'), 'on')
  assert.equal(q.get('f_cats'), '3')
  assert.equal(calls[1].options.credentials, 'omit')
})
for (const upload of [false, true])
  test(`NeoEHentai cover-first ${upload ? 'multipart fallback' : 'SHA-1 hit'}`, async () => {
    const link = '<a href="/g/123/abc/">Result</a>'
    const replies = upload ? [response('No matches'), response(link)] : [response(link)]
    const { calls, covers } = setup([...replies, response(good)], { title: 'not searched' })
    const patch = await neo({
      config: { useExhentai: upload, searchByCoverFirst: true, includeExpunged: true },
      input: {},
    })
    const host = upload ? 'exhentai.org' : 'e-hentai.org'
    assert.equal(patch.sourceUrl, `https://${host}/g/123/abc/`)
    assert.equal(covers(), 1)
    const url = new URL(calls[0].url)
    assert.equal(url.hostname, host)
    assert.deepEqual(Object.fromEntries(url.searchParams), {
      f_sh: 'on',
      f_shash: 'a9993e364706816aba3e25717850c26c9cd0d89d',
      fs_similar: '1',
      fs_covers: '1',
    })
    if (upload) {
      assert.equal(calls[1].url, 'https://exhentai.org/upld/image_lookup.php')
      assert.equal(calls[1].options.credentials, 'plugin-bound')
      assert.equal(calls[1].options.method, 'POST')
      assert.deepEqual(calls[1].options.multipart, [
        { name: 'sfile', value: thumb.bytes, filename: 'cover.webp', contentType: 'image/webp' },
        { name: 'f_sfile', value: 'File Search' },
        { name: 'fs_similar', value: 'on' },
        { name: 'fs_covers', value: 'on' },
        { name: 'fs_exp', value: 'on' },
      ])
    }
    assert.equal(calls.at(-1)?.url, api)
  })
test('NeoEHentai stops on Sad Panda and on unavailable gdata', async () => {
  const sad = setup([response('PNG', 'image/png')], { displayName: 'title.cbz' })
  assert.deepEqual(await neo({ config: { useExhentai: true }, input: {} }), {})
  assert.equal(sad.calls.length, 1)
  assert.equal(sad.calls[0].options.credentials, 'plugin-bound')
  assert.match(sad.warnings[0], /Sad Panda/)
  for (const reply of [{ gmetadata: [{ error: 'Gallery unavailable' }] }, {}]) {
    const g = setup([response(reply)])
    assert.deepEqual(await neo({ config: {}, input: { url: '1/abc' } }), {})
    assert.match(g.warnings[0], /gdata/)
  }
})
test('Date Added adds the current Unix time or interprets seconds, milliseconds and ISO input', async () => {
  setup([])
  const before = Math.floor(Date.now() / 1000)
  const { addLabels } = await dateAdded({ config: {}, input: {} })
  assert.equal(addLabels[0].namespace, 'date_added')
  assert.ok(+addLabels[0].value >= before && +addLabels[0].value <= Math.floor(Date.now() / 1000))
  for (const timestamp of [1700000000, '1700000000123', '2023-11-14T22:13:20Z'])
    assert.deepEqual(
      await dateAdded({ config: { namespace: 'timestamp' }, input: { timestamp } }),
      { addLabels: [{ namespace: 'timestamp', value: '1700000000' }] },
    )
})
test('Date Added skips valid existing timestamps and only replaces differing labels in its namespace', async () => {
  const old = { namespace: 'Date_Added', value: '12' },
    invalid = { namespace: 'date_added', value: 'invalid' },
    current = { namespace: 'date_added', value: '13' }
  setup([], { labels: [old, invalid, current, { namespace: 'timestamp', value: '14' }] })
  assert.deepEqual(await dateAdded({ config: {}, input: { timestamp: 13 } }), {})
  assert.deepEqual(await dateAdded({ config: { overwrite: true }, input: { timestamp: 13 } }), {
    addLabels: [current],
    removeLabels: [{ namespace: 'date_added', value: '12' }, invalid],
  })
})
