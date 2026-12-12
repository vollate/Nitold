import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement as h } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createServer } from 'vite'
import type { JobDTO } from '../src/api/types.ts'

test('background job snapshots and sync scans render the same expandable failures', async () => {
  const vite = await createServer({
    configFile: false,
    appType: 'custom',
    esbuild: { jsx: 'automatic' },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  try {
    const { ScanSummary } = await vite.ssrLoadModule('/src/console/ScanSummary.tsx')
    const { JobMonitor } = await vite.ssrLoadModule('/src/console/Jobs.tsx')
    const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/index.tsx')
    const report = {
      discovered: 28,
      created: 0,
      updated: 0,
      skipped: 0,
      failed: 28,
      errors_omitted: 26,
      errors: ['a/1.zip: invalid ZIP', 'b/<x>.cbz: unsupported extension .avif'],
    }
    const job: JobDTO = {
      id: 'j',
      kind: 'library.scan',
      status: 'succeeded',
      result: report,
      progress: 1,
      attempt: 1,
      max_attempts: 3,
      cancel_requested: false,
      created_at: '',
      updated_at: '',
    }
    const render = (child: ReturnType<typeof h>) =>
      renderToStaticMarkup(
        h(QueryClientProvider, { client: new QueryClient() }, h(I18nProvider, null, child)),
      )
    const summary = render(h(ScanSummary, { report }))
    assert.match(summary, /<details><summary>View errors<\/summary>/)
    assert.match(summary, /Showing 2 of 28 failures/)
    assert.match(summary, /a\/1.zip: invalid ZIP/)
    assert.match(summary, /b\/&lt;x&gt;.cbz: unsupported extension .avif/)
    assert.ok(render(h(JobMonitor, { initial: job })).includes(summary))
    const oversized = { ...report, failed: 500, errors: Array(500).fill('bad'), errors_omitted: 0 }
    const bounded = render(h(ScanSummary, { report: oversized }))
    assert.equal((bounded.match(/<li>/g) ?? []).length, 100)
    assert.match(bounded, /Showing 100 of 500 failures/)
    for (const status of ['running', 'succeeded']) {
      const text = render(h(JobMonitor, { initial: { ...job, status, result: { failed: 28 } } }))
      assert.match(text, /Failed 28/)
      assert.doesNotMatch(text, /<details>|Showing 0 of/)
    }
  } finally {
    await vite.close()
  }
})
