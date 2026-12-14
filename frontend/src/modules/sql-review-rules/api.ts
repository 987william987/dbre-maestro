import { apiClient } from '@/shared/api/client'
import type { SQLReviewRule, SQLReviewRuleEngine } from '@/shared/types/sqlReviewRule'

type SQLReviewRulesResponse = {
  rules: SQLReviewRule[]
}

type PatchSQLReviewRulePayload = {
  enabled?: boolean
  threshold?: number | null
  severity?: 'error' | 'warning'
}

export async function listSQLReviewRules(engine: SQLReviewRuleEngine) {
  const response = await apiClient.get<SQLReviewRulesResponse>(`/sql-review-rules?engine=${engine}`)
  return {
    ...response,
    rules: Array.isArray(response.rules) ? response.rules : [],
  }
}

export function patchSQLReviewRule(engine: SQLReviewRuleEngine, name: string, payload: PatchSQLReviewRulePayload) {
  return apiClient.patch<SQLReviewRule>(`/sql-review-rules/${encodeURIComponent(name)}?engine=${engine}`, payload)
}
