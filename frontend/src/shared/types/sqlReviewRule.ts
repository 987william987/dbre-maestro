export type SQLReviewRuleEngine = 'mysql' | 'postgresql'

export type SQLReviewRule = {
  id: number
  rule_name: string
  /** Database type the rule applies to; each engine has its own settings. */
  engine?: SQLReviewRuleEngine
  category?: string
  severity?: 'error' | 'warning'
  enabled: boolean
  threshold?: number | null
  description: string
  updated_by?: number | null
  updated_at: string
}
