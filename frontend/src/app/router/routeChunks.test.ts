import { describe, expect, it } from 'vitest'
import { pageLoaders, routeChunkLoader } from './routeChunks'

// The table decides which page starts downloading while the session is still
// being verified. A wrong match downloads the wrong page and the right one
// still waits, so the overlapping ticket paths are the ones worth pinning.
describe('routeChunkLoader', () => {
  it('字面路徑優先於 :id，不會把新增工單當成工單詳情', () => {
    expect(routeChunkLoader('/tickets/new')).toBe(pageLoaders.newTicket)
    expect(routeChunkLoader('/tickets/change-plans')).toBe(pageLoaders.tickets)
    expect(routeChunkLoader('/tickets/change-plans/new')).toBe(pageLoaders.changePlanCreate)
    expect(routeChunkLoader('/tickets/change-plans/12')).toBe(pageLoaders.changePlanDetail)
    expect(routeChunkLoader('/tickets/DDL-20261217-0001')).toBe(pageLoaders.ticketDetail)
  })

  it('子路由對到所屬頁面', () => {
    expect(routeChunkLoader('/users/groups')).toBe(pageLoaders.users)
    expect(routeChunkLoader('/db-connections/7/accounts')).toBe(pageLoaders.dbConnectionDetail)
    expect(routeChunkLoader('/db-connections')).toBe(pageLoaders.dbConnections)
    expect(routeChunkLoader('/settings/slow-query')).toBe(pageLoaders.slowQuerySettings)
    expect(routeChunkLoader('/settings/workflow')).toBe(pageLoaders.settings)
    expect(routeChunkLoader('/sql-review-rules/postgresql')).toBe(pageLoaders.sqlReviewRules)
  })

  it('登入頁與未知路徑不預先下載任何頁面', () => {
    expect(routeChunkLoader('/login')).toBeNull()
    expect(routeChunkLoader('/nope')).toBeNull()
  })
})
