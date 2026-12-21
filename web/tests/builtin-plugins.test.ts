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
const api = 'https://e-hentai.org/api.php'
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
const thumb = { bytes: new Uint8Array([1, 2, 3]), mime: 'image/webp' }
function response(body: unknown, type = 'text/html', url?: string, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    bodyBytes: Buffer.byteLength(String(body)),
    url,
    headers: { 'content-type': type },
    text: async () => String(body),
    json: async () => (typeof body === 'string' ? JSON.parse(body) : body),
  }
}
function setup(responses: (ReturnType<typeof response> | Error)[], meta = {}, coverError?: Error) {
  const calls: { url: string; options: any }[] = [],
    logs: { level: string; message: string; fields: Record<string, unknown> }[] = []
  const logger =
    (level: string) =>
    (message: string, fields: Record<string, unknown> = {}) =>
      logs.push({ level, message, fields })
  let covers = 0,
    thumbnails = 0
  Object.assign(globalThis, {
    nitold: {
      archive: {
        getMeta: async () => ({ title: '', labels: [], ...meta }),
        readCoverSha1: async () => {
          covers++
          if (coverError) throw coverError
          return 'a9993e364706816aba3e25717850c26c9cd0d89d'
        },
        readCoverThumb: async () => {
          thumbnails++
          return thumb
        },
      },
      http: {
        fetch: async (url: string, options: any) => {
          calls.push({ url, options })
          const r = responses.shift()
          assert.ok(r, 'unexpected HTTP request')
          if (r instanceof Error) throw r
          return { ...r, url: r.url ?? url }
        },
      },
      html: { parse },
      log: { info: logger('info'), warn: logger('warn'), error: logger('error') },
    },
  })
  return { calls, logs, covers: () => covers, thumbnails: () => thumbnails }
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
  assert.equal(calls[0].options.credentials, 'omit')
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

test('NeoEHentai prioritizes explicit references, then source metadata, preserving the source host', async () => {
  const short = 'exhentai.org/g/123/abc'
  for (const [input, meta, host, tagged] of [
    [{ galleryUrl: '123/abc' }, { sourceUrl: short }, 'e-hentai.org', false],
    [{ url: short }, {}, 'exhentai.org', false],
    [{ url: ' ', galleryUrl: short }, {}, 'exhentai.org', false],
    [{}, { sourceUrl: short }, 'exhentai.org', false],
    [{}, { labels: [{ namespace: 'source', value: `https://${short}/` }] }, 'exhentai.org', true],
    [{}, { title: `prefix ${short} suffix` }, 'exhentai.org', false],
    [{}, { displayName: `${short}.zip` }, 'exhentai.org', false],
  ] as const) {
    const { calls } = setup([response(good)], meta)
    const patch = await neo({ config: { searchByCoverFirst: true, searchByGid: true }, input })
    assert.deepEqual(
      calls.map((c) => c.url),
      [api],
    )
    assert.equal(calls[0].options.credentials, 'omit')
    assert.equal(patch.title, 'English & Title')
    assert.equal(patch.sourceUrl, `https://${host}/g/123/abc/`)
    assert.equal(
      patch.addLabels.some((l: any) => l.namespace === 'source'),
      !tagged,
    )
  }
  for (const input of [
    'https://not-e-hentai.org/g/123/abc',
    'https://exhentai.org.example/g/123/abc',
    '0/abc',
    '123/abc/extra',
  ]) {
    const g = setup([])
    await assert.rejects(
      neo({ config: {}, input: { url: input } }),
      /input: invalid_gallery_reference/,
    )
    assert.equal(g.calls.length, 0)
    assert.equal(JSON.stringify(g.logs).includes(input), false)
  }
})

const noHits =
  '<html><title>Search</title><div class="itg"><p>No hits found</p></div><footer>End</footer></html>'
const row = (href: string, title: string) =>
  `<a href="${href}"><div class="glink"><span>${title}</span></div></a>`
const coverLink = row('/g/123/abc/', 'Another Label')

test('NeoEHentai cleans release noise without losing authors or qualifiers and retries without language', async () => {
  const title =
    '[Circle (Author)] Lovely ♥ Book (Part 2) 【某组汉化】 [Chinese Translation by Team] [DL版].cbz'
  const wanted = '[Circle (Author)] Lovely Book (Part 2)'
  const { calls, logs } = setup(
    [
      response(noHits),
      response(
        `<a href="/g/9/dead/">${wanted}</a>` + // incidental link, not a result
          row('/g/1/a/', '[Circle (Author)] Lovely Book (Part 3)') +
          row('https://e-hentai.org/g/2/b/', wanted),
      ),
      response(good),
    ],
    { title, labels: [{ namespace: 'artist', value: 'Ken & Co' }] },
  )
  const patch = await neo({
    config: {
      languageFilter: 'english',
      includeExpunged: true,
      extraCategories: 3,
      strictMatch: true,
    },
    input: {},
  })
  assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/2/b/')
  const searches = calls.slice(0, -1).map((c) => new URL(c.url).searchParams)
  assert.deepEqual(
    searches.map((p) => p.get('f_search')),
    [`${wanted} artist:Ken & Co language:english`, `${wanted} artist:Ken & Co`],
  )
  for (const p of searches)
    assert.deepEqual(Object.fromEntries([...p].filter(([k]) => k !== 'f_search')), {
      f_sh: 'on',
      f_cats: '3',
      advsearch: '1',
      f_sfu: 'on',
      f_sft: 'on',
      f_sfl: 'on',
    })
  assert.ok(calls.slice(0, -1).every((c) => c.options.credentials === 'omit'))
  assert.ok(
    logs.some((l) => l.fields.event === 'fallback' && l.fields.reason === 'without_language'),
  )
  assert.ok(
    logs.some(
      (l) => l.fields.stage === 'title' && l.fields.event === 'hit' && !l.fields.languageFiltered,
    ),
  )
  for (const secret of ['Ken', 'Lovely', 'https://', 'Circle', 'english'])
    assert.equal(JSON.stringify(logs).includes(secret), false)
})

test('NeoEHentai keeps bracket text with stripBrackets disabled and ignores non-ASCII artist filters', async () => {
  const title = '【Chinese Artist】 Lovely Book [中文]'
  const { calls } = setup([response(noHits)], {
    title: `${title}.zip`,
    labels: [{ namespace: 'artist', value: '桜' }],
  })
  assert.deepEqual(
    await neo({ config: { stripBrackets: false, useCoverSearch: false }, input: {} }),
    {},
  )
  assert.deepEqual(
    calls.map((c) => new URL(c.url).searchParams.get('f_search')),
    [title],
  )
})

test('NeoEHentai reproduces ANeo-EHentai 2.8 requests and uses the first gallery, not a title ranking', async () => {
  const meta = {
    title: '(C99) [A (B)] 星★ Book! [翻译：Team] 【漢化 協力】 (DL版) [Digital]',
    labels: [
      { namespace: 'artist', value: 'Old' },
      { namespace: 'artist', value: 'Ken & Co' },
    ],
  }
  const { calls } = setup(
    [
      response(noHits),
      response(row('/g/1/a/', 'Romanized title') + row('/g/2/b/', meta.title)),
      response(good),
    ],
    meta,
  )
  const patch = await neo({
    config: { languageFilter: 'chinese', includeExpunged: true },
    loginLinked: true,
  })
  assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/1/a/')
  const search =
    'https://e-hentai.org/?advsearch=1&f_sfu=on&f_sft=on&f_sfl=on&f_search=%28C99%29%20%5BA%20%28B%29%5D%20%E6%98%9F%20Book%21%20%5BDigital%5D+artist%3AKen%20%26%20Co'
  assert.deepEqual(
    calls.map((c) => c.url),
    [search + '+language%3Achinese&f_sh=on', search + '&f_sh=on', api],
  )
  assert.deepEqual(
    calls.map((c) => c.options.credentials),
    ['plugin-bound', 'plugin-bound', 'omit'],
  )
})

test('NeoEHentai strict mode does not pick unrelated, wrong chapter, or tied search results', async () => {
  for (const [html, reason] of [
    [row('/g/1/a/', 'Unrelated'), 'title_mismatch'],
    [row('/g/1/a/', 'Lovely Book 2') + row('/g/2/b/', 'Lovely Book 3'), 'title_mismatch'],
    [row('/g/1/a/', '[Alice] Lovely Book') + row('/g/2/b/', '[Bob] Lovely Book'), 'ambiguous'],
    [row('/g/1/a/', 'Lovely Book') + row('/g/2/b/', 'Lovely Book'), 'ambiguous'],
  ]) {
    const g = setup([response(html)], { title: 'Lovely Book' })
    assert.deepEqual(
      await neo({ config: { strictMatch: true, useCoverSearch: false }, input: {} }),
      {},
    )
    assert.equal(g.calls.length, 1)
    assert.equal(
      g.logs.find((l) => l.fields.event === 'miss' && l.fields.stage === 'title')?.fields.reason,
      reason,
    )
    assert.equal(g.logs.at(-1)?.fields.event, 'no_match')
  }
})

test('NeoEHentai keeps a version qualifier rather than using it to match a different version', async () => {
  const { calls } = setup([response(row('/g/1/a/', 'Lovely Book [V1]'))], {
    title: 'Lovely Book [V2].cbz',
  })
  assert.deepEqual(
    await neo({ config: { strictMatch: true, useCoverSearch: false }, input: {} }),
    {},
  )
  assert.equal(new URL(calls[0].url).searchParams.get('f_search'), 'Lovely Book [V2]')
})

test('NeoEHentai recognizes a full bilingual title alias, preferring an exact title', async () => {
  const bilingual = row('/g/1/a/', 'Starry Story | 星空物語')
  for (const exact of [false, true]) {
    const html = bilingual + (exact ? row('/g/2/b/', 'Starry Story') : '')
    setup([response(html), response(good)], { title: 'Starry Story' })
    const patch = await neo({ config: { strictMatch: true }, input: {} })
    assert.equal(patch.sourceUrl, `https://e-hentai.org/g/${exact ? '2/b' : '1/a'}/`)
  }
})

test('NeoEHentai does not guess a gallery from conflicting source labels', async () => {
  const g = setup([response(noHits)], {
    title: 'Local title',
    labels: [
      { namespace: 'source', value: 'e-hentai.org/g/1/a/' },
      { namespace: 'source', value: 'exhentai.org/g/2/b/' },
    ],
  })
  assert.deepEqual(await neo({ config: { useCoverSearch: false }, input: {} }), {})
  assert.equal(new URL(g.calls[0].url).pathname, '/')
  assert.ok(g.logs.some((l) => l.fields.reason === 'conflicting_sources'))
})

test('NeoEHentai only uses configured gID when it matches the result, with a clean title fallback', async () => {
  const meta = { title: 'Lovely Book [123]' }
  for (const exact of [true, false]) {
    const link = row('/g/9/a/', 'Lovely Book')
    const replies = exact
      ? [response(link + row('/g/123/abc/', 'Other title'))]
      : [response(link), response(link)]
    const { calls } = setup([...replies, response(good)], meta)
    const patch = await neo({
      config: { strictMatch: true, searchByGid: true, languageFilter: 'english' },
      input: {},
    })
    assert.equal(new URL(calls[0].url).searchParams.get('f_search'), 'gid:123')
    if (!exact)
      assert.equal(
        new URL(calls[1].url).searchParams.get('f_search'),
        'Lovely Book [123] language:english',
      )
    assert.equal(patch.sourceUrl, `https://e-hentai.org/g/${exact ? '123/abc' : '9/a'}/`)
  }
  for (const config of [{}, { searchByGid: true }]) {
    const g = setup([response(noHits), response(noHits)], {
      ...meta,
      displayName: 'Other Book [234].zip',
    })
    assert.deepEqual(await neo({ config: { ...config, useCoverSearch: false }, input: {} }), {})
    assert.deepEqual(
      g.calls.map((c) => new URL(c.url).searchParams.get('f_search')),
      config.searchByGid ? ['gid:123', meta.title] : [meta.title],
    )
  }
})

test('NeoEHentai accepts a matching gallery redirect only when it is a gallery page', async () => {
  const final = 'https://e-hentai.org/g/2/b/'
  setup([response('<h1 id="gn">Lovely Book</h1>', 'text/html', final), response(good)], {
    title: 'Lovely Book',
  })
  assert.equal((await neo({ config: {}, input: {} })).sourceUrl, final)
  setup([response('<p>Unexpected response</p>', 'text/html', final)], { title: 'Lovely Book' })
  await assert.rejects(neo({ config: {}, input: {} }), /title: invalid_search_results/)
})

for (const upload of [false, true])
  test(`NeoEHentai cover-first ${upload ? 'opt-in multipart fallback' : 'SHA-1 hit'}`, async () => {
    const replies = upload ? [response(noHits), response(coverLink)] : [response(coverLink)]
    const { calls, covers, thumbnails } = setup([...replies, response(good)], {
      title: 'not searched',
    })
    const patch = await neo({
      config: {
        useExhentai: upload,
        searchByCoverFirst: true,
        includeExpunged: true,
        allowCoverUpload: upload,
      },
      input: {},
    })
    const host = upload ? 'exhentai.org' : 'e-hentai.org'
    assert.equal(patch.sourceUrl, `https://${host}/g/123/abc/`)
    assert.equal(covers(), 1)
    assert.equal(thumbnails(), upload ? 1 : 0)
    const url = new URL(calls[0].url)
    assert.equal(url.hostname, host)
    assert.deepEqual(Object.fromEntries(url.searchParams), {
      f_shash: 'a9993e364706816aba3e25717850c26c9cd0d89d',
      fs_similar: 'on',
      fs_covers: 'on',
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
    assert.equal(calls.at(-1)?.options.credentials, 'omit')
  })

test('NeoEHentai falls back from unavailable cover or hash miss without automatically uploading', async () => {
  for (const coverError of [undefined, new Error('private media path')]) {
    const g = setup(
      coverError
        ? [response(coverLink), response(good)]
        : [response(noHits), response(coverLink), response(good)],
      { title: 'Another Label' },
      coverError,
    )
    const patch = await neo({ config: { searchByCoverFirst: true }, input: {} })
    assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/123/abc/')
    assert.equal(g.covers(), 1)
    assert.equal(g.calls.length, coverError ? 2 : 3)
    assert.equal(g.thumbnails(), 0)
    assert.ok(g.calls.every((c) => !c.options.multipart))
    assert.ok(
      g.logs.some(
        (l) =>
          l.fields.event === 'skip' &&
          (coverError ? l.fields.code === 'cover_unavailable' : l.fields.reason === 'not_enabled'),
      ),
    )
    assert.equal(JSON.stringify(g.logs).includes('private media path'), false)
  }
})

test('NeoEHentai requires a title match among multiple reverse-image hits', async () => {
  const g = setup([response(coverLink + row('/g/4/c/', 'Others')), response(noHits)], {
    title: 'Lovely Book',
  })
  assert.deepEqual(
    await neo({ config: { strictMatch: true, searchByCoverFirst: true }, input: {} }),
    {},
  )
  assert.equal(g.calls.length, 2)
  assert.equal(
    g.logs.find((l) => l.fields.stage === 'cover_hash' && l.fields.event === 'miss')?.fields.reason,
    'title_mismatch',
  )
})

test('NeoEHentai tries cover, first gID, title, then title without language exactly once', async () => {
  const g = setup(
    Array.from({ length: 4 }, () => response(noHits)),
    {
      title: 'Book [123] [456] [汉化修订]',
    },
  )
  assert.deepEqual(
    await neo({
      config: {
        useCoverSearch: true,
        searchByGid: true,
        languageFilter: 'chinese',
        includeExpunged: true,
      },
    }),
    {},
  )
  assert.equal(g.covers(), 1)
  const prefix = 'https://e-hentai.org/?'
  const title =
    prefix + 'advsearch=1&f_sfu=on&f_sft=on&f_sfl=on&f_search=Book%20%5B123%5D%20%5B456%5D'
  assert.deepEqual(
    g.calls.map((c) => c.url),
    [
      prefix + 'f_shash=a9993e364706816aba3e25717850c26c9cd0d89d&fs_similar=on&fs_covers=on',
      prefix + 'f_search=gid%3A123',
      title + '+language%3Achinese&f_sh=on',
      title + '&f_sh=on',
    ],
  )
  assert.ok(g.calls.every((c) => c.options.credentials === 'omit'))
})

test('NeoEHentai bounds all search stages and stops after a final metadata HTTP response', async () => {
  const g = setup(
    [
      ...Array.from({ length: 4 }, () => response(noHits)),
      response(row('/g/123/abc/', 'Lovely Book')),
      response(good),
    ],
    {
      title: '[Circle] Lovely Book [123] [DL版]',
      labels: [{ namespace: 'artist', value: 'Circle' }],
    },
  )
  const patch = await neo({
    config: {
      searchByGid: true,
      languageFilter: 'english',
      useCoverSearch: true,
      searchByCoverFirst: false,
      allowCoverUpload: true,
    },
    input: {},
  })
  assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/123/abc/')
  assert.equal(g.calls.length, 6)
  assert.match(g.calls[3].url, /f_shash=/)
  assert.equal(g.calls[4].url, 'https://upld.e-hentai.org/image_lookup.php')
  assert.equal(g.calls[4].options.credentials, 'omit')
  assert.equal(g.calls[5].url, api)
})

test('harness decodes mixed-case entities, recovers after broken attributes and handles deep unclosed tags', () => {
  const dom = parse(
    `<div data-bad="broken><a title='a > b &AMP; c' class=glink data-x=&#X1F30D;>${'<i>'.repeat(12000)}&#X41;&AMP;&NbSp;&LT;&#0;&#xD800;&#X110000;`,
  )
  const link = dom.first('.glink')
  assert.equal(link.attr('title'), 'a > b & c')
  assert.equal(link.attr('data-x'), '🌍')
  assert.equal(link.text(), 'A&\u00a0<���')
  assert.equal(dom.select('i').length, 12000)
  assert.equal(parse('<a href="/a">first<a href="/b">second').first('a').text(), 'first')
})

test('NeoEHentai recognizes empty pages and keyword warnings outside paragraph tags', async () => {
  for (const [body, reason] of [
    ['<div>No unfiltered results found.</div>', 'unfiltered_empty'],
    [
      '<aside>No unfiltered results in this page range. Try the next page.</aside>',
      'unfiltered_empty',
    ],
    ['<span>Found <b>0</b> results.</span>', 'empty'],
    ['<td>No matching galleries were found.</td>', 'empty'],
    ['<div class="other searchwarn">Unsupported syntax</div>', 'search_warning'],
    ['You provided too many keywords.', 'search_warning'],
    ['The keyword &#X22;x&#X22; is short and may be ignored.', 'search_warning'],
    ['You must enter at least one search term', 'search_warning'],
  ]) {
    const g = setup(
      [response(`<title>Listing</title><script>bad()</script>${body}<footer>more</footer>`)],
      { title: 'Example' },
    )
    assert.deepEqual(await neo({ config: { useExhentai: true } }), {})
    const fields = g.logs.find(
      (l) => l.fields.stage === 'title' && l.fields.event === 'miss',
    )?.fields
    assert.equal(fields?.reason, reason, body)
    assert.equal(fields?.candidates, 0)
    assert.equal(g.logs.at(-1)?.fields.event, 'no_match')
  }
})

test('NeoEHentai relaxes a Pixiv query safely, then searches by hash and opt-in upload', async () => {
  const title = '4054630 (Pixiv) emoji - vveltall2 (81143220)'
  const g = setup(
    [
      response('<div class=searchwarn>You provided too many keywords</div>'),
      response('<section>No unfiltered results found.</section>'),
      response(row('/g/9/a/', 'Unrelated work')),
      response('Found 0 results.'),
      response(coverLink),
      response(good),
    ],
    { title },
  )
  const patch = await neo({
    config: {
      useExhentai: true,
      languageFilter: 'Chinese',
      searchByCoverFirst: false,
      useCoverSearch: true,
      allowCoverUpload: true,
    },
    loginLinked: true,
  })
  assert.equal(patch.sourceUrl, 'https://exhentai.org/g/123/abc/')
  const full = title.replace(' - ', ' ')
  assert.deepEqual(
    g.calls.slice(0, 3).map((c) => new URL(c.url).searchParams.get('f_search')),
    [full + ' language:Chinese', full, 'pixiv emoji vveltall2'],
  )
  assert.match(g.calls[3].url, /f_shash=/)
  assert.equal(g.calls[4].options.multipart[0].filename, 'cover.webp')
  assert.ok(g.calls.slice(0, 5).every((c) => c.options.credentials === 'plugin-bound'))
  assert.equal(g.calls[5].options.credentials, 'omit')
  assert.doesNotMatch(
    JSON.stringify(g.logs),
    /4054630|vveltall2|81143220|Chinese|too many keywords|Unrelated|a9993e/,
  )
})

test('NeoEHentai bounds verbose and long Unicode queries and matches against the original title', async () => {
  for (const title of [
    'one two three four five six seven eight nine ten eleven twelve',
    '猫'.repeat(1800),
  ]) {
    const g = setup([response(row('/g/2/b/', title)), response(good)], { title })
    const patch = await neo({ config: { languageFilter: 'Chinese' } })
    assert.equal(patch.sourceUrl, 'https://e-hentai.org/g/2/b/')
    assert.ok(g.calls[0].url.length < 8192)
    assert.ok(new URL(g.calls[0].url).searchParams.get('f_search')!.split(' ').length <= 5)
  }
})

test('NeoEHentai records bounded diagnostics and stops on blocks and structural failures', async () => {
  for (const [body, reason, code, kind, status = 200, type = 'text/html'] of [
    ['Your IP address has temporarily been banned', 'ban_notice', 'rate_limited', 'upstream_error'],
    ['Your IP has been temporarily banned', 'ban_notice', 'rate_limited', 'upstream_error'],
    ['Excessive pageloads', 'ban_notice', 'rate_limited', 'upstream_error'],
    ['Opening pages too fast', 'ban_notice', 'rate_limited', 'upstream_error'],
    ['Flood control', 'ban_notice', 'rate_limited', 'upstream_error'],
    ['<title>Just a moment...</title>', 'cloudflare_challenge', 'upstream_error', 'upstream_error'],
    [
      '<script src="/cdn-cgi/challenge-platform/x"></script>',
      'cloudflare_challenge',
      'upstream_error',
      'upstream_error',
      403,
    ],
    [
      '<div class=searchwarn>Cloudflare challenge</div>',
      'cloudflare_challenge',
      'upstream_error',
      'upstream_error',
    ],
    ['<input type=password>', 'login_page', 'authentication_required', 'auth_failed'],
    ['Your session has expired', 'login_page', 'authentication_required', 'auth_failed'],
    ['Sad Panda', 'sad_panda', 'authentication_required', 'auth_failed'],
    ['<title>Sign in</title>', 'login_page', 'authentication_required', 'auth_failed'],
    ['Access denied', 'access_denied', 'access_denied', 'auth_failed'],
    ['binary', 'sad_panda', 'authentication_required', 'auth_failed', 200, 'image/gif'],
    ['<p>private text</p>', 'missing_search_form', 'invalid_search_results', 'parse_error'],
    [
      '<form><input name=f_search></form>',
      'no_glink_rows',
      'invalid_search_results',
      'parse_error',
    ],
    [
      row('https://evil.example/g/1/a/', 'private text'),
      'links_wrong_host',
      'invalid_search_results',
      'parse_error',
    ],
    [
      'private text',
      'unexpected_content_type',
      'invalid_search_response',
      'parse_error',
      200,
      'text/private',
    ],
  ] as const) {
    const g = setup([response(body, type + '; secret=private', undefined, status)], {
      title: 'private query',
    })
    await assert.rejects(
      neo({
        config: {
          useExhentai: true,
          languageFilter: 'Chinese',
          useCoverSearch: true,
          searchByCoverFirst: false,
        },
      }),
      { code: kind },
    )
    const f = g.logs.at(-1)!.fields
    assert.equal(f.code, code, body)
    assert.equal(f.reason, reason, body)
    assert.equal(f.httpStatus, status)
    assert.equal(f.host, 'exhentai.org')
    assert.equal(f.bodyBytes, Buffer.byteLength(body))
    assert.equal(g.calls.length, 1)
    assert.equal(g.covers(), 0)
    assert.doesNotMatch(JSON.stringify(g.logs), /private|evil.example|secret/)
  }
  const g = setup([response(noHits)], { title: 'Sample' })
  Object.assign((globalThis as any).nitold.html, {
    parse() {
      throw new Error('private exception')
    },
  })
  await assert.rejects(neo({ config: {} }), /invalid_search_results/)
  assert.equal(g.logs.at(-1)?.fields.reason, 'parse_exception')
  assert.doesNotMatch(JSON.stringify(g.logs), /private/)
})

test('NeoEHentai errors on auth, HTTP, transport and search parsing failures without retrying', async () => {
  for (const [reply, code] of [
    [response('PNG', 'image/png'), 'authentication_required'],
    [response(' '), 'authentication_required'],
    [response('<p>You must be logged in.</p>'), 'authentication_required'],
    [response(`<p>You must be logged in.</p>${noHits}`), 'authentication_required'],
    [response(noHits, 'text/html', 'https://e-hentai.org/'), 'authentication_required'],
    [response('Login', 'text/html', 'https://exhentai.org/login.php'), 'authentication_required'],
    [response('private text', 'text/html', undefined, 403), 'access_denied'],
    [response('Your IP address has been temporarily banned'), 'rate_limited'],
    [response('private text', 'text/html', undefined, 429), 'rate_limited'],
    [response('private text', 'text/html', undefined, 503), 'http_error'],
    [response('<title>private text</title>'), 'invalid_search_results'],
    [
      response(row('https://exhentai.org.example/g/123/abc/', 'private text')),
      'invalid_search_results',
    ],
    [new Error('private text'), 'network_error'],
    [new Error('broker request timed out'), 'network_timeout'],
    [new Error('broker authentication failed'), 'authentication_required'],
    [new Error('broker denied request'), 'bound_request_denied'],
  ] as const) {
    const g = setup([reply], { displayName: 'private title.cbz' })
    await assert.rejects(
      neo({ config: { useExhentai: true, languageFilter: 'english' }, input: {} }),
      new RegExp(`title: ${code}$`),
    )
    assert.equal(g.calls.length, 1)
    assert.equal(g.calls[0].options.credentials, 'plugin-bound')
    assert.equal(g.logs.at(-1)?.level, 'error')
    assert.equal(g.logs.at(-1)?.fields.code, code)
    assert.doesNotMatch(JSON.stringify(g.logs), /private text|private title/)
  }
})

test('NeoEHentai rejects malformed and unsuccessful gdata instead of reporting an empty success', async () => {
  for (const [reply, code] of [
    [response({ error: 'private response' }), 'api_error'],
    [response({ gmetadata: [{ error: 'private response' }] }), 'gallery_error'],
    [response({ gmetadata: [{ tags: [1] }] }), 'invalid_metadata'],
    [response({ gmetadata: [{ ...gallery, gid: 55 }] }), 'identity_mismatch'],
    [response({}), 'invalid_metadata'],
    [response('private response'), 'invalid_json'],
    [response('private response', 'text/html', undefined, 503), 'http_error'],
  ] as const) {
    const g = setup([reply])
    await assert.rejects(
      neo({ config: {}, input: { url: '1/abc' } }),
      new RegExp(`gdata: ${code}$`),
    )
    assert.equal(g.calls.length, 1)
    assert.equal(g.logs.at(-1)?.fields.code, code)
    assert.doesNotMatch(JSON.stringify(g.logs), /private response|1\/abc/)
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
