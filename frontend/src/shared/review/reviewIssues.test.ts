import { afterEach, describe, expect, it } from 'vitest'
import { i18n } from '@/shared/i18n/i18n'
import { reviewIssueLine, reviewIssuesOf, type ReviewIssue } from './reviewIssues'

// The backend stores the zh-TW text; these issues mirror what it sends for a rebuild warning.
const inplace: ReviewIssue = {
  level: 'warn',
  code: 'ddl_table_rebuild.inplace',
  params: { detail: 'no_rebuild', lock: 'NONE', rows: 20086, threshold: 5000000 },
  text: 'MySQL 將以 INPLACE 執行（LOCK=NONE，不重建表；不擋寫入，但耗時與 IO 隨表大小增加）',
}

describe('reviewIssueLine', () => {
  afterEach(async () => {
    await i18n.changeLanguage('en')
  })

  // Review messages used to be stored text, so an English UI showed Chinese findings.
  it('依目前語系組成訊息，zh-TW 與後端原文一致', async () => {
    await i18n.changeLanguage('en')
    expect(reviewIssueLine(inplace)).toBe('[warn] MySQL will run this with INPLACE (LOCK=NONE, no table rebuild; writes are not blocked, but time and IO grow with table size)')
    await i18n.changeLanguage('zh-TW')
    expect(reviewIssueLine(inplace)).toBe(`[warn] ${inplace.text}`)
    await i18n.changeLanguage('zh-CN')
    expect(reviewIssueLine(inplace)).toContain('MySQL 将以 INPLACE 执行')
  })

  // The rows column already shows the row count, so rebuild messages do not repeat it.
  it('組合訊息的建議段落會翻譯，且不重複顯示列數', async () => {
    await i18n.changeLanguage('en')
    const unknownRows = { ...inplace, params: { ...inplace.params, rows: null, advice: 'rows_unknown' } }
    expect(reviewIssueLine(unknownRows)).toContain('table size). Table row count is unavailable; use gh-ost / pt-osc above 5000000 rows')
    expect(reviewIssueLine({ level: 'error', code: 'ddl_table_rebuild.copy', params: { rows: 10 }, text: 'x' })).toBe('[error] MySQL will run this with COPY: the whole table is rebuilt and writes are blocked throughout. Use gh-ost / pt-osc instead')
    await i18n.changeLanguage('zh-TW')
    const unknownRebuild = reviewIssueLine({ ...inplace, params: { ...inplace.params, detail: 'rebuild_unknown' } })
    expect(unknownRebuild).toBe('[warn] MySQL 將以 INPLACE 執行（LOCK=NONE，無法判斷是否重建表；不擋寫入，但耗時與 IO 隨表大小增加）')
  })

  // System and MySQL errors carry no code, and a code this build does not know must not show a raw key.
  it('沒有代碼或沒有翻譯時顯示後端原文', () => {
    expect(reviewIssueLine({ text: "Error 1146: Table 'app.t' doesn't exist" })).toBe("Error 1146: Table 'app.t' doesn't exist")
    expect(reviewIssueLine({ level: 'warn', code: 'future_rule', text: '新規則' })).toBe('[warn] 新規則')
    expect(reviewIssueLine({ level: 'note', code: 'ddl_algorithm.instant', text: 'x' })).toBe('Execution: INSTANT (metadata only, no table rebuild)')
  })
})

describe('reviewIssuesOf', () => {
  it('舊紀錄沒有 issues 時把 message 拆成原文行，且不改動傳入的 issues', () => {
    expect(reviewIssuesOf({ message: '[warn] a\n[error] b' })).toEqual([{ text: '[warn] a' }, { text: '[error] b' }])
    const issues: ReviewIssue[] = [{ text: 'a' }]
    reviewIssuesOf({ issues }).push({ text: 'b' })
    expect(issues).toHaveLength(1)
  })
})
