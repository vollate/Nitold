// Invoked by TestM1E2E against its disposable TLS origin. No request mocking.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { chromium } from 'playwright-core'

const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN || execFileSync('which', ['google-chrome'], { encoding: 'utf8' }).trim(),
})
try {
  const context = await browser.newContext({ ignoreHTTPSErrors: true, locale: 'en-US' })
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  const origin = process.argv[2]
  await page.goto(origin + '/login')
  await page.locator('html[lang="en"]').getByRole('heading', { name: 'Welcome back' }).waitFor()
  await page.getByLabel('Username').fill('manager')
  await page.getByLabel('Password').fill('secret')
  await page.getByRole('button', { name: /Sign in/ }).click()
  const book = page.getByRole('link', { name: 'Read comic-a' })
  await book.waitFor()
  assert.equal(await page.getByRole('link', { name: 'Read folder-b' }).count(), 0)
  // Simulate missing browser storage but a valid cookie. Real Origin and
  // CSRF recovery must still work before the reader can POST /open or PUT /progress.
  await page.evaluate(() => localStorage.removeItem('nitold.csrf_token'))
  const tab = await context.newPage()
  const rotated = tab.waitForResponse((r) => r.url().endsWith('/auth/csrf'))
  await tab.goto(new URL(await book.getAttribute('href'), origin).href)
  assert.equal((await rotated).status(), 200)
  const first = tab.getByAltText('Page 1', { exact: true })
  await first.waitFor()
  await first.evaluate((image) => image.decode())
  assert.equal(await first.evaluate((image) => image.naturalWidth), 641)
  const saved = tab.waitForResponse((r) => r.url().endsWith('/progress') && r.ok())
  await tab.keyboard.press('ArrowLeft')
  await saved
  await tab.reload()
  await tab.getByAltText('Page 2', { exact: true }).waitFor()
} finally {
  await browser.close()
}
