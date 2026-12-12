import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement as h } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createServer } from 'vite'
import { spread, lookahead, readerPreset } from '../src/reader/pages.ts'
import { ProgressWriter } from '../src/reader/sync.ts'
test('oversized pages always use streaming originals', () => {
  assert.equal(readerPreset('desktop', { original_only: true }), 'original')
  assert.equal(readerPreset('desktop', {}), 'desktop')
  assert.equal(readerPreset('original', {}), 'original')
})
const initial = {
  revision_id: 'r',
  current_page: 3,
  furthest_page: 4,
  read_status: 'in_progress' as const,
  row_version: 12,
}

test('reader starts with both bars visible and only the header offers fullscreen', async (t) => {
  const vite = await createServer({
    root: import.meta.dirname + '/..',
    configFile: false,
    appType: 'custom',
    esbuild: { jsx: 'automatic' },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => vite.close())
  const { Viewport } = await vite.ssrLoadModule('/src/reader/Reader.tsx')
  const { default: Drawer } = await vite.ssrLoadModule('/src/reader/Drawer.tsx')
  const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/index.tsx')
  const a = {
    id: 'a',
    title: 'Atlas',
    library_id: 'home',
    format: 'zip',
    labels: [{ id: 'tag', normalized_key: 'artist:A' }],
    page_count: 4,
    pages: [],
  }
  const render = (child: ReturnType<typeof h>) =>
    renderToStaticMarkup(
      h(
        QueryClientProvider,
        { client: new QueryClient() },
        h(MemoryRouter, null, h(I18nProvider, null, child)),
      ),
    )
  const html = render(
    h(Viewport, {
      initial: { a, open: initial, archivePrefs: { settings: {}, row_version: 0 } },
      preferences: {},
    }),
  )
  assert.match(html, /data-display-mode="normal"/)
  assert.match(html, /data-bars-visible="true"/)
  assert.doesNotMatch(html, /data-immersive|chrome-toggle|\binert=/)
  const header = html.match(/<header.*?<\/header>/s)![0]
  assert.equal(header.match(/icon-btn/g)?.length, 6)
  assert.match(header, /aria-keyshortcuts="Shift\+F" aria-pressed="false"/)
  assert.match(header, /aria-keyshortcuts="F" aria-pressed="false"/)
  const footer = html.match(/<footer.*?<\/footer>/s)![0]
  assert.doesNotMatch(footer, /aria-keyshortcuts|fullscreen/i)
  assert.match(footer, /class="reader-nav" dir="rtl"/)
  assert.match(footer, /type="range".*3 \/ 4/s)

  await t.test('drawer tag links use the catalog library or fall back to the work', () => {
    const drawer = (back: string) => render(h(Drawer, { a, back, draft: {} }))
    assert.match(drawer('/?library_id=source'), /q=artist%3AA&amp;library_id=source/)
    assert.match(drawer('/'), /q=artist%3AA&amp;library_id=home/)
  })
})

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
