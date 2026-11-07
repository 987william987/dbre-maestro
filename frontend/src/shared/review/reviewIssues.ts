import { i18n } from '@/shared/i18n/i18n'

// One line of a SQL review result. Code and params let the UI render it in the viewer's language; text is
// the backend's canonical message, shown as written when there is no code (system or MySQL errors) or no
// translation for it.
export type ReviewIssue = {
  level?: 'error' | 'warn' | 'note' | ''
  code?: string
  params?: Record<string, unknown>
  text: string
}

const REBUILD_KEY = 'reviewIssues.ddl_table_rebuild'

function rebuildRows(rows: unknown) {
  return typeof rows === 'number' ? i18n.t(`${REBUILD_KEY}.rows.known`, { rows }) : i18n.t(`${REBUILD_KEY}.rows.unknown`)
}

function translatedText(issue: ReviewIssue) {
  const code = issue.code
  if (!code) return issue.text
  const params = issue.params ?? {}
  // The INPLACE message is composed from parts so every language can order them naturally.
  if (code === 'ddl_table_rebuild.inplace') {
    const detailKey = `${REBUILD_KEY}.inplace.detail.${String(params.detail)}`
    if (!i18n.exists(`${REBUILD_KEY}.inplace.message`) || !i18n.exists(detailKey)) return issue.text
    const advice = params.advice ? i18n.t(`${REBUILD_KEY}.inplace.advice.${String(params.advice)}`, params) : ''
    return i18n.t(`${REBUILD_KEY}.inplace.message`, { detail: i18n.t(detailKey, params), rows: rebuildRows(params.rows), advice })
  }
  if (code === 'ddl_table_rebuild.copy') {
    return i18n.exists(`${REBUILD_KEY}.copy`) ? i18n.t(`${REBUILD_KEY}.copy`, { rows: rebuildRows(params.rows) }) : issue.text
  }
  const key = `reviewIssues.${code}`
  return i18n.exists(key) ? i18n.t(key, params) : issue.text
}

// reviewIssueLine renders an issue as a review message line; the [error]/[warn] prefix drives its color.
export function reviewIssueLine(issue: ReviewIssue) {
  const text = translatedText(issue)
  if (issue.level === 'error') return `[error] ${text}`
  if (issue.level === 'warn') return `[warn] ${text}`
  return text
}

// reviewIssuesOf returns a result's issues, or its message split into plain lines for records saved before
// issues existed.
export function reviewIssuesOf(result: { issues?: ReviewIssue[] | null; message?: string | null }, separator: RegExp = /\n/): ReviewIssue[] {
  if (result.issues && result.issues.length > 0) return [...result.issues]
  return (result.message ?? '')
    .split(separator)
    .map((line) => line.trim())
    .filter(Boolean)
    .map((text) => ({ text }))
}
