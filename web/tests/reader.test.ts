import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement as h } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { createMemoryRouter, MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createServer } from 'vite'
import {
  buildSpreadPlan,
  detectWidePages,
  spread,
  nextSpreadPage,
  prevSpreadPage,
  lookahead,
  readerPreset,
} from '../src/reader/pages.ts'
import { ProgressWriter } from '../src/reader/sync.ts'
import { inQueueNext, inQueuePrev } from '../src/reader/nextArchive.ts'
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

test('reader starts with both bars visible, fullscreen in the header and download in the footer', async (t) => {
  const vite = await createServer({
    root: import.meta.dirname + '/..',
    configFile: false,
    appType: 'custom',
    esbuild: { jsx: 'automatic' },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => vite.close())
  const { Viewport, navigateArchive } = await vite.ssrLoadModule('/src/reader/Reader.tsx')
  const { default: Drawer } = await vite.ssrLoadModule('/src/reader/Drawer.tsx')
  const { useMetadataEditor } = await vite.ssrLoadModule('/src/archive/useMetadataEditor.ts')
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
  const render = (child: ReturnType<typeof h>, state?: unknown) =>
    renderToStaticMarkup(
      h(
        QueryClientProvider,
        { client: new QueryClient() },
        h(
          MemoryRouter,
          { initialEntries: [{ pathname: '/read/a', state }] },
          h(I18nProvider, null, child),
        ),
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
  assert.doesNotMatch(header, /download/i)
  assert.match(header, /aria-keyshortcuts="Shift\+F" aria-pressed="false"/)
  assert.doesNotMatch(header, /aria-keyshortcuts="F"|system fullscreen/i) // No native API on the server.
  const footer = html.match(/<footer.*?<\/footer>/s)![0]
  assert.doesNotMatch(footer, /aria-keyshortcuts|fullscreen/i)
  assert.match(footer, /href="\/media\/v1\/archives\/a\/download" download=""/)
  assert.match(footer, /type="range".*3 \/ 4/s)

  const back = '/?q=sky&limit=2&offset=2'
  const items = [
    { id: 'a', title: 'Atlas' },
    { id: 'b', title: 'Book B' },
    { id: 'c', title: 'Book C' },
  ]
  const queue = { back, items, offset: 0, nextOffset: 4, total: 3, limit: 2 }

  await t.test(
    'both directions replace the reader entry and preserve its original exit',
    async () => {
      for (const from of [null, '/archives/a']) {
        const router = createMemoryRouter([{ path: '*' }], {
          initialEntries: [back, ...(from ? [from] : []), '/read/a'],
        })
        const exit = { back, from }
        await navigateArchive(router.navigate, inQueueNext(queue, 'a'), exit)
        assert.equal(router.state.historyAction, 'REPLACE')
        assert.equal(router.state.location.pathname, '/read/b')
        await navigateArchive(router.navigate, inQueueNext(queue, 'b'), exit)
        assert.equal(router.state.location.pathname, '/read/c')
        assert.deepEqual(router.state.location.state, { ...exit, queue })
        await navigateArchive(router.navigate, inQueuePrev(queue, 'c'), exit)
        assert.equal(router.state.historyAction, 'REPLACE')
        assert.equal(router.state.location.pathname, '/read/b')
        assert.equal(router.state.location.search, '')
        assert.deepEqual(router.state.location.state, { ...exit, queue })
        await router.navigate(-1)
        const { pathname, search } = router.state.location
        assert.equal(pathname + search, from ?? back)
        router.dispose()
      }
    },
  )

  function TestDrawer({ back, can_manage = false }: { back: string; can_manage?: boolean }) {
    const archive = { ...a, can_manage }
    const editor = useMetadataEditor(archive, () => {}, false)
    return h(Drawer, { a: archive, back, editor })
  }
  await t.test('drawer omits language controls and only managers can remove tags', () => {
    for (const can_manage of [false, true]) {
      const drawer = render(h(TestDrawer, { can_manage, back: '/' }))
      assert.match(drawer, /role="dialog" aria-modal="false"/)
      assert.doesNotMatch(drawer, /locale-switcher|locale-control|<nav|download/)
      assert.equal(drawer.includes('aria-label="Run plugin"'), can_manage)
      assert.equal(drawer.includes('class="pill-remove"'), can_manage)
      assert.equal(drawer.includes('Auto-save'), can_manage)
      assert.doesNotMatch(drawer, /<hr\b|<textarea/)
      if (can_manage) assert.match(drawer, /Edit metadata.*Title.*Tags.*Save changes/s)
    }
  })

  await t.test('drawer tag links use the catalog library or fall back to the work', () => {
    const drawer = (back: string) => render(h(TestDrawer, { back }))
    assert.match(drawer('/?library_id=source'), /q=artist%3AA&amp;library_id=source/)
    assert.match(drawer('/'), /q=artist%3AA&amp;library_id=home/)
  })
})

test('wide detection uses a bounded p35 reference, not just landscape orientation', () => {
  function check(widths: number[], expected: number[], height = 1000) {
    const manifest = widths.map((width) => ({ width, height }))
    assert.deepEqual([...detectWidePages(manifest.length, manifest)], expected, String(widths))
  }
  check([700, 700, 700, 1005, 1040, 1149, 1150, 1400], [7, 8])
  check([850, 850, 850, 1180, 1232, 1233, 1650], [6, 7])
  check([100, 100, 700, 1400], [4])
  check([1000, 1000, 1000, 2000], [4], 950)
  check([1200, 1200, 1200, 1249, 1250], [5])
  check([700, 700, 1150, 1400], [3, 4])
  check([700, 1400], [2])
  check([700, 1180], [2])
  check([1200, 1200], [])
  check([2000, 2000], [1, 2])
  check([1600, 1600, 1600], [1, 2, 3], 900)
  check([400, 400, 400], [1, 2, 3], 300)
  check([670, ...Array(9).fill(1350)], [2, 3, 4, 5, 6, 7, 8, 9, 10])
})

test('natural dimensions override the manifest, including missing pages and rotated originals', () => {
  const unknown = Array(5).fill({ width: 0, height: 0 })
  assert.deepEqual([...detectWidePages(5, [])], [])
  assert.deepEqual([...detectWidePages(5, unknown)], [])
  const measured = new Map([[4, { width: 1200, height: 1000 }]])
  assert.deepEqual([...detectWidePages(5, unknown, measured)], [4])
  measured.set(1, { width: 1000, height: 1000 })
  assert.deepEqual([...detectWidePages(5, unknown, measured)], [4])
  measured.set(5, { width: 1000, height: 1000 })
  assert.deepEqual([...detectWidePages(5, unknown, measured)], [])
  const portrait = { width: 700, height: 1000 },
    landscape = { width: 1000, height: 700 }
  const manifest = [portrait, landscape, { width: 0, height: 700 }, landscape]
  measured.set(1, landscape)
  measured.set(2, portrait)
  measured.set(4, { width: 1000, height: 0 })
  measured.set(5, landscape)
  assert.deepEqual([...detectWidePages(5, manifest, measured)], [1, 4, 5])
})

function checkSpreads(
  total: number,
  double: boolean,
  cover: boolean,
  expected: number[][],
  wide?: ReadonlySet<number>,
) {
  assert.deepEqual(buildSpreadPlan(total, double, cover, wide).spreads, expected)
  for (let page = 1; page <= total; page++) {
    // A direct jump to the back cover selects its last (solo) occurrence.
    const i = expected.findLastIndex((pages) => pages.includes(page))
    assert.deepEqual(spread(page, total, double, cover, wide), expected[i])
    assert.equal(nextSpreadPage(page, total, double, cover, wide), expected[i + 1]?.[0] ?? null)
    assert.equal(prevSpreadPage(page, total, double, cover, wide), expected[i - 1]?.[0] ?? null)
  }
}

test('double spreads visit an odd back cover both paired and solo, symmetrically', () => {
  const examples = [
    [[1]],
    [[1], [2]],
    [[1], [2, 3], [3]],
    [[1], [2, 3], [4]],
    [[1], [2, 3], [4, 5], [5]],
    [[1], [2, 3], [4, 5], [6]],
    [[1], [2, 3], [4, 5], [6, 7], [7]],
  ]
  for (const [index, expected] of examples.entries()) checkSpreads(index + 1, true, true, expected)
})

test('wide pages isolate both slots and restart pairing, with only paired back covers repeated', () => {
  const examples: [number, boolean, number[], number[][]][] = [
    [1, true, [1], [[1]]],
    [2, false, [2], [[1], [2]]],
    [3, true, [2], [[1], [2], [3]]],
    [5, true, [1], [[1], [2, 3], [4, 5], [5]]],
    [5, false, [1], [[1], [2, 3], [4, 5]]],
    [5, true, [3], [[1], [2], [3], [4, 5], [5]]],
    [6, true, [4], [[1], [2, 3], [4], [5, 6], [6]]],
    [6, false, [4], [[1, 2], [3], [4], [5, 6]]],
    [7, true, [4, 5], [[1], [2, 3], [4], [5], [6, 7], [7]]],
    [7, false, [4, 5], [[1, 2], [3], [4], [5], [6, 7]]],
    [7, true, [6], [[1], [2, 3], [4, 5], [6], [7]]],
    [7, true, [7], [[1], [2, 3], [4, 5], [6], [7]]],
    [6, false, [5], [[1, 2], [3, 4], [5], [6]]],
    [6, false, [6], [[1, 2], [3, 4], [5], [6]]],
  ]
  for (const [total, cover, wide, expected] of examples) {
    checkSpreads(total, true, cover, expected, new Set(wide))
  }
})

test('single pages and unoffset pairs partition the manifest without overlap', () => {
  for (let total = 1; total < 10; total++) {
    const singles = Array.from({ length: total }, (_, i) => [i + 1])
    for (const cover of [false, true]) checkSpreads(total, false, cover, singles)
    const pairs = []
    for (let i = 0; i < total; i += 2) pairs.push(singles.slice(i, i + 2).flat())
    checkSpreads(total, true, false, pairs)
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
