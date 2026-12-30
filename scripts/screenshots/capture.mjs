// Takes the documentation screenshots from the demo stack (compose.yml + seed.py).
// Usage: node capture.mjs [name-filter[,name-filter...]] [zh-TW|en]
import { chromium } from 'playwright-core'
import { execFileSync, spawn } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const BASE = process.env.DEMO_WEB ?? 'http://localhost:15173'
const OUT = join(here, '../../docs/assets/screenshots')
const PASSWORD = 'Demo-Screenshots-1!'
const state = JSON.parse(readFileSync(join(here, '.seed-state.json'), 'utf8'))
// Several screens can be named at once, so one run (and one sign-in per user) retakes all of them.
const filters = (process.argv[2] ?? '').split(',').filter(Boolean)
const onlyLocale = process.argv[3] ?? ''
const VIEWPORT = { width: 1440, height: 900 }

// One browser context per user, language and colour mode; the app reads all three from localStorage.
// Each user signs in once per context: the platform allows five sign-ins per user and minute.
const sessions = new Map()

async function session(browser, { user, locale, mode }) {
  const key = `${user} ${locale} ${mode}`
  if (!sessions.has(key)) sessions.set(key, await signIn(browser, { user, locale, mode }))
  return sessions.get(key)
}

async function signIn(browser, { user, locale, mode }) {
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
  await page.close()
  return context
}

// Pages that keep an event stream open never go idle, so the wait for a quiet network is capped.
async function settle(page) {
  await page.waitForLoadState('networkidle', { timeout: 4000 }).catch(() => {})
  await page.waitForTimeout(600)
}

async function shot(page, locale, name, { keepScroll = false } = {}) {
  const directory = join(OUT, locale)
  mkdirSync(directory, { recursive: true })
  await settle(page)
  // No hover tooltips, no text cursor, and nothing scrolled sideways.
  await page.mouse.move(0, 0)
  await page.evaluate((keepScroll) => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    if (!keepScroll) for (const element of document.querySelectorAll('*')) if (element.scrollLeft) element.scrollLeft = 0
  }, keepScroll)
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
  showFullMessage: /顯示完整審查訊息|Show full review messages/i,
  executeTicket: /^(整單執行|Execute ticket)$/i,
  warmUp: /預熱並估算|Warm up and estimate/i,
  adminMode: /^(管理員模式|Admin mode)$/i,
  sensitiveAccess: /^(敏感資料存取|Sensitive Access)$/i,
  continue: /^(繼續|Continue)$/i,
  manual: /^(手動|Manual)$/i,
  database: /^(資料庫|Database)$/i,
  allResources: /^(所有資源|All Resources)$/i,
  ticketResource: /^(工單|Tickets?)$/i,
  dbConnection: /^(資料庫連線|DB Connection)$/i,
  refreshSessions: /重新整理連線階段|Refresh Sessions/i,
  sourceConnection: /^(來源連線|Source connection)$/i,
  sourceDatabase: /^(來源資料庫|Source database)$/i,
  sourceTables: /^(來源資料表|Source tables)$/i,
  preview: /^(預覽|Preview)$/i,
  viewRuns: /的執行紀錄|View runs of/i,
  manage: /^(管理|Manage)$/i,
  workflowRules: /^(工作流程規則|Workflow Rules)$/i,
  queryAccess: /^(查詢權限|Query Access)$/i,
  queryAccessDuration: /查詢權限期限|Query Access Duration/i,
  ruleInstance: /查詢權限規則 1 實例|Query Access Rule 1 Instance/i,
  ruleDatabase: /查詢權限規則 1 資料庫|Query Access Rule 1 Database/i,
  ruleTable: /查詢權限規則 1 資料表|Query Access Rule 1 Table/i,
  oneMonth: /^(1 個月|1 month)$/i,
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

// Repeats an action until it stops throwing (for state that only changes when the page asks again).
async function expectEventually(action, attempts = 10) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await action()
    } catch (error) {
      if (attempt === attempts) throw error
    }
  }
}

// Opens the SQL Editor on the demo shop, runs one query and waits for a value of its result.
async function runInEditor(page, sql, expected) {
  await page.goto(`${BASE}/sql-editor`)
  await page.getByRole('button', { name: LABEL.assetSelector }).click()
  await page.getByText('demo-shop-mysql', { exact: true }).click()
  await page.getByText('shop', { exact: true }).first().click()
  await typeSQL(page, sql)
  await page.keyboard.press('ControlOrMeta+Enter')
  await page.getByText(expected).first().waitFor({ timeout: 30000 })
}

async function openTicket(page, ticketNo) {
  await page.goto(`${BASE}/tickets/${ticketNo}`)
  await page.getByText(ticketNo).first().waitFor({ timeout: 30000 })
}

// The statement table of a ticket is wider than the page; the execution mode of each statement is in its
// last column, so these screens show the table scrolled to the right with the review messages unfolded.
async function showExecutionModes(page) {
  await openTicket(page, state.tickets.ddl_plan)
  await page.getByRole('button', { name: /語句 2 執行方式|Statement 2 execution mode/ }).waitFor({ timeout: 30000 })
  // The control is an arrow beside the first line; its name changes once the messages are unfolded.
  const more = page.getByRole('button', { name: LABEL.showFullMessage })
  while (await more.count()) await more.first().click()
  await page.evaluate(() => {
    for (const table of document.querySelectorAll('table')) table.parentElement.scrollLeft = table.scrollWidth
  })
}

// Runs SQL on the demo shop database itself (not through the platform), as one of its application accounts.
function shopMySQL(user, password, sql) {
  return ['compose', '-f', join(here, 'compose.yml'), 'exec', '-T', 'shop-mysql', 'mysql', '--comments', `-u${user}`, `-p${password}`, '-D', 'shop', '-e', sql]
}

// Long-running application queries for the Session Management screen. Each ends by itself after two
// minutes at most; endDemoSessions() kills them as soon as the screenshot is taken.
const DEMO_SESSIONS = [
  ['report_job', "SELECT /* nightly revenue report */ c.tier, SUM(o.total_cents) FROM orders o JOIN customers c ON c.id = o.customer_id WHERE SLEEP(0.006) = 0 GROUP BY c.tier"],
  ['batch_worker', "SELECT /* stock reconciliation */ product_id, SUM(quantity) FROM order_items WHERE SLEEP(0.003) = 0 GROUP BY product_id"],
  ['shop_api', "SELECT /* pending orders export */ id, customer_id, total_cents FROM orders WHERE status = 'pending' AND SLEEP(0.01) = 0"],
]

function startDemoSession(index) {
  const [user, sql] = DEMO_SESSIONS[index]
  spawn('docker', shopMySQL(user, 'demo_app', sql), { stdio: 'ignore' }).on('error', () => {})
}

function endDemoSessions() {
  const users = DEMO_SESSIONS.map(([user]) => `'${user}'`).join(', ')
  const ids = execFileSync('docker', shopMySQL('root', 'demo_root', `SELECT id FROM information_schema.processlist WHERE user IN (${users})`).concat('-N'), { stdio: ['ignore', 'pipe', 'ignore'] })
    .toString().split('\n').filter(Boolean)
  if (ids.length) execFileSync('docker', shopMySQL('root', 'demo_root', ids.map((id) => `KILL ${id};`).join(' ')), { stdio: 'ignore' })
}

const MASKED_SQL = [
  'SELECT id, email, phone, display_name, tier',
  'FROM customers',
  "WHERE tier = 'gold'",
  'ORDER BY id',
  'LIMIT 20;',
].join('\n')

const ADMIN_SQL = "SELECT table_name, engine, table_rows, ROUND(data_length / 1024 / 1024, 1) AS data_mb FROM information_schema.tables WHERE table_schema = 'shop' ORDER BY table_rows DESC"

// Each entry: file name, the user who would see this screen, how to get there, and optionally another window size,
// keepScroll (do not scroll tables back to the left) and cleanup (runs after the screenshot).
const SCREENS = [
  { name: '01-dashboard', user: 'ben.lin', open: async (page) => { await page.goto(`${BASE}/dashboard`) } },
  {
    // A developer fills in a DDL ticket and runs the SQL review before submitting.
    name: '02-submit-ticket', user: 'ben.lin', height: 1370,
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
    name: '03-review-ticket', user: 'olivia.wang', height: 845,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/${state.tickets.dml_pending_review}`)
      await page.getByText(state.tickets.dml_pending_review).first().waitFor({ timeout: 30000 })
    },
  },
  {
    name: '04-ticket-detail', user: 'alice.chen', height: 700,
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
  { name: '07-slow-queries', user: 'alice.chen', height: 1100, open: async (page) => { await page.goto(`${BASE}/dba-tools/slow-queries`) } },
  { name: '08-db-connections', user: 'demo.admin', height: 395, open: async (page) => { await page.goto(`${BASE}/db-connections`) } },
  { name: '09-sql-review-rules', user: 'demo.admin', height: 1100, open: async (page) => { await page.goto(`${BASE}/sql-review-rules/mysql`) } },
  {
    // The DBA opens an approved DDL ticket: each statement has its own execution mode, next to what the review found.
    name: '10-execution-plan', user: 'alice.chen', width: 1830, height: 840, keepScroll: true,
    open: async (page) => { await showExecutionModes(page) },
  },
  {
    // The DBA changes how one statement will run.
    name: '11-execution-mode-select', user: 'alice.chen', width: 1830, height: 840, keepScroll: true,
    open: async (page) => {
      await showExecutionModes(page)
      await page.getByRole('button', { name: /語句 2 執行方式|Statement 2 execution mode/ }).click()
      await page.getByRole('option', { name: /pt-osc/ }).waitFor()
    },
  },
  {
    // The gh-ost settings of one statement.
    name: '12-online-ddl-parameters', user: 'alice.chen', width: 1830, height: 840, keepScroll: true,
    open: async (page) => {
      await showExecutionModes(page)
      await page.getByRole('button', { name: /設定語句 2 gh-ost|Configure statement 2 gh-ost/ }).click()
      await page.getByRole('dialog').waitFor()
    },
  },
  {
    // Before executing: who holds metadata locks or long transactions, and how long ADD COLUMN would block.
    // The dialog is only opened; the ticket is not executed.
    name: '13-ddl-precheck', user: 'alice.chen', height: 895,
    open: async (page) => {
      await openTicket(page, state.tickets.ddl_plan)
      await page.getByRole('button', { name: LABEL.executeTicket }).click()
      await page.getByRole('button', { name: LABEL.warmUp }).click()
      await page.getByText(/預估擋表約|expected to block about/).first().waitFor({ timeout: 60000 })
    },
  },
  {
    // An administrator switches the SQL Editor to the admin console of the selected connection.
    name: '14-sql-editor-admin-mode', user: 'demo.admin',
    open: async (page) => {
      await page.goto(`${BASE}/sql-editor`)
      await page.getByRole('button', { name: LABEL.assetSelector }).click()
      await page.getByText('demo-shop-mysql', { exact: true }).click()
      await page.getByText('shop', { exact: true }).first().click()
      await page.getByRole('button', { name: LABEL.adminMode }).click()
      await typeSQL(page, ADMIN_SQL)
      await page.keyboard.press('ControlOrMeta+Enter')
      await page.getByText('notification_log').first().waitFor({ timeout: 30000 })
    },
  },
  { name: '15-masking-rules', user: 'alice.chen', height: 1090, open: async (page) => { await page.goto(`${BASE}/masking-rules`) } },
  {
    // A developer queries customers: email and phone come back masked.
    name: '16-sql-editor-masked-result', user: 'ben.lin',
    open: async (page) => { await runInEditor(page, MASKED_SQL, 'Customer 2') },
  },
  {
    // The developer asks to see the masked columns for two hours.
    name: '17-sensitive-access-request', user: 'ben.lin',
    open: async (page) => {
      await runInEditor(page, MASKED_SQL, 'Customer 2')
      await page.getByRole('button', { name: LABEL.sensitiveAccess }).click()
      await page.getByRole('button', { name: '2h', exact: true }).click()
      await page.getByRole('button', { name: LABEL.continue }).click()
      await page.locator('#request-reason').fill('Support case: three gold customers did not get their order confirmation; I need their contact details to check the delivery log.')
    },
  },
  {
    // The security reviewer sees the request: which masked columns, for how long, and why.
    name: '18-sensitive-access-ticket', user: 'sam.wu', height: 1300,
    open: async (page) => { await openTicket(page, state.tickets.sensitive_access) },
  },
  {
    // Partitioned tables, the ones about to run out first; the first row is opened to show the suggested fix.
    name: '19-partition-check', user: 'alice.chen', height: 1090,
    open: async (page) => {
      await page.goto(`${BASE}/db-metadata/partitions`)
      await page.locator('tr[aria-expanded]').first().click()
    },
  },
  {
    // The DBA lists what is running on the shop database right now.
    name: '20-session-management', user: 'alice.chen', width: 1830, height: 762,
    open: async (page) => {
      startDemoSession(0)
      await page.goto(`${BASE}/dba-tools/sessions-management`)
      startDemoSession(1)
      await page.getByRole('button', { name: LABEL.manual }).click()
      await pick(page, LABEL.dbConnection, /demo-shop-mysql/)
      startDemoSession(2)
      await page.getByLabel('Host', { exact: true }).fill('shop-mysql')
      await page.getByLabel('Port', { exact: true }).fill('3306')
      // The list is only read on request; ask again until the last session has connected.
      await expectEventually(async () => {
        await page.getByRole('button', { name: LABEL.refreshSessions }).click()
        await page.getByText('shop_api').first().waitFor({ timeout: 2000 })
      })
    },
    cleanup: endDemoSessions,
  },
  {
    // Export preview of two table definitions; finished sync jobs are listed below.
    name: '21-table-schemas', user: 'alice.chen', height: 1050,
    open: async (page) => {
      await page.goto(`${BASE}/dba-tools/table-schemas`)
      await pick(page, LABEL.sourceConnection, /demo-shop-mysql/)
      await pick(page, LABEL.sourceDatabase, /^shop$/)
      await page.getByRole('button', { name: LABEL.sourceTables }).click()
      await page.getByRole('option', { name: /^customers$/ }).click()
      await page.getByRole('option', { name: /^stores$/ }).click()
      await page.keyboard.press('Escape')
      await page.getByRole('button', { name: LABEL.preview }).click()
      await page.locator('pre').first().waitFor({ timeout: 30000 })
    },
  },
  {
    // Archive tasks, with the run history of the first one.
    name: '22-data-archive', user: 'alice.chen', height: 640,
    open: async (page) => {
      await page.goto(`${BASE}/dba-tools/data-archive`)
      await page.getByRole('button', { name: LABEL.viewRuns }).last().click()
    },
  },
  {
    // A new export being filled in, the binlog files of the connection, and a finished job with its downloads.
    name: '23-binlog-export', user: 'alice.chen', height: 880,
    open: async (page) => {
      await page.goto(`${BASE}/dba-tools/binlog-export`)
      await pick(page, LABEL.dbConnection, /demo-shop-mysql/)
      await pick(page, LABEL.database, /^shop$/)
    },
  },
  {
    // The developer follows a change plan: stage 1 is done, stage 2 waits for the DBA, stage 3 for approval.
    name: '24-change-plan', user: 'ben.lin', height: 1030,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/change-plans/${state.change_plan}`)
      // The toggle is labelled in English in both languages.
      const show = page.getByRole('button', { name: /^Show .* SQL$/ })
      await show.first().waitFor({ timeout: 30000 })
      while (await show.count()) await show.first().click()
    },
  },
  {
    // A developer asks for query access to a table of another database for a month.
    name: '25-query-access-request', user: 'ben.lin', height: 730,
    open: async (page) => {
      await page.goto(`${BASE}/tickets/new`)
      await pick(page, LABEL.ticketType, LABEL.queryAccess)
      await page.locator('main input').nth(0).fill('Read page_views for the checkout funnel analysis')
      await page.locator('main input').nth(1).fill('Find where visitors drop out of the checkout.')
      await pick(page, LABEL.queryAccessDuration, LABEL.oneMonth)
      await pick(page, LABEL.ruleInstance, /demo-analytics-pg/)
      await pick(page, LABEL.ruleDatabase, /^analytics$/)
      await pick(page, LABEL.ruleTable, /page_views/)
    },
  },
  {
    // The developer's approved export request, with the download action.
    name: '26-export-ticket', user: 'ben.lin', height: 1075,
    open: async (page) => { await openTicket(page, state.tickets.export) },
  },
  {
    // Who approves and who executes, per ticket type and optionally per connection.
    name: '27-workflow-rules', user: 'demo.admin', height: 1245,
    open: async (page) => {
      await page.goto(`${BASE}/settings/workflow`)
      const heading = page.getByText(LABEL.workflowRules).first()
      await heading.waitFor({ timeout: 30000 })
      await settle(page)
      // Each group list shows four entries; bring the ticked ones into view, then put the rules at the top.
      await page.evaluate(() => { for (const box of document.querySelectorAll('input[type="checkbox"]:checked')) (box.closest('label') ?? box).scrollIntoView({ block: 'nearest' }) })
      await heading.evaluate((element) => element.scrollIntoView({ block: 'start' }))
    },
  },
  {
    // Auth groups, with the DBA group opened: its members, permissions and database scope.
    name: '28-users-auth-groups', user: 'demo.admin', height: 1100,
    open: async (page) => {
      await page.goto(`${BASE}/users/groups`)
      await page.getByRole('row', { name: /DBA/ }).getByRole('button', { name: LABEL.manage }).click()
      await page.getByRole('dialog').waitFor()
    },
  },
  {
    // The audit trail, narrowed to tickets (sign-ins would fill the first page otherwise).
    name: '29-audit-logs', user: 'demo.admin', height: 1066,
    open: async (page) => {
      await page.goto(`${BASE}/audit-logs`)
      await pick(page, LABEL.allResources, LABEL.ticketResource)
    },
  },
  {
    // Scheduled reports; the first one is selected to show its definition.
    name: '30-scheduled-sql-reports', user: 'demo.admin', height: 970,
    open: async (page) => {
      await page.goto(`${BASE}/scheduled-sql-reports`)
      await page.getByRole('button', { name: /^Weekly revenue by order status/ }).click()
    },
  },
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
    if (onlyLocale && run.locale !== onlyLocale) continue
    for (const screen of run.screens) {
      if (filters.length && !filters.some((filter) => screen.name.includes(filter))) continue
      // A new page per screen keeps one screen's state (open menus, scroll position) out of the next.
      const context = await session(browser, { user: screen.user, locale: run.locale, mode: run.mode })
      const page = await context.newPage()
      await page.setViewportSize({ width: screen.width ?? VIEWPORT.width, height: screen.height ?? VIEWPORT.height })
      try {
        await screen.open(page)
        await shot(page, run.locale, `${screen.name}${run.suffix}`, { keepScroll: screen.keepScroll })
      } finally {
        await screen.cleanup?.()
      }
      await page.close()
    }
  }
} finally {
  await browser.close()
}
