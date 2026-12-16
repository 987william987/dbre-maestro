// Takes the documentation screenshots from the demo stack (compose.yml + seed.py).
// Usage: node capture.mjs [name-filter]
import { chromium } from 'playwright-core'
import { mkdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const BASE = process.env.DEMO_WEB ?? 'http://localhost:15173'
const OUT = join(here, '../../docs/assets/screenshots')
const PASSWORD = 'Demo-Screenshots-1!'
const state = JSON.parse(readFileSync(join(here, '.seed-state.json'), 'utf8'))
const filter = process.argv[2] ?? ''
const VIEWPORT = { width: 1440, height: 900 }

// One browser context per user, language and colour mode; the app reads all three from localStorage.
async function session(browser, { user, locale, mode }) {
  const context = await browser.newContext({ viewport: VIEWPORT, deviceScaleFactor: 1.5, locale: locale === 'en' ? 'en-US' : 'zh-TW', timezoneId: 'Asia/Taipei' })
  await context.addInitScript(([language, themeMode]) => {
    window.localStorage.setItem('dbre-language', language)
    window.localStorage.setItem('dbre-theme-mode', themeMode)
    window.localStorage.setItem('dbre-theme-preset', 'ocean')
  }, [locale, mode])
  const page = await context.newPage()
  await page.goto(`${BASE}/login`)
  await page.locator('input').nth(0).fill(user)
  await page.locator('input[type="password"]').fill(PASSWORD)
  await page.locator('button[type="submit"]').click()
  await page.waitForURL((url) => !url.pathname.startsWith('/login'), { timeout: 20000 })
  return { context, page }
}

async function settle(page) {
  await page.waitForLoadState('networkidle').catch(() => {})
  await page.waitForTimeout(600)
}

async function shot(page, locale, name) {
  const directory = join(OUT, locale)
  mkdirSync(directory, { recursive: true })
  await settle(page)
  // No hover tooltips, no text cursor, and nothing scrolled sideways.
  await page.mouse.move(0, 0)
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    for (const element of document.querySelectorAll('*')) if (element.scrollLeft) element.scrollLeft = 0
  })
  await page.waitForTimeout(200)
  await page.screenshot({ path: join(directory, `${name}.png`) })
  console.log(`${locale}/${name}.png`)
}

// Controls are found by their accessible name in either language.
const LABEL = {
  ticketType: /工單類型|ticket type/i,
  targetInstance: /目標實例|target instance/i,
  targetDatabase: /目標資料庫|target database/i,
  sqlReview: /SQL 審查|SQL Review/i,
  assetSelector: /資產選擇器|Asset Selector/i,
}

async function pick(page, button, option) {
  await page.getByRole('button', { name: button }).first().click()
  await page.getByRole('option', { name: option }).first().click()
  await page.waitForTimeout(300)
}

// Replaces the content of the CodeMirror editor on the page.
async function typeSQL(page, sql) {
  await page.locator('.cm-content').first().click()
  await page.keyboard.press('ControlOrMeta+A')
  await page.keyboard.insertText(sql)
}

const NEW_TICKET_SQL = [
  "ALTER TABLE orders",
  "  ADD COLUMN delivery_window VARCHAR(32) NOT NULL DEFAULT ''",
  "  COMMENT 'promised delivery window';",
  "ALTER TABLE orders",
  "  ADD INDEX idx_orders_delivery_window (delivery_window);",
  "ALTER TABLE orders",
  "  MODIFY COLUMN status VARCHAR(8) NOT NULL DEFAULT 'pending'",
  "  COMMENT 'order status';",
].join('\n')

const EDITOR_SQL = [
  'SELECT status,',
  '       COUNT(*) AS orders,',
  '       ROUND(SUM(total_cents) / 100, 2) AS revenue_usd',
  'FROM orders',
  'GROUP BY status',
  'ORDER BY orders DESC;',
].join('\n')

// Each entry: file name, the user who would see this screen, how to get there, and optionally a taller window.
const SCREENS = [
  { name: '01-dashboard', user: 'ben.lin', open: async (page) => { await page.goto(`${BASE}/dashboard`) } },
  {
    // A developer fills in a DDL ticket and runs the SQL review before submitting.
    name: '02-submit-ticket', user: 'ben.lin', height: 1500,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/new`)
      await page.locator('main input').nth(0).fill('Add a delivery window to orders')
      await page.locator('main input').nth(1).fill('Couriers need the promised delivery window on each order.')
      await pick(page, LABEL.ticketType, /^DDL$/)
      await pick(page, LABEL.targetInstance, /demo-shop-mysql/)
      await pick(page, LABEL.targetDatabase, /^shop$/)
      await typeSQL(page, NEW_TICKET_SQL)
      await page.getByRole('button', { name: LABEL.sqlReview }).click()
      await page.locator('table').first().waitFor({ timeout: 60000 })
    },
  },
  {
    // The data owner opens a ticket that waits for approval.
    name: '03-review-ticket', user: 'olivia.wang', height: 960,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/${state.tickets.dml_pending_review}`)
      await page.getByText(state.tickets.dml_pending_review).first().waitFor({ timeout: 30000 })
    },
  },
  {
    name: '04-ticket-detail', user: 'alice.chen', height: 940,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/${state.tickets.ddl_completed}`)
      await page.getByText(state.tickets.ddl_completed).first().waitFor({ timeout: 30000 })
    },
  },
  {
    name: '05-sql-editor', user: 'ben.lin',
    open: async (page) => {
      await page.goto(`${BASE}/sql-editor`)
      await page.getByRole('button', { name: LABEL.assetSelector }).click()
      await page.getByText('demo-shop-mysql', { exact: true }).click()
      await page.getByText('shop', { exact: true }).first().click()
      await typeSQL(page, EDITOR_SQL)
      await page.keyboard.press('ControlOrMeta+Enter')
      await page.getByText('cancelled').first().waitFor({ timeout: 30000 })
    },
  },
  { name: '06-db-metadata', user: 'alice.chen', open: async (page) => { await page.goto(`${BASE}/db-metadata/objects`) } },
  { name: '07-slow-queries', user: 'alice.chen', height: 1500, open: async (page) => { await page.goto(`${BASE}/dba-tools/slow-queries`) } },
  { name: '08-db-connections', user: 'demo.admin', height: 620, open: async (page) => { await page.goto(`${BASE}/db-connections`) } },
  { name: '09-sql-review-rules', user: 'demo.admin', height: 1100, open: async (page) => { await page.goto(`${BASE}/sql-review-rules/mysql`) } },
]

// Every screen in both languages (light); the dashboard also in dark.
const RUNS = [
  { locale: 'zh-TW', mode: 'light', suffix: '', screens: SCREENS },
  { locale: 'en', mode: 'light', suffix: '', screens: SCREENS },
  { locale: 'zh-TW', mode: 'dark', suffix: '-dark', screens: SCREENS.filter((screen) => screen.name === '01-dashboard') },
  { locale: 'en', mode: 'dark', suffix: '-dark', screens: SCREENS.filter((screen) => screen.name === '01-dashboard') },
]

// The dev server needs a moment after the containers start.
for (let attempt = 0; ; attempt++) {
  const ready = await fetch(`${BASE}/login`).then((response) => response.ok).catch(() => false)
  if (ready) break
  if (attempt > 60) throw new Error(`the demo frontend at ${BASE} did not come up`)
  await new Promise((resolve) => setTimeout(resolve, 2000))
}

const browser = await chromium.launch({ channel: 'chrome' })
try {
  for (const run of RUNS) {
    for (const screen of run.screens) {
      if (filter && !screen.name.includes(filter)) continue
      // A fresh login per screen keeps one screen's state (open menus, scroll position) out of the next.
      const { context, page } = await session(browser, { user: screen.user, locale: run.locale, mode: run.mode })
      await page.setViewportSize({ width: VIEWPORT.width, height: screen.height ?? VIEWPORT.height })
      await screen.open(page)
      await shot(page, run.locale, `${screen.name}${run.suffix}`)
      await context.close()
    }
  }
} finally {
  await browser.close()
}
