import { useEffect, useMemo, useState } from 'react'
import { Loader2, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useParams } from 'react-router-dom'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import type { SQLReviewRule, SQLReviewRuleEngine } from '@/shared/types/sqlReviewRule'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { PageTabs } from '@/shared/ui/PageTabs'
import { Switch } from '@/shared/ui/Switch'
import { useToast } from '@/shared/ui/ToastContext'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
} from '@/shared/ui/DataTable'
import { listSQLReviewRules, patchSQLReviewRule } from '@/modules/sql-review-rules/api'
import { i18n } from '@/shared/i18n/i18n'

type RuleSeverity = 'error' | 'warning'
type RuleCategory = 'engine' | 'table' | 'statement' | 'naming' | 'column' | 'schema' | 'database' | 'index' | 'system'
type DraftMap = Record<string, { enabled: boolean; threshold: string; severity: RuleSeverity }>

const RULE_METADATA: Record<string, { description: string; thresholdEditable: boolean; category: RuleCategory }> = {
  ddl_no_comment: {
    description: 'Require CREATE TABLE statements to include a table comment.',
    thresholdEditable: false,
    category: 'table',
  },
  dml_no_where: {
    description: 'Require UPDATE and DELETE statements to include a WHERE clause.',
    thresholdEditable: false,
    category: 'statement',
  },
  full_table_scan: {
    description: 'Block queries when EXPLAIN detects a full table scan.',
    thresholdEditable: false,
    category: 'statement',
  },
  high_row_count: {
    description: 'Block queries when EXPLAIN estimated rows exceed the configured threshold.',
    thresholdEditable: true,
    category: 'statement',
  },
  require_utf8mb4: {
    description: 'Require CREATE TABLE statements to use utf8mb4.',
    thresholdEditable: false,
    category: 'system',
  },
  require_innodb: {
    description: 'Require CREATE TABLE statements to use the InnoDB storage engine.',
    thresholdEditable: false,
    category: 'engine',
  },
  require_primary_key: {
    description: 'Require every newly created table to include a primary key.',
    thresholdEditable: false,
    category: 'table',
  },
  prohibit_foreign_key: {
    description: 'Keep referential integrity in the application layer instead of using foreign key constraints.',
    thresholdEditable: false,
    category: 'table',
  },
  prohibit_trigger: { description: 'Prohibit MySQL triggers.', thresholdEditable: false, category: 'system' },
  prohibit_stored_function: { description: 'Prohibit MySQL stored functions.', thresholdEditable: false, category: 'system' },
  prohibit_stored_procedure: { description: 'Prohibit MySQL stored procedures.', thresholdEditable: false, category: 'system' },
  prohibit_view: { description: 'Prohibit creating MySQL views.', thresholdEditable: false, category: 'system' },
  prohibit_event: { description: 'Prohibit MySQL scheduled events.', thresholdEditable: false, category: 'system' },
  prohibit_reserved_column_name: { description: 'Prohibit MySQL reserved words as column names.', thresholdEditable: false, category: 'naming' },
  prohibit_ddl_algorithm_lock: { description: 'DDL must not specify ALGORITHM or LOCK; DBAs choose how to execute.', thresholdEditable: false, category: 'statement' },
  pg_blocking_ddl: { description: 'PostgreSQL: report DDL that blocks writes or reads on an existing table for its whole run (CREATE INDEX without CONCURRENTLY, constraints without NOT VALID, ALTER COLUMN TYPE, SET NOT NULL, REINDEX / REFRESH MATERIALIZED VIEW without CONCURRENTLY) and suggest the non-blocking form.', thresholdEditable: false, category: 'statement' },
  ddl_table_rebuild: { description: 'Report DDL that MySQL will not run INSTANT (INPLACE/COPY); suggest gh-ost / pt-osc for COPY and for INPLACE above the row threshold.', thresholdEditable: true, category: 'statement' },
  alter_add_not_null_without_default: { description: 'Columns added to existing tables must not be NOT NULL without a DEFAULT.', thresholdEditable: false, category: 'column' },
  require_standard_columns: { description: 'CREATE TABLE must include id, db_created_at, db_updated_at and is_deleted.', thresholdEditable: false, category: 'table' },
  require_bigint_unsigned_primary_key: { description: 'The primary key must be BIGINT UNSIGNED AUTO_INCREMENT.', thresholdEditable: false, category: 'table' },
  require_column_comment: { description: 'Every column must have a COMMENT.', thresholdEditable: false, category: 'column' },
  require_column_not_null: { description: 'Columns should be NOT NULL with a sensible default.', thresholdEditable: false, category: 'column' },
  prohibit_blob_type: { description: 'Prohibit BLOB columns.', thresholdEditable: false, category: 'column' },
  prohibit_float_double_type: { description: 'Prohibit FLOAT/DOUBLE columns; use DECIMAL.', thresholdEditable: false, category: 'column' },
  prohibit_enum_type: { description: 'Prohibit ENUM columns; use TINYINT.', thresholdEditable: false, category: 'column' },
  prohibit_timestamp_type: { description: 'Prohibit TIMESTAMP columns; use DATETIME(3).', thresholdEditable: false, category: 'column' },
  prohibit_utf8mb3: { description: 'Prohibit utf8 (utf8mb3); use utf8mb4.', thresholdEditable: false, category: 'system' },
  require_table_collation: { description: 'CREATE TABLE must declare COLLATE utf8mb4_0900_ai_ci.', thresholdEditable: false, category: 'system' },
  prohibit_column_charset: { description: 'Columns should inherit the table charset/collation.', thresholdEditable: false, category: 'column' },
  naming_lowercase_snake_case: { description: 'Table and column names must be lowercase snake_case.', thresholdEditable: false, category: 'naming' },
  naming_index_prefix: { description: 'Index names must start with idx_ (unique: uk_).', thresholdEditable: false, category: 'naming' },
  prohibit_reserved_table_name: { description: 'Prohibit MySQL reserved words as table names.', thresholdEditable: false, category: 'naming' },
  max_index_count: { description: 'Warn when a table would exceed the configured number of secondary indexes.', thresholdEditable: true, category: 'index' },
  max_composite_index_columns: { description: 'Warn when a new composite index exceeds the configured number of columns.', thresholdEditable: true, category: 'index' },
  prohibit_redundant_index: { description: 'Prohibit duplicate or redundant indexes.', thresholdEditable: false, category: 'index' },
  max_text_index_prefix_length: { description: 'Warn when an index on a TEXT/BLOB column uses a prefix longer than the configured length.', thresholdEditable: true, category: 'index' },
}

const RULE_CATEGORIES: ('all' | RuleCategory)[] = ['all', 'engine', 'table', 'statement', 'naming', 'column', 'schema', 'database', 'index', 'system']

const PAGE_SIZE = 20
const ENGINE_TABS = [
  { key: 'mysql', label: 'MySQL' },
  { key: 'postgresql', label: 'PostgreSQL' },
  { key: 'redis', label: 'Redis' },
] as const

export function SQLReviewRulesPage() {
  const { t } = useTranslation()
  const { engine } = useParams()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const [rules, setRules] = useState<SQLReviewRule[]>([])
  const [selectedCategory, setSelectedCategory] = useState<'all' | RuleCategory>('all')
  const [offset, setOffset] = useState(0)
  const [drafts, setDrafts] = useState<DraftMap>({})
  const [loading, setLoading] = useState(true)
  const [savingRuleName, setSavingRuleName] = useState<string | null>(null)
  const [error, setError] = useState('')
  const currentEngine = engine === 'postgresql' || engine === 'redis' ? engine : 'mysql'
  // MySQL and PostgreSQL rules are set separately; Redis has no review rules yet.
  const ruleEngine = currentEngine === 'redis' ? null : currentEngine

  useEffect(() => {
    setOffset(0)
    setSelectedCategory('all')
    if (ruleEngine) {
      void loadRules(ruleEngine)
    } else {
      setRules([])
      setLoading(false)
    }
  }, [ruleEngine])

  async function loadRules(targetEngine: SQLReviewRuleEngine) {
    setLoading(true)
    setError('')
    try {
      const response = await listSQLReviewRules(targetEngine)
      setRules(response.rules)
      setDrafts(
        Object.fromEntries(
          response.rules.map((rule) => [
            rule.rule_name,
            {
              enabled: rule.enabled,
              threshold: rule.threshold == null ? '' : String(rule.threshold),
              severity: rule.severity ?? 'error',
            },
          ]),
        ),
      )
    } catch (loadError) {
      setError(loadError instanceof ApiError ? loadError.message : i18n.t('sqlReviewRulesPage.errors.load'))
    } finally {
      setLoading(false)
    }
  }

  async function handleSave(rule: SQLReviewRule) {
    if (!canWrite || !ruleEngine) {
      return
    }
    const draft = drafts[rule.rule_name]
    if (!draft) {
      return
    }

    setSavingRuleName(rule.rule_name)
    setError('')
    try {
      const payload: { enabled?: boolean; threshold?: number | null; severity?: RuleSeverity } = {}
      const thresholdEditable = isThresholdEditable(rule.rule_name)
      if (draft.enabled !== rule.enabled) {
        payload.enabled = draft.enabled
      }
      if (thresholdEditable) {
        const nextThreshold = draft.threshold.trim() === '' ? null : Number(draft.threshold)
        if ((rule.threshold ?? null) !== nextThreshold) {
          payload.threshold = nextThreshold
        }
      }
      if (draft.severity !== (rule.severity ?? 'error')) {
        payload.severity = draft.severity
      }

      if (Object.keys(payload).length === 0) {
        pushToast(t('sqlReviewRulesPage.messages.noChanges'), 'info')
        return
      }

      const updated = await patchSQLReviewRule(ruleEngine, rule.rule_name, payload)
      setRules((current) => current.map((item) => (item.rule_name === rule.rule_name ? updated : item)))
      setDrafts((current) => ({
        ...current,
        [rule.rule_name]: {
          enabled: updated.enabled,
          threshold: updated.threshold == null ? '' : String(updated.threshold),
          severity: updated.severity ?? 'error',
        },
      }))
      pushToast(t('sqlReviewRulesPage.messages.updated'), 'success')
    } catch (saveError) {
      setError(saveError instanceof ApiError ? saveError.message : t('sqlReviewRulesPage.errors.update'))
    } finally {
      setSavingRuleName(null)
    }
  }

  const visibleRules = useMemo(
    () => rules.filter((rule) => selectedCategory === 'all' || getRuleCategory(rule) === selectedCategory),
    [rules, selectedCategory],
  )
  const pagedRules = useMemo(() => visibleRules.slice(offset, offset + PAGE_SIZE), [offset, visibleRules])
  const canWrite = user?.permissions.includes('sql_review.write') ?? false

  useEffect(() => {
    if (offset > 0 && offset >= visibleRules.length) {
      setOffset(Math.max(0, Math.floor((Math.max(visibleRules.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [offset, visibleRules.length])

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <PageTabs
        items={ENGINE_TABS.map((tab) => ({
          key: tab.key,
          label: tab.label,
          to: `/sql-review-rules/${tab.key}`,
        }))}
      />

      {error ? <InlineAlert>{error}</InlineAlert> : null}

      {ruleEngine === null ? (
        <div className="flex min-h-[220px] items-center justify-center rounded-xl border border-border bg-panel shadow-soft text-[13px] text-muted">
          {t('sqlReviewRulesPage.enginePending.redis')}
        </div>
      ) : (
      <DataTableSurface>
          <div className="flex min-h-11 items-center gap-1 overflow-x-auto border-b border-border px-3 py-2">
            {RULE_CATEGORIES.map((category) => {
              const count = rules.filter((rule) => category === 'all' || getRuleCategory(rule) === category).length
              if (category !== 'all' && count === 0) {
                return null
              }
              const selected = selectedCategory === category
              return (
                <button
                  key={category}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => {
                    setSelectedCategory(category)
                    setOffset(0)
                  }}
                  className={`inline-flex h-8 shrink-0 items-center gap-1.5 border-b-2 px-2 text-[12px] font-semibold transition ${selected ? 'border-accent text-accent' : 'border-transparent text-muted hover:text-ink'}`}
                >
                  {t(`sqlReviewRulesPage.categories.${category}`)}
                  <span className="tabular-nums text-[11px] text-faint">{count}</span>
                </button>
              )
            })}
          </div>
          {loading ? (
            <LoadingBlock message={t('sqlReviewRulesPage.loading')} className="m-4 min-h-[220px] rounded-xl border-border bg-panel" />
          ) : rules.length === 0 ? (
            <div className="flex h-[220px] items-center justify-center text-[12px] text-muted">{t('sqlReviewRulesPage.empty')}</div>
          ) : (
            <DataTableScroll>
            <DataTable className="min-w-[920px]">
              <DataTableHead>
                <tr>
                  <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.rule')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.description')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.severity')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.enabled')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.threshold')}</DataTableHeaderCell>
                  {canWrite ? <DataTableHeaderCell>{t('sqlReviewRulesPage.columns.action')}</DataTableHeaderCell> : null}
                </tr>
              </DataTableHead>
              <DataTableBody>
                {pagedRules.map((rule) => {
                  const draft = drafts[rule.rule_name]
                  return (
                    <DataTableRow key={rule.rule_name}>
                      <DataTableCell>{rule.rule_name}</DataTableCell>
                      <DataTableCell>
                        {getRuleDescription(rule, t)}
                        {/* Turning this rule off silently disables automatic mode selection for DDL tickets. */}
                        {rule.rule_name === 'ddl_table_rebuild' && draft && !draft.enabled ? (
                          <p role="alert" className="mt-1 text-[12px] leading-5 text-amber-700 dark:text-amber-300">{t('sqlReviewRulesPage.tableRebuildDisabledWarning')}</p>
                        ) : null}
                      </DataTableCell>
                      <DataTableCell>
                        <div className="inline-flex h-8 overflow-hidden rounded-md border border-border bg-panel">
                          {(['error', 'warning'] as const).map((severity) => {
                            const selected = (draft?.severity ?? 'error') === severity
                            return (
                              <button
                                key={severity}
                                type="button"
                                aria-label={t('sqlReviewRulesPage.severityAria', { rule: rule.rule_name, severity })}
                                aria-pressed={selected}
                                disabled={!canWrite || savingRuleName === rule.rule_name}
                                onClick={() => setDrafts((current) => ({
                                  ...current,
                                  [rule.rule_name]: { ...current[rule.rule_name], severity },
                                }))}
                                className={`min-w-[66px] px-2 text-[11px] font-semibold capitalize transition disabled:cursor-not-allowed disabled:opacity-60 ${selected ? severity === 'error' ? 'bg-red-50 text-danger dark:bg-red-950/40' : 'bg-amber-50 text-amber-700 dark:bg-amber-950/40 dark:text-amber-300' : 'text-muted hover:bg-panel-soft'}`}
                              >
                                {t(`sqlReviewRulesPage.severity.${severity}`)}
                              </button>
                            )
                          })}
                        </div>
                      </DataTableCell>
                      <DataTableCell>
                        <div className="inline-flex items-center gap-3">
                          <Switch
                            ariaLabel={t('sqlReviewRulesPage.enabledAria', { rule: rule.rule_name })}
                            checked={draft?.enabled ?? false}
                            disabled={!canWrite || savingRuleName === rule.rule_name}
                            onChange={(checked) =>
                              setDrafts((current) => ({
                                ...current,
                                [rule.rule_name]: {
                                  ...current[rule.rule_name],
                                  enabled: checked,
                                },
                              }))
                            }
                          />
                          <span>{t(draft?.enabled ? 'sqlReviewRulesPage.enabled' : 'sqlReviewRulesPage.disabled')}</span>
                        </div>
                      </DataTableCell>
                      <DataTableCell>
                        {isThresholdEditable(rule.rule_name) ? (
                          <input
                            value={draft?.threshold ?? ''}
                            disabled={!canWrite}
                            onChange={(event) =>
                              setDrafts((current) => ({
                                ...current,
                                [rule.rule_name]: {
                                  ...current[rule.rule_name],
                                  threshold: event.target.value,
                                },
                              }))
                            }
                            className="h-9 w-[120px] rounded-md border border-border bg-panel px-3 text-[12px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            placeholder={t(`sqlReviewRulesPage.thresholdLabels.${rule.rule_name}`, { defaultValue: t('sqlReviewRulesPage.rowLimit') })}
                            aria-label={t('sqlReviewRulesPage.thresholdAria', { rule: rule.rule_name })}
                          />
                        ) : (
                          <input
                            value="N/A"
                            disabled
                            readOnly
                            aria-label={t('sqlReviewRulesPage.thresholdNotApplicable', { rule: rule.rule_name })}
                            className="h-9 w-[120px] cursor-not-allowed rounded-md border border-border bg-panel-soft px-3 text-[12px] font-medium text-muted outline-none disabled:cursor-not-allowed disabled:opacity-100"
                          />
                        )}
                      </DataTableCell>
                      {canWrite ? (
                      <DataTableCell>
                        <button
                          type="button"
                          onClick={() => void handleSave(rule)}
                          disabled={!canWrite || savingRuleName === rule.rule_name}
                          className="inline-flex h-8 items-center justify-center gap-1 rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                        >
                          {savingRuleName === rule.rule_name ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ShieldCheck className="h-3.5 w-3.5" />}
                          {t('sqlReviewRulesPage.save')}
                        </button>
                      </DataTableCell>
                      ) : null}
                    </DataTableRow>
                  )
                })}
              </DataTableBody>
            </DataTable>
            </DataTableScroll>
          )}
      </DataTableSurface>
      )}

      {ruleEngine ? (
        <Pagination
          offset={offset}
          pageSize={PAGE_SIZE}
          count={pagedRules.length}
          total={visibleRules.length}
          onChange={setOffset}
        />
      ) : null}

    </div>
  )
}

function getRuleDescription(rule: SQLReviewRule, t: (key: string) => string) {
  return RULE_METADATA[rule.rule_name] ? t(`sqlReviewRulesPage.descriptions.${rule.rule_name}`) : rule.description
}

function isThresholdEditable(ruleName: string) {
  return RULE_METADATA[ruleName]?.thresholdEditable ?? false
}

function getRuleCategory(rule: SQLReviewRule): RuleCategory {
  const category = rule.category ?? RULE_METADATA[rule.rule_name]?.category
  return RULE_CATEGORIES.includes(category as RuleCategory) && category !== 'all' ? category as RuleCategory : 'statement'
}
