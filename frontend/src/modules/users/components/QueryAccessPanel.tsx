import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { Loader2, Plus, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { listMetadata } from '@/modules/sql-editor/api'
import { createQueryAccessRulesBatch, updateQueryAccessRule, type QueryAccessRule } from '@/modules/users/api'
import { PickList } from '@/modules/users/components/PickList'
import { ApiError } from '@/shared/api/client'
import type { QueryAccessEffect } from '@/shared/types/ticket'
import { DropdownSelect, type DropdownOptionGroup } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { Switch } from '@/shared/ui/Switch'
import { useDismissablePanel } from '@/shared/ui/useDismissablePanel'

/** How many rules one save may create; the server enforces the same number. */
export const QUERY_ACCESS_BATCH_LIMIT = 200

type Scope = { key: number; connectionID: string; database: string; allTables: boolean; tables: string[] }
type Subject = { id: string; label: string }

const emptyScope = (key: number): Scope => ({ key, connectionID: '', database: '*', allTables: true, tables: [] })

/** One "connection + database + tables" entry. It loads the names it offers itself, when they are needed. */
function ScopeRow({ scope, index, single, removable, disabled, connectionOptions, onChange, onRemove }: {
  scope: Scope
  index: number
  /** Editing one existing rule: one table, picked from a dropdown. */
  single: boolean
  removable: boolean
  disabled: boolean
  connectionOptions: DropdownOptionGroup[]
  onChange: (patch: Partial<Scope>) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const [databases, setDatabases] = useState<string[]>([])
  const [tables, setTables] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const connectionID = Number(scope.connectionID)
  const namesTables = scope.database !== '*' && (single || !scope.allTables)

  useEffect(() => {
    if (!connectionID) {
      setDatabases([])
      return
    }
    let active = true
    setLoading(true)
    listMetadata(connectionID)
      .then((response) => {
        if (!active) return
        setDatabases(response.items
          .filter((item) => item.kind === 'database' || item.kind === 'schema' || item.kind === 'redis_db')
          .map((item) => item.database || item.schema || item.name)
          .filter((name, position, values) => name.trim() !== '' && values.indexOf(name) === position))
      })
      .catch(() => active && setDatabases([]))
      .finally(() => active && setLoading(false))
    return () => { active = false }
  }, [connectionID])

  useEffect(() => {
    if (!connectionID || !namesTables) {
      setTables([])
      return
    }
    let active = true
    setLoading(true)
    listMetadata(connectionID, { database: scope.database })
      .then((response) => {
        if (!active) return
        setTables(response.items.filter((item) => item.kind === 'table').map((item) => item.name).filter((name, position, values) => name.trim() !== '' && values.indexOf(name) === position))
      })
      .catch(() => active && setTables([]))
      .finally(() => active && setLoading(false))
    return () => { active = false }
  }, [connectionID, namesTables, scope.database])

  const databaseOptions = [
    { value: '*', label: `${t('usersPage.queryAccess.allDatabases')} (*)` },
    ...(scope.database !== '*' && !databases.includes(scope.database) ? [{ value: scope.database, label: scope.database }] : []),
    ...databases.map((database) => ({ value: database, label: database })),
  ]
  // A rule being edited may name a table the metadata no longer lists; keep it selectable.
  const knownTables = [...scope.tables.filter((table) => !tables.includes(table)), ...tables]
  const name = t('usersPage.queryAccess.panel.scope', { number: index + 1 })

  return (
    <section aria-label={name} className="grid gap-3 rounded-lg border border-border px-3 py-3">
      <div className="flex items-center justify-between gap-2">
        <p className="text-[12px] font-semibold text-ink">{name}</p>
        <div className="flex items-center gap-2">
          {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" aria-label={t('usersPage.queryAccess.loading')} /> : null}
          {removable ? (
            <button type="button" onClick={onRemove} disabled={disabled} aria-label={t('usersPage.queryAccess.panel.removeScope', { number: index + 1 })} className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-border text-muted transition hover:bg-panel-soft hover:text-danger disabled:opacity-50">
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          ) : null}
        </div>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid min-w-0 gap-1.5 text-[12px] font-medium text-muted">
          {t('usersPage.queryAccess.connection')}
          <DropdownSelect ariaLabel={`${name} ${t('usersPage.queryAccess.connection')}`} value={scope.connectionID} disabled={disabled} searchable menuClassName="max-h-[320px] overflow-y-auto"
            onChange={(value) => onChange({ connectionID: value, database: '*', allTables: true, tables: [] })}
            options={[{ value: '', label: t('usersPage.queryAccess.notSelected') }, ...connectionOptions]} />
        </label>
        <label className="grid min-w-0 gap-1.5 text-[12px] font-medium text-muted">
          {t('usersPage.queryAccess.database')}
          <DropdownSelect ariaLabel={`${name} ${t('usersPage.queryAccess.database')}`} value={scope.database} disabled={disabled || !connectionID} searchable menuClassName="max-h-[320px] overflow-y-auto"
            onChange={(value) => onChange({ database: value, allTables: true, tables: [] })} options={databaseOptions} />
        </label>
      </div>
      {single ? (
        <label className="grid min-w-0 gap-1.5 text-[12px] font-medium text-muted">
          {t('usersPage.queryAccess.table')}
          <DropdownSelect ariaLabel={`${name} ${t('usersPage.queryAccess.table')}`} value={scope.allTables ? '*' : scope.tables[0] ?? '*'} disabled={disabled || !connectionID || scope.database === '*'} searchable menuClassName="max-h-[320px] overflow-y-auto"
            onChange={(value) => onChange(value === '*' ? { allTables: true, tables: [] } : { allTables: false, tables: [value] })}
            options={[{ value: '*', label: `${t('usersPage.queryAccess.allTables')} (*)` }, ...knownTables.map((table) => ({ value: table, label: table }))]} />
        </label>
      ) : scope.database === '*' ? (
        <p className="text-[11px] text-muted">{t('usersPage.queryAccess.panel.allDatabasesHelp')}</p>
      ) : (
        <>
          <label className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2">
            <span className="text-[12px] font-semibold text-ink">{t('usersPage.queryAccess.allTables')} (*)</span>
            <Switch checked={scope.allTables} disabled={disabled} onChange={(allTables) => onChange({ allTables, tables: [] })} ariaLabel={`${name} ${t('usersPage.queryAccess.allTables')}`} />
          </label>
          {!scope.allTables ? (
            <PickList label={`${name} ${t('usersPage.queryAccess.table')}`} mono searchPlaceholder={t('usersPage.queryAccess.panel.searchTables')} disabled={disabled}
              groups={[{ label: scope.database, items: knownTables.map((table) => ({ id: table, label: table })) }]} selected={scope.tables}
              onToggle={(table, checked) => onChange({ tables: checked ? [...scope.tables, table] : scope.tables.filter((item) => item !== table) })} />
          ) : null}
        </>
      )}
    </section>
  )
}

/**
 * The panel for granting query access by hand. Creating takes several subjects and several scopes and makes
 * one rule for each combination; editing changes the one rule it was opened for.
 */
export function QueryAccessPanel({ rule, users, authGroups, connectionOptions, durationOptions, initialDuration, onClose, onSaved }: {
  /** The rule being edited; null creates new ones. */
  rule: QueryAccessRule | null
  users: Subject[]
  authGroups: Subject[]
  connectionOptions: DropdownOptionGroup[]
  durationOptions: Array<{ value: string; label: string }>
  /** Minutes left on the rule being edited, as one of the duration options. */
  initialDuration: string
  onClose: () => void
  onSaved: (message: string) => void
}) {
  const { t } = useTranslation()
  const [subjectType, setSubjectType] = useState<'user' | 'auth_group'>(rule?.subject_type ?? 'user')
  const [subjectIDs, setSubjectIDs] = useState<string[]>(rule ? [String(rule.subject_id)] : [])
  const [effect, setEffect] = useState<QueryAccessEffect>(rule?.effect ?? 'allow')
  const [duration, setDuration] = useState(initialDuration)
  const [scopes, setScopes] = useState<Scope[]>(() => [rule
    ? { key: 0, connectionID: String(rule.connection_id), database: rule.database_pattern, allTables: rule.table_pattern === '*', tables: rule.table_pattern === '*' ? [] : [rule.table_pattern] }
    : emptyScope(0)])
  const [nextKey, setNextKey] = useState(1)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [touched, setTouched] = useState(false)

  const subjects = subjectType === 'user' ? users : authGroups
  const ruleCount = useMemo(() => subjectIDs.length * scopes.reduce((sum, scope) => sum + (scope.allTables || scope.database === '*' ? 1 : scope.tables.length), 0), [scopes, subjectIDs.length])
  const incomplete = subjectIDs.length === 0 || scopes.some((scope) => scope.connectionID === '' || (scope.database !== '*' && !scope.allTables && scope.tables.length === 0))
  const tooMany = ruleCount > QUERY_ACCESS_BATCH_LIMIT
  const change = <T,>(setter: (value: T) => void) => (value: T) => { setTouched(true); setter(value) }
  const patchScope = (key: number, patch: Partial<Scope>) => { setTouched(true); setScopes((current) => current.map((scope) => scope.key === key ? { ...scope, ...patch } : scope)) }
  const dismiss = useDismissablePanel({ open: true, onClose, busy: saving, dirty: touched })

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (incomplete || tooMany) return
    setSaving(true)
    setError('')
    try {
      if (rule) {
        const scope = scopes[0]
        await updateQueryAccessRule(rule.id, {
          subject_type: subjectType, subject_id: Number(subjectIDs[0]), effect, connection_id: Number(scope.connectionID),
          database_pattern: scope.database, table_pattern: scope.allTables || scope.database === '*' ? '*' : scope.tables[0], duration_minutes: Number(duration),
        })
        onSaved(t('usersPage.queryAccess.updated'))
        return
      }
      const result = await createQueryAccessRulesBatch({
        subject_type: subjectType, subject_ids: subjectIDs.map(Number), effect, duration_minutes: Number(duration),
        scopes: scopes.map((scope) => ({ connection_id: Number(scope.connectionID), database_pattern: scope.database, table_patterns: scope.allTables || scope.database === '*' ? ['*'] : scope.tables })),
      })
      onSaved(result.skipped.length > 0
        ? t('usersPage.queryAccess.panel.createdSkipped', { created: result.created.length, skipped: result.skipped.length })
        : t('usersPage.queryAccess.panel.created', { count: result.created.length }))
    } catch (saveError) {
      setError(saveError instanceof ApiError ? saveError.message : t('usersPage.queryAccess.saveError'))
    } finally {
      setSaving(false)
    }
  }

  const title = rule ? t('usersPage.queryAccess.edit', { id: rule.id }) : t('usersPage.queryAccess.panel.create')
  return (
    <>
      <div className="fixed inset-0 z-[110] flex justify-end bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4" {...dismiss.backdropProps}>
        <div role="dialog" aria-modal="true" aria-labelledby="query-access-panel-title" className="flex h-full w-full max-w-[760px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]" {...dismiss.panelProps}>
          <div className="flex items-start justify-between border-b border-border/80 px-5 py-4">
            <div className="min-w-0">
              <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{t('usersPage.tabs.queryAccess')}</p>
              <h3 id="query-access-panel-title" className="mt-1 truncate text-[20px] font-bold tracking-[-0.03em] text-ink">{title}</h3>
            </div>
            <button type="button" onClick={dismiss.requestClose} aria-label={t('common.actions.close')} className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink">
              <X className="h-4 w-4" />
            </button>
          </div>

          <form id="query-access-form" onSubmit={(event) => void handleSubmit(event)} className="grid min-h-0 flex-1 content-start gap-4 overflow-y-auto px-5 py-4">
            <p className="text-[12px] text-muted">{t('usersPage.queryAccess.help')}</p>

            <section className="grid gap-3" aria-label={t('usersPage.queryAccess.panel.who')}>
              <p className="text-[12px] font-semibold text-ink">{t('usersPage.queryAccess.panel.who')}</p>
              <label className="grid max-w-[240px] gap-1.5 text-[12px] font-medium text-muted">
                {t('usersPage.queryAccess.subjectType')}
                <DropdownSelect ariaLabel={t('usersPage.queryAccess.subjectType')} value={subjectType} disabled={saving}
                  onChange={(value) => { setTouched(true); setSubjectType(value as 'user' | 'auth_group'); setSubjectIDs([]) }}
                  options={[{ value: 'user', label: t('usersPage.queryAccess.user') }, { value: 'auth_group', label: t('usersPage.queryAccess.authGroup') }]} />
              </label>
              {rule ? (
                <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                  {t('usersPage.queryAccess.subject')}
                  <DropdownSelect ariaLabel={t('usersPage.queryAccess.subject')} value={subjectIDs[0] ?? ''} disabled={saving} searchable menuClassName="max-h-[320px] overflow-y-auto"
                    onChange={(value) => change(setSubjectIDs)(value ? [value] : [])}
                    options={[{ value: '', label: t('usersPage.queryAccess.notSelected') }, ...subjects.map((subject) => ({ value: subject.id, label: subject.label }))]} />
                </label>
              ) : (
                <PickList label={t('usersPage.queryAccess.subject')} searchPlaceholder={t('usersPage.queryAccess.panel.searchSubjects')} disabled={saving}
                  groups={[{ label: t(subjectType === 'user' ? 'usersPage.queryAccess.user' : 'usersPage.queryAccess.authGroup'), items: subjects }]} selected={subjectIDs}
                  onToggle={(id, checked) => change(setSubjectIDs)(checked ? [...subjectIDs, id] : subjectIDs.filter((item) => item !== id))} />
              )}
            </section>

            <section className="grid gap-3 sm:grid-cols-2" aria-label={t('usersPage.queryAccess.panel.how')}>
              <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                {t('usersPage.queryAccess.effect')}
                <DropdownSelect ariaLabel={t('usersPage.queryAccess.effect')} value={effect} disabled={saving} onChange={(value) => change(setEffect)(value as QueryAccessEffect)}
                  options={[{ value: 'allow', label: t('usersPage.queryAccess.allow') }, { value: 'deny', label: t('usersPage.queryAccess.deny') }]} />
              </label>
              <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                {t('usersPage.queryAccess.duration')}
                <DropdownSelect ariaLabel={t('usersPage.queryAccess.duration')} value={duration} disabled={saving} onChange={change(setDuration)} options={durationOptions} />
              </label>
            </section>

            <section className="grid gap-3" aria-label={t('usersPage.queryAccess.panel.where')}>
              <p className="text-[12px] font-semibold text-ink">{t('usersPage.queryAccess.panel.where')}</p>
              {scopes.map((scope, index) => (
                <ScopeRow key={scope.key} scope={scope} index={index} single={rule !== null} removable={!rule && scopes.length > 1} disabled={saving} connectionOptions={connectionOptions}
                  onChange={(patch) => patchScope(scope.key, patch)} onRemove={() => { setTouched(true); setScopes((current) => current.filter((item) => item.key !== scope.key)) }} />
              ))}
              {!rule ? (
                <button type="button" disabled={saving} onClick={() => { setTouched(true); setScopes((current) => [...current, emptyScope(nextKey)]); setNextKey((key) => key + 1) }} className="inline-flex h-9 w-fit items-center gap-2 rounded-lg border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:opacity-50">
                  <Plus className="h-4 w-4" />
                  {t('usersPage.queryAccess.panel.addScope')}
                </button>
              ) : null}
            </section>
          </form>

          <div className="border-t border-border/80 bg-panel px-5 py-3">
            {error ? <InlineAlert className="mb-3">{error}</InlineAlert> : null}
            {tooMany ? <InlineAlert tone="warning" className="mb-3">{t('usersPage.queryAccess.panel.tooMany', { count: ruleCount, max: QUERY_ACCESS_BATCH_LIMIT })}</InlineAlert> : null}
            <div className="flex items-center justify-between gap-3">
              <p className="text-[12px] text-muted">
                {rule ? t('usersPage.queryAccess.panel.editFooter') : incomplete ? t('usersPage.queryAccess.panel.incomplete') : t('usersPage.queryAccess.panel.willCreate', { count: ruleCount })}
              </p>
              <button type="submit" form="query-access-form" disabled={saving || incomplete || tooMany || (rule !== null && !touched)} className="inline-flex h-10 min-w-[160px] shrink-0 items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:opacity-50">
                {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {rule ? t('usersPage.queryAccess.save') : t('usersPage.queryAccess.panel.create')}
              </button>
            </div>
          </div>
        </div>
      </div>
      {dismiss.discardDialog}
    </>
  )
}
