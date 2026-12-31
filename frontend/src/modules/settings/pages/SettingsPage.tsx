import { useEffect, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Plus, Save, Trash2 } from 'lucide-react'
import { listAuthGroups } from '@/modules/auth-groups/api'
import { SettingsSectionTabs } from '@/modules/settings/components/SettingsSectionTabs'
import type { SettingsSection } from '@/modules/settings/components/SettingsSectionTabs'
import { getSettings, listSettingsDBConnections, listSettingsUsers, patchSettings, previewWorkflowRules } from '@/modules/settings/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { i18n } from '@/shared/i18n/i18n'
import type { AuthGroupSummary } from '@/shared/types/authGroup'
import type { DBConnection } from '@/shared/types/dbConnection'
import type { ApprovalPolicy, PlatformSettings, WorkflowRule, WorkflowRulePreview } from '@/shared/types/settings'
import { groupConnectionOptions } from '@/shared/lib/connectionOptions'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { PickList } from '@/shared/ui/PickList'
import type { PickListGroup } from '@/shared/ui/PickList'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { Switch } from '@/shared/ui/Switch'
import { useToast } from '@/shared/ui/ToastContext'

type SettingsForm = {
  larkAppID: string
  larkAppSecret: string
  larkAppSecretConfigured: boolean
  larkInteractiveCardsEnabled: boolean
  larkCardCallbackMode: 'http' | 'long_connection'
  larkCardVerificationToken: string
  larkCardVerificationTokenConfigured: boolean
  larkOAuthEnabled: boolean
  larkOAuthSite: 'lark' | 'feishu'
  larkOAuthRedirectURL: string
  ssoOIDCEnabled: boolean
  ssoOIDCDisplayName: string
  ssoOIDCIssuerURL: string
  ssoOIDCClientID: string
  ssoOIDCClientSecret: string
  ssoOIDCClientSecretConfigured: boolean
  ssoOIDCRedirectURL: string
  ssoOIDCScopes: string
  ssoOIDCTrustMFA: boolean
  cloudflareEnabled: boolean
  cloudflareDisplayName: string
  cloudflareIssuerURL: string
  cloudflareClientID: string
  cloudflareClientSecret: string
  cloudflareClientSecretConfigured: boolean
  cloudflareRedirectURL: string
  sqlEditorAppTimeoutSeconds: string
  sqlEditorAdminAppTimeoutSeconds: string
  sqlEditorMySQLMaxExecutionTimeMs: string
  sqlEditorPostgresStatementTimeoutMs: string
  sqlEditorMaxConcurrentQueriesPerUser: string
  sqlEditorQueriesPerMinutePerUser: string
  sqlEditorMaxConcurrentQueriesPerAgent: string
  sqlEditorQueriesPerMinutePerAgent: string
  agentUnmaskedRetentionMinutes: string
  sqlExportAppTimeoutSeconds: string
  sqlExportMySQLMaxExecutionTimeMs: string
  sqlExportPostgresStatementTimeoutMs: string
  mysqlRollbackEnabled: boolean
  mysqlRollbackEngine: PlatformSettings['mysql_rollback_engine']
  mysqlRollbackMy2SQLPath: string
  mysqlRollbackGenerationTimeoutSeconds: string
  mysqlRollbackMaxSQLBytes: string
  ddlGhostEnabled: boolean
  ddlPTOSCEnabled: boolean
  ddlNativeLockWaitTimeoutSeconds: string
  ddlNativeLockWaitMaxRetries: string
  ddlNativePrecheckLongTrxSeconds: string
  dataArchiveEnabled: boolean
  changePlanCreationEnabled: boolean
  inventoryEnabled: boolean
  inventoryRegions: string
  inventoryEngines: string
  inventoryCron: string
  objectEnabled: boolean
  objectConnectionIDs: number[]
  objectCron: string
  partitionAlertDays: string
  partitionSuggestCount: string
  snowflakeEpochMs: string
  snowflakeShift: string
  accountEnabled: boolean
  accountConnectionIDs: number[]
  accountCron: string
  cronTimezone: string
  approvalPolicies: ApprovalPolicy[]
  workflowRules: WorkflowRule[]
  multiStepBypassUserIDs: number[]
  multiStepBypassAuthGroups: string[]
  selfReviewBypassUserIDs: number[]
  selfReviewBypassAuthGroups: string[]
  selfExecuteBypassUserIDs: number[]
  selfExecuteBypassAuthGroups: string[]
}

const WORKFLOW_TICKET_TYPES: Array<WorkflowRule['ticket_type']> = [
  'ddl',
  'dml',
  'redis_command',
  'query_access',
  'sql_export',
  'sensitive_query_access',
]

const WORKFLOW_REVIEW_PERMISSIONS: Record<WorkflowRule['ticket_type'], string[]> = {
  ddl: ['tickets.review'],
  dml: ['tickets.review'],
  redis_command: ['tickets.review'],
  query_access: ['tickets.review'],
  sql_export: ['sql_editor.export_review'],
  sensitive_query_access: ['sql_editor.sensitive_review'],
}

const MYSQL_ROLLBACK_ENGINES: PlatformSettings['mysql_rollback_engine'][] = ['hybrid', 'prior_backup', 'my2sql']

export function SettingsPage({ section = 'workflow' }: { section?: SettingsSection }) {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const canWrite = user?.permissions.includes('settings.write') ?? false
  const [settings, setSettings] = useState<PlatformSettings | null>(null)
  // Fields an environment variable sets: shown with the environment's value and read-only here.
  const locked = (key: string) => settings?.env_locked_fields?.includes(key) ?? false
  const [form, setForm] = useState<SettingsForm | null>(null)
  const [connections, setConnections] = useState<Array<Pick<DBConnection, 'id' | 'name' | 'db_type' | 'host' | 'port'>>>([])
  // The connections a scan can include, grouped by engine for the pick lists. Account scans read native
  // accounts and grants, which only MySQL and PostgreSQL have.
  const objectScanGroups = useMemo(() => connectionPickGroups(connections), [connections])
  const accountScanGroups = useMemo(
    () => connectionPickGroups(connections.filter((connection) => connection.db_type === 'mysql' || connection.db_type === 'postgres')),
    [connections],
  )
  const [authGroups, setAuthGroups] = useState<AuthGroupSummary[]>([])
  const [users, setUsers] = useState<Array<{ id: number; username: string }>>([])
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [workflowPreviews, setWorkflowPreviews] = useState<WorkflowRulePreview[]>([])
  const isProduction = settings?.app_env === 'production'
  const workflowIssues = form
    ? findWorkflowRuleIssues(toPayload(settings, form, connections).workflow_rules, authGroups, settings?.app_env === 'production', connections, t)
    : []

  useEffect(() => {
    let active = true

    async function bootstrap() {
      setLoading(true)
      setError('')
      try {
        const [settingsResponse, connectionsResponse, authGroupsResponse, usersResponse] = await Promise.all([
          getSettings(),
          listSettingsDBConnections(),
          listAuthGroups(),
          listSettingsUsers(),
        ])
        if (active) {
          setSettings(settingsResponse)
          setForm(toForm(settingsResponse))
          setConnections(connectionsResponse.connections)
          setAuthGroups(authGroupsResponse.auth_groups)
          setUsers(usersResponse.users)
        }
      } catch (loadError) {
        if (active) {
          setError(loadError instanceof ApiError ? loadError.message : i18n.t('settingsPage.errors.load'))
        }
      } finally {
        if (active) {
          setLoading(false)
        }
      }
    }

    void bootstrap()

    return () => {
      active = false
    }
  }, [])

  const workflowRules = form?.workflowRules
  const firstPreviewRequestedRef = useRef(false)

  useEffect(() => {
    if (!workflowRules || workflowRules.length === 0) {
      setWorkflowPreviews([])
      return
    }
    let active = true
    // The delay exists so editing a rule does not recompute on every keystroke.
    // The first preview after the page loads has nothing to wait for.
    const delay = firstPreviewRequestedRef.current ? 250 : 0
    const timer = window.setTimeout(() => {
      firstPreviewRequestedRef.current = true
      previewWorkflowRules(workflowRules)
        .then((response) => {
          if (active) {
            setWorkflowPreviews(response.previews)
          }
        })
        .catch(() => {
          if (active) {
            setWorkflowPreviews([])
          }
        })
    }, delay)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [workflowRules])

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canWrite) {
      return
    }
    if (!form) {
      return
    }

    setSaving(true)
    setError('')
    try {
      const payload = toPayload(settings, form, connections)
      const issues = findWorkflowRuleIssues(payload.workflow_rules, authGroups, settings?.app_env === 'production', connections, t)
      if (issues.length > 0) {
        setError(t('settingsPage.workflow.incomplete', { issues: issues.join(', ') }))
        return
      }
      const saved = await patchSettings(payload)
      setSettings(saved)
      setForm(toForm(saved))
      pushToast(t('settingsPage.messages.updated'), 'success')
    } catch (saveError) {
      setError(saveError instanceof ApiError ? saveError.message : t('settingsPage.errors.update'))
    } finally {
      setSaving(false)
    }
  }

  function updateWorkflowRule(index: number, patch: Partial<WorkflowRule>) {
    setForm((current) => {
      if (!current) {
        return current
      }
      return {
        ...current,
        workflowRules: current.workflowRules.map((rule, itemIndex) => itemIndex === index ? normalizeWorkflowRulePatch({ ...rule, ...patch }) : rule),
      }
    })
  }

  function addWorkflowRule() {
    setForm((current) => current ? {
      ...current,
      workflowRules: [
        ...current.workflowRules,
        {
          rule_name: 'New Workflow Rule',
          ticket_type: 'ddl',
          db_connection_id: null,
          export_sensitivity: null,
          approval_enabled: true,
          execution_mode: 'manual',
          approval_auth_groups: ['data_owner'],
          executor_auth_groups: ['dba'],
          priority: 100,
          enabled: true,
        },
      ],
    } : current)
  }

  function removeWorkflowRule(index: number) {
    setForm((current) => current ? {
      ...current,
      workflowRules: current.workflowRules.filter((_, itemIndex) => itemIndex !== index),
    } : current)
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}

      <SettingsSectionTabs />

      {loading || !form ? (
        <LoadingBlock message={t('settingsPage.loading')} className="min-h-[320px] rounded-xl border-border bg-panel" />
      ) : (
        <form
          onSubmit={(event) => {
            void handleSubmit(event)
          }}
          className="grid gap-3"
        >
          <fieldset disabled={!canWrite || saving} className="grid gap-3 disabled:opacity-100">
          <section className={`${section === 'workflow' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.workflow.safetyTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.workflow.safetyHelp')}</p>
            </div>
            <div className="grid gap-5 px-4 py-4 xl:grid-cols-3">
              <div className="grid gap-3">
                <p className="text-[13px] font-medium text-ink">{t('settingsPage.workflow.sameReviewExecute')}</p>
                <Checklist title={t('settingsPage.workflow.bypassGroups')} emptyMessage={t('settingsPage.workflow.noGroups')} items={authGroups.map((group) => ({ id: group.name, label: group.label }))} selectedIDs={form.multiStepBypassAuthGroups} onChange={(ids) => setForm((current) => current ? { ...current, multiStepBypassAuthGroups: ids } : current)} />
                <Checklist title={t('settingsPage.workflow.bypassUsers')} emptyMessage={t('settingsPage.workflow.noUsers')} items={users.map((item) => ({ id: item.id, label: item.username }))} selectedIDs={form.multiStepBypassUserIDs} onChange={(ids) => setForm((current) => current ? { ...current, multiStepBypassUserIDs: ids } : current)} />
              </div>
              <div className="grid gap-3">
                <p className="text-[13px] font-medium text-ink">{t('settingsPage.workflow.reviewOwn')}</p>
                <Checklist title={t('settingsPage.workflow.bypassGroups')} emptyMessage={t('settingsPage.workflow.noGroups')} items={authGroups.map((group) => ({ id: group.name, label: group.label }))} selectedIDs={form.selfReviewBypassAuthGroups} onChange={(ids) => setForm((current) => current ? { ...current, selfReviewBypassAuthGroups: ids } : current)} />
                <Checklist title={t('settingsPage.workflow.bypassUsers')} emptyMessage={t('settingsPage.workflow.noUsers')} items={users.map((item) => ({ id: item.id, label: item.username }))} selectedIDs={form.selfReviewBypassUserIDs} onChange={(ids) => setForm((current) => current ? { ...current, selfReviewBypassUserIDs: ids } : current)} />
              </div>
              <div className="grid gap-3">
                <p className="text-[13px] font-medium text-ink">{t('settingsPage.workflow.executeOwn')}</p>
                <Checklist title={t('settingsPage.workflow.bypassGroups')} emptyMessage={t('settingsPage.workflow.noGroups')} items={authGroups.map((group) => ({ id: group.name, label: group.label }))} selectedIDs={form.selfExecuteBypassAuthGroups} onChange={(ids) => setForm((current) => current ? { ...current, selfExecuteBypassAuthGroups: ids } : current)} />
                <Checklist title={t('settingsPage.workflow.bypassUsers')} emptyMessage={t('settingsPage.workflow.noUsers')} items={users.map((item) => ({ id: item.id, label: item.username }))} selectedIDs={form.selfExecuteBypassUserIDs} onChange={(ids) => setForm((current) => current ? { ...current, selfExecuteBypassUserIDs: ids } : current)} />
              </div>
            </div>
          </section>

          <section className={`${section === 'integrations' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.integrations.larkTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.integrations.larkHelp')}</p>
              <EnvLockedNotice keys={['lark_app_id', 'lark_app_secret', 'lark_oauth_enabled', 'lark_oauth_site', 'lark_oauth_redirect_url']} locked={locked} />
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <Field
                label={t('settingsPage.integrations.larkAppID')}
                value={form.larkAppID}
                disabled={locked('lark_app_id')}
                onChange={(value) => setForm((current) => current ? { ...current, larkAppID: value } : current)}
                placeholder="cli_xxxxxxxxxxxxx"
              />
              <Field
                label={t('settingsPage.integrations.secretLabel', { label: 'Lark App Secret', configured: form.larkAppSecretConfigured ? t('settingsPage.integrations.configured') : '' })}
                value={form.larkAppSecret}
                disabled={locked('lark_app_secret')}
                onChange={(value) => setForm((current) => current ? { ...current, larkAppSecret: value } : current)}
                placeholder={form.larkAppSecretConfigured ? t('settingsPage.integrations.keepSecret') : t('settingsPage.integrations.enterAppSecret')}
                type="password"
              />
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.integrations.cardsEnabled')}
                  checked={form.larkInteractiveCardsEnabled}
                  onChange={(checked) => setForm((current) => current ? { ...current, larkInteractiveCardsEnabled: checked } : current)}
                />
                {t('settingsPage.integrations.cardsEnabled')}
              </label>
              <label className="grid gap-1.5">
                <span className="text-[12px] font-medium text-muted">{t('settingsPage.integrations.callbackMode')}</span>
                <DropdownSelect
                  ariaLabel={t('settingsPage.integrations.callbackMode')}
                  value={form.larkCardCallbackMode}
                  onChange={(value) => setForm((current) => current ? { ...current, larkCardCallbackMode: value === 'long_connection' ? 'long_connection' : 'http' } : current)}
                  options={[
                    { value: 'long_connection', label: t('settingsPage.integrations.longConnection') },
                    { value: 'http', label: t('settingsPage.integrations.httpCallback') },
                  ]}
                />
                <span className="text-[12px] leading-5 text-muted">
                  {form.larkCardCallbackMode === 'long_connection'
                    ? t('settingsPage.integrations.longConnectionHelp')
                    : t('settingsPage.integrations.httpCallbackHelp')}
                </span>
              </label>
              {form.larkCardCallbackMode === 'http' ? (
                <Field
                  label={t('settingsPage.integrations.secretLabel', { label: t('settingsPage.integrations.verificationToken'), configured: form.larkCardVerificationTokenConfigured ? t('settingsPage.integrations.configured') : '' })}
                  value={form.larkCardVerificationToken}
                  onChange={(value) => setForm((current) => current ? { ...current, larkCardVerificationToken: value } : current)}
                  placeholder={form.larkCardVerificationTokenConfigured ? t('settingsPage.integrations.keepToken') : t('settingsPage.integrations.enterToken')}
                  type="password"
                />
              ) : null}
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.integrations.larkOAuthEnabled')}
                  checked={form.larkOAuthEnabled}
                  disabled={locked('lark_oauth_enabled')}
                  onChange={(checked) => setForm((current) => current ? { ...current, larkOAuthEnabled: checked } : current)}
                />
                {t('settingsPage.integrations.larkOAuthEnabled')}
              </label>
              <label className="grid gap-1.5">
                <span className="text-[12px] font-medium text-muted">{t('settingsPage.integrations.larkSite')}</span>
                <DropdownSelect
                  ariaLabel={t('settingsPage.integrations.larkSite')}
                  value={form.larkOAuthSite}
                  disabled={locked('lark_oauth_site')}
                  onChange={(value) => setForm((current) => current ? { ...current, larkOAuthSite: value === 'feishu' ? 'feishu' : 'lark' } : current)}
                  options={[
                    { value: 'lark', label: 'Lark' },
                    { value: 'feishu', label: 'Feishu' },
                  ]}
                />
              </label>
              <div className="md:col-span-2">
                <Field
                  label={t('settingsPage.integrations.oauthRedirectURL')}
                  value={form.larkOAuthRedirectURL}
                  disabled={locked('lark_oauth_redirect_url')}
                  onChange={(value) => setForm((current) => current ? { ...current, larkOAuthRedirectURL: value } : current)}
                  placeholder="https://maestro.example.com/api/auth/lark/login/callback"
                />
              </div>
            </div>
          </section>

          <section className={`${section === 'integrations' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.integrations.oidcTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.integrations.oidcHelp')}</p>
              <EnvLockedNotice keys={['sso_oidc_enabled', 'sso_oidc_trust_mfa', 'sso_oidc_display_name', 'sso_oidc_client_id', 'sso_oidc_client_secret', 'sso_oidc_scopes', 'sso_oidc_issuer_url', 'sso_oidc_redirect_url']} locked={locked} />
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.integrations.oidcEnabled')}
                  checked={form.ssoOIDCEnabled}
                  disabled={locked('sso_oidc_enabled')}
                  onChange={(checked) => setForm((current) => current ? { ...current, ssoOIDCEnabled: checked } : current)}
                />
                {t('settingsPage.integrations.oidcEnabled')}
              </label>
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.integrations.trustMFA')}
                  checked={form.ssoOIDCTrustMFA}
                  disabled={locked('sso_oidc_trust_mfa')}
                  onChange={(checked) => setForm((current) => current ? { ...current, ssoOIDCTrustMFA: checked } : current)}
                />
                {t('settingsPage.integrations.trustMFA')}
              </label>
              <Field
                label={t('settingsPage.integrations.displayName')}
                value={form.ssoOIDCDisplayName}
                disabled={locked('sso_oidc_display_name')}
                onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCDisplayName: value } : current)}
                placeholder="Authentik"
              />
              <Field
                label={t('settingsPage.integrations.clientID')}
                value={form.ssoOIDCClientID}
                disabled={locked('sso_oidc_client_id')}
                onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCClientID: value } : current)}
              />
              <Field
                label={t('settingsPage.integrations.secretLabel', { label: t('settingsPage.integrations.clientSecret'), configured: form.ssoOIDCClientSecretConfigured ? t('settingsPage.integrations.configured') : '' })}
                value={form.ssoOIDCClientSecret}
                disabled={locked('sso_oidc_client_secret')}
                onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCClientSecret: value } : current)}
                placeholder={form.ssoOIDCClientSecretConfigured ? t('settingsPage.integrations.keepSecret') : t('settingsPage.integrations.enterClientSecret')}
                type="password"
              />
              <Field
                label={t('settingsPage.integrations.scopes')}
                value={form.ssoOIDCScopes}
                disabled={locked('sso_oidc_scopes')}
                onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCScopes: value } : current)}
                placeholder="openid, profile, email, dbre"
              />
              <div className="md:col-span-2">
                <Field
                  label={t('settingsPage.integrations.issuerURL')}
                  value={form.ssoOIDCIssuerURL}
                  disabled={locked('sso_oidc_issuer_url')}
                  onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCIssuerURL: value } : current)}
                  placeholder="https://auth.example.com/application/o/dbre-maestro"
                />
              </div>
              <div className="md:col-span-2">
                <Field
                  label={t('settingsPage.integrations.redirectURL')}
                  value={form.ssoOIDCRedirectURL}
                  disabled={locked('sso_oidc_redirect_url')}
                  onChange={(value) => setForm((current) => current ? { ...current, ssoOIDCRedirectURL: value } : current)}
                  placeholder="https://dbre.example.com/api/auth/sso/callback"
                />
              </div>
            </div>
          </section>

          <section className={`${section === 'integrations' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.integrations.cloudflareTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.integrations.cloudflareHelp')}</p>
              <EnvLockedNotice keys={['sso_cloudflare_enabled', 'sso_cloudflare_client_id', 'sso_cloudflare_client_secret', 'sso_cloudflare_issuer_url', 'sso_cloudflare_redirect_url']} locked={locked} />
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink md:col-span-2">
                <Switch
                  ariaLabel={t('settingsPage.integrations.cloudflareEnabled')}
                  checked={form.cloudflareEnabled}
                  disabled={locked('sso_cloudflare_enabled')}
                  onChange={(checked) => setForm((current) => current ? { ...current, cloudflareEnabled: checked } : current)}
                />
                {t('settingsPage.integrations.cloudflareEnabled')}
              </label>
              <Field
                label={`Cloudflare ${t('settingsPage.integrations.displayName')}`}
                value={form.cloudflareDisplayName}
                onChange={(value) => setForm((current) => current ? { ...current, cloudflareDisplayName: value } : current)}
                placeholder="Cloudflare"
              />
              <Field
                label={`Cloudflare ${t('settingsPage.integrations.clientID')}`}
                value={form.cloudflareClientID}
                disabled={locked('sso_cloudflare_client_id')}
                onChange={(value) => setForm((current) => current ? { ...current, cloudflareClientID: value } : current)}
              />
              <div className="md:col-span-2">
                <Field
                  label={t('settingsPage.integrations.secretLabel', { label: `Cloudflare ${t('settingsPage.integrations.clientSecret')}`, configured: form.cloudflareClientSecretConfigured ? t('settingsPage.integrations.configured') : '' })}
                  value={form.cloudflareClientSecret}
                  disabled={locked('sso_cloudflare_client_secret')}
                  onChange={(value) => setForm((current) => current ? { ...current, cloudflareClientSecret: value } : current)}
                  placeholder={form.cloudflareClientSecretConfigured ? t('settingsPage.integrations.keepSecret') : t('settingsPage.integrations.enterClientSecret')}
                  type="password"
                />
              </div>
              <div className="md:col-span-2">
                <Field
                  label={`Cloudflare ${t('settingsPage.integrations.issuerURL')}`}
                  value={form.cloudflareIssuerURL}
                  disabled={locked('sso_cloudflare_issuer_url')}
                  onChange={(value) => setForm((current) => current ? { ...current, cloudflareIssuerURL: value } : current)}
                  placeholder="https://<team>.cloudflareaccess.com/cdn-cgi/access/sso/oidc/<client-id>"
                />
              </div>
              <div className="md:col-span-2">
                <Field
                  label={`Cloudflare ${t('settingsPage.integrations.redirectURL')}`}
                  value={form.cloudflareRedirectURL}
                  disabled={locked('sso_cloudflare_redirect_url')}
                  onChange={(value) => setForm((current) => current ? { ...current, cloudflareRedirectURL: value } : current)}
                  placeholder="https://dbre.example.com/api/auth/sso/callback"
                />
              </div>
            </div>
          </section>

          {/* One block per feature: everything about the SQL Editor together, everything about how tickets
              run together. They used to be nine separate blocks in the order they were added, with the
              editor's four spread across the page. */}
          <section className={`${section === 'query-execution' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="rounded-t-xl border-b border-border/80 bg-panel-soft/60 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.queryExecution.groupEditorTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.groupEditorHelp')}</p>
            </div>
            <div className="divide-y divide-border/80">
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.editorTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.editorHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.appTimeout')}
                    value={form.sqlEditorAppTimeoutSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorAppTimeoutSeconds: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.mysqlTimeout')}
                    value={form.sqlEditorMySQLMaxExecutionTimeMs}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorMySQLMaxExecutionTimeMs: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.postgresTimeout')}
                    value={form.sqlEditorPostgresStatementTimeoutMs}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorPostgresStatementTimeoutMs: value } : current)}
                  />
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.rateLimitTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.rateLimitHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.maxConcurrentPerUser')}
                    value={form.sqlEditorMaxConcurrentQueriesPerUser}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorMaxConcurrentQueriesPerUser: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.queriesPerMinutePerUser')}
                    value={form.sqlEditorQueriesPerMinutePerUser}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorQueriesPerMinutePerUser: value } : current)}
                  />
                </div>
                <p className="px-4 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.agentRateLimitHelp')}</p>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.maxConcurrentPerAgent')}
                    value={form.sqlEditorMaxConcurrentQueriesPerAgent}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorMaxConcurrentQueriesPerAgent: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.queriesPerMinutePerAgent')}
                    value={form.sqlEditorQueriesPerMinutePerAgent}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorQueriesPerMinutePerAgent: value } : current)}
                  />
                </div>
                <p className="px-4 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.agentRetentionHelp')}</p>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.agentRetentionMinutes')}
                    value={form.agentUnmaskedRetentionMinutes}
                    onChange={(value) => setForm((current) => current ? { ...current, agentUnmaskedRetentionMinutes: value } : current)}
                  />
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.adminTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.adminHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.adminTimeout')}
                    value={form.sqlEditorAdminAppTimeoutSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlEditorAdminAppTimeoutSeconds: value } : current)}
                  />
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.exportTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.exportHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  <Field
                    label={t('settingsPage.queryExecution.appTimeout')}
                    value={form.sqlExportAppTimeoutSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlExportAppTimeoutSeconds: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.mysqlTimeout')}
                    value={form.sqlExportMySQLMaxExecutionTimeMs}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlExportMySQLMaxExecutionTimeMs: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.postgresTimeout')}
                    value={form.sqlExportPostgresStatementTimeoutMs}
                    onChange={(value) => setForm((current) => current ? { ...current, sqlExportPostgresStatementTimeoutMs: value } : current)}
                  />
                </div>
                  </div>
            </div>
          </section>

          <section className={`${section === 'query-execution' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="rounded-t-xl border-b border-border/80 bg-panel-soft/60 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.queryExecution.groupTicketsTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.groupTicketsHelp')}</p>
            </div>
            <div className="divide-y divide-border/80">
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.changePlanTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.changePlanHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
                  <div className="rounded-lg border border-border bg-panel-soft px-4 py-3">
                    <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                      <Switch
                        ariaLabel={t('settingsPage.queryExecution.enableChangePlanCreation')}
                        checked={form.changePlanCreationEnabled}
                        onChange={(enabled) => setForm((current) => current ? { ...current, changePlanCreationEnabled: enabled } : current)}
                      />
                      {t('settingsPage.queryExecution.enableChangePlanCreation')}
                    </label>
                  </div>
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.onlineDDLTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.onlineDDLHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
                  {([
                    ['gh-ost', form.ddlGhostEnabled] as const,
                    ['pt-osc', form.ddlPTOSCEnabled] as const,
                  ]).map(([mode, checked]) => {
                    const readiness = settings?.online_ddl_tools?.[mode]
                    const label = t('settingsPage.queryExecution.enableOnlineDDL', { mode })
                    return (
                      <div key={mode} className="rounded-lg border border-border bg-panel-soft px-4 py-3">
                        <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                          <Switch
                            ariaLabel={label}
                            checked={checked}
                            onChange={(enabled) => setForm((current) => current ? {
                              ...current,
                              ...(mode === 'gh-ost' ? { ddlGhostEnabled: enabled } : { ddlPTOSCEnabled: enabled }),
                            } : current)}
                          />
                          {label}
                        </label>
                        <p className={`mt-2 text-[12px] ${readiness?.available ? 'text-emerald-700 dark:text-emerald-300' : 'text-rose-700 dark:text-rose-300'}`}>
                          {readiness?.available
                            ? t('settingsPage.queryExecution.ready', { version: readiness.version ? ` · ${readiness.version}` : '' })
                            : t('settingsPage.queryExecution.binaryUnavailable')}
                        </p>
                      </div>
                    )
                  })}
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.nativeDDLLockWaitTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.nativeDDLLockWaitHelp')}</p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
                  <Field
                    type="number"
                    label={t('settingsPage.queryExecution.nativeDDLLockWaitTimeout')}
                    value={form.ddlNativeLockWaitTimeoutSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, ddlNativeLockWaitTimeoutSeconds: value } : current)}
                  />
                  <Field
                    type="number"
                    label={t('settingsPage.queryExecution.nativeDDLLockWaitMaxRetries')}
                    value={form.ddlNativeLockWaitMaxRetries}
                    onChange={(value) => setForm((current) => current ? { ...current, ddlNativeLockWaitMaxRetries: value } : current)}
                  />
                  <Field
                    type="number"
                    label={t('settingsPage.queryExecution.nativeDDLPrecheckLongTrx')}
                    value={form.ddlNativePrecheckLongTrxSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, ddlNativePrecheckLongTrxSeconds: value } : current)}
                  />
                </div>
                  </div>
              <div>
                <div className="px-4 pt-4">
                  <p className="text-[13px] font-semibold text-ink">{t('settingsPage.queryExecution.rollbackTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">
                    {t('settingsPage.queryExecution.rollbackHelp')}
                  </p>
                </div>
                <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
                  {/* The switch has a row to itself: beside two labelled fields it sat lower than they did, and the
                      engine list next to it had no label at all. */}
                  <label className="flex items-center gap-2 text-[13px] font-medium text-ink md:col-span-3">
                    <Switch
                      ariaLabel={t('settingsPage.queryExecution.rollbackEnabled')}
                      checked={form.mysqlRollbackEnabled}
                      onChange={(checked) => setForm((current) => current ? { ...current, mysqlRollbackEnabled: checked } : current)}
                    />
                    {t('settingsPage.queryExecution.rollbackEnabled')}
                  </label>
                  <div className="grid min-w-0 gap-1.5">
                    <span className="text-[12px] font-medium text-muted">{t('settingsPage.queryExecution.rollbackEngineLabel')}</span>
                    <DropdownSelect
                      ariaLabel={t('settingsPage.queryExecution.rollbackEngine')}
                      value={form.mysqlRollbackEngine}
                      onChange={(value) =>
                        setForm((current) =>
                          current
                            ? {
                                ...current,
                                mysqlRollbackEngine:
                                  value === 'my2sql' || value === 'prior_backup' || value === 'hybrid' ? value : 'hybrid',
                              }
                            : current,
                        )
                      }
                      options={MYSQL_ROLLBACK_ENGINES.map((value) => ({ value, label: t(`settingsPage.queryExecution.rollbackEngines.${value}`) }))}
                      placeholder={t('settingsPage.queryExecution.rollbackEnginePlaceholder')}
                    />
                  </div>
                  <Field
                    label={t('settingsPage.queryExecution.my2sqlPath')}
                    value={form.mysqlRollbackMy2SQLPath}
                    onChange={(value) => setForm((current) => current ? { ...current, mysqlRollbackMy2SQLPath: value } : current)}
                    placeholder="my2sql"
                  />
                  <Field
                    label={t('settingsPage.queryExecution.generationTimeout')}
                    value={form.mysqlRollbackGenerationTimeoutSeconds}
                    onChange={(value) => setForm((current) => current ? { ...current, mysqlRollbackGenerationTimeoutSeconds: value } : current)}
                  />
                  <Field
                    label={t('settingsPage.queryExecution.maxRollbackBytes')}
                    value={form.mysqlRollbackMaxSQLBytes}
                    onChange={(value) => setForm((current) => current ? { ...current, mysqlRollbackMaxSQLBytes: value } : current)}
                  />
                </div>
                  </div>
            </div>
          </section>

          <section className={`${section === 'query-execution' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.queryExecution.dataArchiveTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.queryExecution.dataArchiveHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <div className="rounded-lg border border-border bg-panel-soft px-4 py-3">
                <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <Switch
                    ariaLabel={t('settingsPage.queryExecution.enableDataArchive')}
                    checked={form.dataArchiveEnabled}
                    onChange={(enabled) => setForm((current) => current ? { ...current, dataArchiveEnabled: enabled } : current)}
                  />
                  {t('settingsPage.queryExecution.enableDataArchive')}
                </label>
                <p className={`mt-2 text-[12px] ${settings?.data_archive_tool?.available ? 'text-emerald-700 dark:text-emerald-300' : 'text-rose-700 dark:text-rose-300'}`}>
                  {settings?.data_archive_tool?.available
                    ? t('settingsPage.queryExecution.ready', { version: settings.data_archive_tool.version ? ` · pt-archiver ${settings.data_archive_tool.version}` : '' })
                    : t('settingsPage.queryExecution.binaryUnavailable')}
                </p>
              </div>
            </div>
          </section>

          <section className={`${section === 'scans' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.scans.accountTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.scans.accountHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch ariaLabel={t('settingsPage.scans.accountEnabledAria')} checked={form.accountEnabled} onChange={(checked) => setForm((current) => current ? { ...current, accountEnabled: checked } : current)} />
                {t('settingsPage.scans.accountEnabled')}
              </label>
              <Field label={t('settingsPage.scans.accountCron')} value={form.accountCron} onChange={(value) => setForm((current) => current ? { ...current, accountCron: value } : current)} placeholder="0 11 * * *" />
            </div>
            <div className="border-t border-border/80 px-4 py-4">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <p className="text-[13px] font-medium text-ink">{t('settingsPage.scans.includedConnections')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.scans.accountConnectionsHelp')}</p>
                </div>
              </div>
              <div className="mt-4">
                <PickList
                  label={t('settingsPage.scans.includedConnections')}
                  groups={accountScanGroups}
                  selected={form.accountConnectionIDs.map(String)}
                  searchPlaceholder={t('settingsPage.scans.searchConnections')}
                  onToggle={(id, checked) => setForm((current) => current ? { ...current, accountConnectionIDs: toggleConnectionIDs(current.accountConnectionIDs, [id], checked) } : current)}
                  onToggleMany={(ids, checked) => setForm((current) => current ? { ...current, accountConnectionIDs: toggleConnectionIDs(current.accountConnectionIDs, ids, checked) } : current)}
                />
              </div>
            </div>
          </section>

          <section className={`${section === 'scans' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.scans.inventoryTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.scans.inventoryHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.scans.inventoryEnabledAria')}
                  checked={form.inventoryEnabled}
                  onChange={(checked) => setForm((current) => current ? { ...current, inventoryEnabled: checked } : current)}
                />
                {t('settingsPage.scans.inventoryEnabled')}
              </label>
              <Field
                label={t('settingsPage.scans.inventoryCron')}
                value={form.inventoryCron}
                onChange={(value) => setForm((current) => current ? { ...current, inventoryCron: value } : current)}
                placeholder="0 9 * * *"
              />
              <Field
                label={t('settingsPage.scans.regions')}
                value={form.inventoryRegions}
                onChange={(value) => setForm((current) => current ? { ...current, inventoryRegions: value } : current)}
                placeholder="ap-northeast-1, ap-southeast-1"
              />
              <Field
                label={t('settingsPage.scans.engines')}
                value={form.inventoryEngines}
                onChange={(value) => setForm((current) => current ? { ...current, inventoryEngines: value } : current)}
                placeholder="aurora-mysql, aurora-postgresql, redis"
              />
            </div>
          </section>

          <section className={`${section === 'scans' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.scans.objectTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.scans.objectHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                <Switch
                  ariaLabel={t('settingsPage.scans.objectEnabledAria')}
                  checked={form.objectEnabled}
                  onChange={(checked) => setForm((current) => current ? { ...current, objectEnabled: checked } : current)}
                />
                {t('settingsPage.scans.objectEnabled')}
              </label>
              <Field
                label={t('settingsPage.scans.objectCron')}
                value={form.objectCron}
                onChange={(value) => setForm((current) => current ? { ...current, objectCron: value } : current)}
                placeholder="0 10 * * *"
              />
              <Field
                type="number"
                label={t('settingsPage.scans.partitionAlertDays')}
                value={form.partitionAlertDays}
                onChange={(value) => setForm((current) => current ? { ...current, partitionAlertDays: value } : current)}
              />
              <Field
                type="number"
                label={t('settingsPage.scans.partitionSuggestCount')}
                value={form.partitionSuggestCount}
                onChange={(value) => setForm((current) => current ? { ...current, partitionSuggestCount: value } : current)}
              />
              <Field
                type="number"
                label={t('settingsPage.scans.snowflakeEpochMs')}
                value={form.snowflakeEpochMs}
                onChange={(value) => setForm((current) => current ? { ...current, snowflakeEpochMs: value } : current)}
              />
              <Field
                type="number"
                label={t('settingsPage.scans.snowflakeShift')}
                value={form.snowflakeShift}
                onChange={(value) => setForm((current) => current ? { ...current, snowflakeShift: value } : current)}
              />
              <Field
                label={t('settingsPage.scans.cronTimezone')}
                value={form.cronTimezone}
                onChange={(value) => setForm((current) => current ? { ...current, cronTimezone: value } : current)}
                placeholder="Asia/Taipei"
              />
            </div>
            <div className="border-t border-border/80 px-4 py-4">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <p className="text-[13px] font-medium text-ink">{t('settingsPage.scans.includedConnections')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.scans.objectConnectionsHelp')}</p>
                </div>
              </div>

              {connections.length === 0 ? (
                <div className="mt-4 rounded-lg border border-dashed border-border bg-panel-soft px-4 py-4 text-[12px] text-muted">
                  {t('settingsPage.scans.noConnections')}
                </div>
              ) : (
                <div className="mt-4">
                  <PickList
                    label={t('settingsPage.scans.includedConnections')}
                    groups={objectScanGroups}
                    selected={form.objectConnectionIDs.map(String)}
                    searchPlaceholder={t('settingsPage.scans.searchConnections')}
                    onToggle={(id, checked) => setForm((current) => current ? { ...current, objectConnectionIDs: toggleConnectionIDs(current.objectConnectionIDs, [id], checked) } : current)}
                    onToggleMany={(ids, checked) => setForm((current) => current ? { ...current, objectConnectionIDs: toggleConnectionIDs(current.objectConnectionIDs, ids, checked) } : current)}
                  />
                </div>
              )}
            </div>
          </section>

          <section className={`${section === 'workflow' ? '' : 'hidden '}rounded-xl border border-border bg-panel shadow-soft`}>
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.workflow.rulesTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.workflow.rulesHelp')}</p>
            </div>
            {workflowIssues.length > 0 ? (
              <div className="border-b border-danger/20 bg-red-50 px-4 py-3 text-[12px] font-medium leading-5 text-danger dark:bg-red-950/40">
                {workflowIssues.join(' ')}
              </div>
            ) : null}
            <div className="divide-y divide-border/80">
              {form.workflowRules.length === 0 ? (
                <div className="px-4 py-6 text-[13px] text-muted">{t('settingsPage.workflow.noRules')}</div>
              ) : form.workflowRules.map((rule, index) => (
                <WorkflowRuleEditor
                  key={`${rule.id ?? 'new'}-${index}`}
                  rule={rule}
                  index={index}
                  connections={connections}
                  authGroups={authGroups}
                  preview={workflowPreviews[index]}
                  isProduction={isProduction}
                  canWrite={canWrite}
                  onChange={(patch) => updateWorkflowRule(index, patch)}
                  onRemove={() => removeWorkflowRule(index)}
                />
              ))}
            </div>
            {canWrite ? (
            <div className="flex justify-end border-t border-border/80 px-4 py-3">
              <button
                type="button"
                onClick={addWorkflowRule}
                className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-panel-soft"
              >
                <Plus className="h-4 w-4" />
                {t('settingsPage.workflow.addRule')}
              </button>
            </div>
            ) : null}
          </section>
          </fieldset>

          {canWrite ? (
          <div className="flex justify-end">
            <button
              type="submit"
              disabled={saving || workflowIssues.length > 0}
              className="inline-flex h-10 items-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-semibold text-brand-fg shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
            >
              <Save className="h-4 w-4" />
              {saving ? t('settingsPage.saving') : t('settingsPage.save')}
            </button>
          </div>
          ) : null}
        </form>
      )}
    </div>
  )
}

function WorkflowRuleEditor({
  rule,
  index,
  connections,
  authGroups,
  preview,
  isProduction,
  canWrite,
  onChange,
  onRemove,
}: {
  rule: WorkflowRule
  index: number
  connections: Array<Pick<DBConnection, 'id' | 'name' | 'db_type' | 'host' | 'port'>>
  authGroups: AuthGroupSummary[]
  preview?: WorkflowRulePreview
  isProduction: boolean
  canWrite: boolean
  onChange: (patch: Partial<WorkflowRule>) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const isExecutable = isExecutableTicketType(rule.ticket_type)
  const approvalGroupItems = workflowAuthGroupItems(authGroups, rule.approval_auth_groups, t)
  const executorGroupItems = workflowAuthGroupItems(authGroups, rule.executor_auth_groups, t)
  const requiredReviewPermissions = WORKFLOW_REVIEW_PERMISSIONS[rule.ticket_type] ?? []
  const hasDeprecatedReviewer = [...rule.approval_auth_groups, ...rule.executor_auth_groups].includes('reviewer')
  const supportsAutoExecution = rule.ticket_type === 'ddl' || rule.ticket_type === 'dml' || rule.ticket_type === 'redis_command'
  const approvalRequired = isProduction ? true : rule.approval_enabled
  const autoExecution = isProduction ? false : rule.execution_mode === 'auto_after_approval'
  const compatibleConnections = connections.filter((connection) => workflowRuleSupportsDBType(rule.ticket_type, connection.db_type))
  const selectedConnectionCompatible = rule.db_connection_id == null || compatibleConnections.some((connection) => connection.id === rule.db_connection_id)

  return (
    <div className="grid gap-4 px-4 py-4">
      <div className="grid gap-3 lg:grid-cols-[220px_minmax(260px,1fr)_minmax(260px,1fr)_120px_40px]">
        <Field
          label={t('settingsPage.workflow.ruleName')}
          value={rule.rule_name}
          onChange={(value) => onChange({ rule_name: value })}
        />
        <label className="grid gap-2 text-[12px] font-medium text-muted">
          <span>{t('settingsPage.workflow.ticketType')}</span>
          <DropdownSelect
            ariaLabel={t('settingsPage.workflow.ticketTypeAria', { number: index + 1 })}
            value={rule.ticket_type}
            onChange={(value) => onChange({ ticket_type: value as WorkflowRule['ticket_type'], db_connection_id: null })}
            options={WORKFLOW_TICKET_TYPES.map((ticketType) => ({
              value: ticketType,
              label: workflowTicketTypeLabel(ticketType, t),
            }))}
          />
        </label>
        <div className={`grid gap-3 ${rule.ticket_type === 'sql_export' ? 'sm:grid-cols-[150px_minmax(0,1fr)]' : ''}`}>
          {rule.ticket_type === 'sql_export' ? (
            <label className="grid gap-2 text-[12px] font-medium text-muted">
              <span>{t('settingsPage.workflow.exportSensitivity')}</span>
              <DropdownSelect
                ariaLabel={t('settingsPage.workflow.exportSensitivityAria', { number: index + 1 })}
                value={rule.export_sensitivity ?? 'normal'}
                onChange={(value) => onChange({ export_sensitivity: value as 'normal' | 'sensitive' })}
                options={[
                  { value: 'normal', label: t('settingsPage.workflow.normal') },
                  { value: 'sensitive', label: t('settingsPage.workflow.sensitive') },
                ]}
              />
            </label>
          ) : null}
          <label className="grid gap-2 text-[12px] font-medium text-muted">
            <span>{t('settingsPage.workflow.dbConnection')}</span>
            <DropdownSelect
              ariaLabel={t('settingsPage.workflow.dbConnectionAria', { number: index + 1 })}
              value={selectedConnectionCompatible && rule.db_connection_id != null ? String(rule.db_connection_id) : ''}
              onChange={(value) => onChange({ db_connection_id: value === '' ? null : Number(value) })}
              options={[
                { value: '', label: t('settingsPage.workflow.allConnections') },
                ...groupConnectionOptions(compatibleConnections),
              ]}
              menuClassName="max-h-[360px] overflow-y-auto"
            />
          </label>
        </div>
        <Field
          label={t('settingsPage.workflow.priority')}
          value={String(rule.priority)}
          onChange={(value) => onChange({ priority: parsePositiveInt(value, 100) })}
        />
        <div className="flex items-end justify-end">
          {canWrite ? (
          <button
            type="button"
            onClick={onRemove}
            className="inline-flex h-10 w-10 items-center justify-center rounded-lg border border-danger/20 bg-red-50 text-danger transition hover:bg-red-100 dark:bg-red-950/40 dark:hover:bg-red-950/60"
            aria-label={t('settingsPage.workflow.removeRuleAria', { number: index + 1 })}
          >
            <Trash2 className="h-4 w-4" />
          </button>
          ) : null}
        </div>
      </div>

      <div className="grid gap-4 lg:grid-cols-[220px_minmax(260px,1fr)_minmax(260px,1fr)_120px_40px]">
        <div className="grid content-start gap-3">
          <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
            <Switch
              ariaLabel={t('settingsPage.workflowEnabledAria', { name: rule.rule_name })}
              checked={rule.enabled}
              onChange={(checked) => onChange({ enabled: checked })}
            />
            {t('settingsPage.workflow.enabled')}
          </label>
          <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
            <Switch
              ariaLabel={t('settingsPage.workflowApprovalAria', { name: rule.rule_name })}
              checked={approvalRequired}
              disabled={isProduction}
              onChange={(checked) => onChange({ approval_enabled: checked })}
            />
            {t('settingsPage.workflow.approvalRequired')}
          </label>
          {supportsAutoExecution ? (
            <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
              <Switch
                ariaLabel={t('settingsPage.workflowAutoExecuteAria', { name: rule.rule_name })}
                checked={autoExecution}
                disabled={isProduction}
                onChange={(checked) => onChange({ execution_mode: checked ? 'auto_after_approval' : 'manual' })}
              />
              {t('settingsPage.workflow.autoExecute')}
            </label>
          ) : null}
          {supportsAutoExecution && isProduction ? (
            <span className="text-[11px] font-medium leading-4 text-muted">{t('settingsPage.workflow.productionManual')}</span>
          ) : null}
          <div className="rounded-lg border border-border bg-panel-soft px-3 py-2 text-[11px] leading-5 text-muted">
            {t('settingsPage.workflow.reviewPermission', { value: requiredReviewPermissions.join(t('settingsPage.workflowOrSeparator')) || t('settingsPage.workflow.none') })}
            {isExecutable && !autoExecution ? <><br />{t('settingsPage.workflow.executionPermission', { value: 'tickets.execute' })}</> : null}
          </div>
        </div>
        {rule.approval_enabled ? (
          <Checklist
            title={t('settingsPage.workflow.approvalGroups')}
            emptyMessage={t('settingsPage.workflow.noGroups')}
            items={approvalGroupItems}
            selectedIDs={rule.approval_auth_groups}
            onChange={(selectedIDs) => onChange({ approval_auth_groups: selectedIDs })}
          />
        ) : (
          // Without approval the platform approves the ticket itself, so there is nobody to pick.
          <div className="grid content-start gap-2">
            <p className="text-[12px] font-medium text-muted">{t('settingsPage.workflow.approvalGroups')}</p>
            <div className="min-h-[56px] rounded-lg border border-dashed border-border bg-panel-soft px-3 py-3 text-[12px] leading-5 text-muted">
              {t('settingsPage.workflow.approvalNotRequired')}
            </div>
          </div>
        )}
        <div className="grid gap-3">
          {isExecutable && !autoExecution ? (
            <Checklist
              title={t('settingsPage.workflow.executorGroups')}
              emptyMessage={t('settingsPage.workflow.noGroups')}
              items={executorGroupItems}
              selectedIDs={rule.executor_auth_groups}
              onChange={(selectedIDs) => onChange({ executor_auth_groups: selectedIDs })}
            />
          ) : (
            <div className="grid content-start gap-2">
              <p className="text-[12px] font-medium text-muted">{t('settingsPage.workflow.executorGroups')}</p>
              <div className="min-h-[56px] rounded-lg border border-dashed border-border bg-panel-soft px-3 py-3 text-[12px] leading-5 text-muted">
                {t('settingsPage.workflow.executorNotRequired')}
              </div>
            </div>
          )}
        </div>
        <div className="hidden lg:block" aria-hidden="true" />
        <div className="hidden lg:block" aria-hidden="true" />
      </div>
      {hasDeprecatedReviewer ? (
        <div className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-[12px] leading-5 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300">
          {t('settingsPage.workflow.reviewerDeprecated')}
        </div>
      ) : null}
      <WorkflowRulePreviewSummary preview={preview} />
    </div>
  )
}

function WorkflowRulePreviewSummary({ preview }: { preview?: WorkflowRulePreview }) {
  const { t } = useTranslation()
  if (!preview) {
    return (
      <div className="rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px] leading-5 text-muted">
        {t('settingsPage.workflow.resolvingPreview')}
      </div>
    )
  }
  const reviewerNames = preview.rule.approval_enabled
    ? preview.approval_users.map((user) => user.username).join(', ') || t('settingsPage.workflow.none')
    : t('settingsPage.workflow.reviewersNotRequired')
  const executorNames = preview.executor_users.map((user) => user.username).join(', ') || t('settingsPage.workflow.none')
  const conflictNames = preview.conflict_rule_names.join(', ')
  const hasIssue = Boolean(preview.resolution.error_code || preview.shadowed_by_rule_id || preview.conflict_rule_ids.length > 0)

  return (
    <div className={`rounded-lg border px-3 py-2 text-[12px] leading-5 ${hasIssue ? 'border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300' : 'border-emerald-200 bg-emerald-50 text-emerald-900 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'}`}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <span className="font-semibold">{preview.effective ? t('settingsPage.workflow.effective') : t('settingsPage.workflow.notEffective')}</span>
        <span>{t('settingsPage.workflow.reviewers', { value: reviewerNames })}</span>
        {preview.rule.ticket_type === 'ddl' || preview.rule.ticket_type === 'dml' || preview.rule.ticket_type === 'redis_command' ? (
          <span>{t('settingsPage.workflow.executors', { value: executorNames })}</span>
        ) : null}
      </div>
      {preview.resolution.error_message ? (
        <p className="mt-1">{preview.resolution.error_message}</p>
      ) : null}
      {preview.shadowed_by_rule_name ? (
        <p className="mt-1">{t('settingsPage.workflow.shadowedBy', { value: preview.shadowed_by_rule_name })}</p>
      ) : null}
      {conflictNames ? (
        <p className="mt-1">{t('settingsPage.workflow.conflict', { value: conflictNames })}</p>
      ) : null}
    </div>
  )
}

function workflowAuthGroupItems(authGroups: AuthGroupSummary[], selectedGroups: string[], t: TFunction) {
  return authGroups
    .filter((group) => group.name !== 'reviewer' || selectedGroups.includes(group.name))
    .map((group) => ({
      id: group.name,
      label: group.name === 'reviewer' ? t('settingsPage.workflowDeprecatedLabel', { label: group.label }) : group.label,
    }))
}

function workflowTicketTypeLabel(ticketType: WorkflowRule['ticket_type'], t: TFunction) {
  if (ticketType === 'ddl' || ticketType === 'dml') {
    return ticketType.toUpperCase()
  }
  return t(`settingsPage.workflow.ticketTypes.${ticketType}`)
}

function findWorkflowRuleIssues(
  rules: WorkflowRule[],
  authGroups: AuthGroupSummary[],
  isProduction: boolean,
  connections: Array<Pick<DBConnection, 'id' | 'db_type'>>,
  t: TFunction,
) {
  const availableGroups = new Set(authGroups.map((group) => group.name))
  const connectionDBTypes = new Map(connections.map((connection) => [connection.id, connection.db_type]))
  const issues: string[] = []
  for (const [index, rule] of rules.entries()) {
    if (!rule.enabled) {
      continue
    }
    const label = rule.rule_name.trim() || t('settingsPage.workflow.ruleNumber', { number: index + 1 })
    if (!rule.rule_name.trim()) {
      issues.push(t('settingsPage.workflow.issues.name', { label }))
    }
    if (rule.ticket_type === 'sql_export' && rule.export_sensitivity !== 'normal' && rule.export_sensitivity !== 'sensitive') {
      issues.push(t('settingsPage.workflow.issues.sensitivity', { label }))
    }
    if (rule.db_connection_id != null) {
      const dbType = connectionDBTypes.get(rule.db_connection_id)
      if (dbType && !workflowRuleSupportsDBType(rule.ticket_type, dbType)) {
        issues.push(t('settingsPage.workflow.issues.connection', { label }))
      }
    }
    if (rule.approval_enabled && rule.approval_auth_groups.length === 0) {
      issues.push(t('settingsPage.workflow.issues.approvalGroups', { label }))
    }
    if (isProduction && !rule.approval_enabled) {
      issues.push(t('settingsPage.workflow.issues.productionApproval', { label }))
    }
    if (isExecutableTicketType(rule.ticket_type) && rule.execution_mode !== 'auto_after_approval' && rule.executor_auth_groups.length === 0) {
      issues.push(t('settingsPage.workflow.issues.executorGroups', { label }))
    }
    for (const group of [...rule.approval_auth_groups, ...rule.executor_auth_groups]) {
      if (!availableGroups.has(group)) {
        issues.push(t('settingsPage.workflow.issues.missingGroup', { label, group }))
      }
    }
  }
  return issues
}

function isExecutableTicketType(ticketType: WorkflowRule['ticket_type']) {
  return ticketType === 'ddl' || ticketType === 'dml' || ticketType === 'redis_command'
}

function workflowRuleSupportsDBType(ticketType: WorkflowRule['ticket_type'], dbType: string) {
  const normalized = dbType.toLowerCase()
  if (ticketType === 'redis_command') {
    return normalized === 'redis'
  }
  if (ticketType === 'ddl' || ticketType === 'dml' || ticketType === 'sql_export' || ticketType === 'sensitive_query_access') {
    return normalized === 'mysql' || normalized === 'postgres' || normalized === 'postgresql'
  }
  if (ticketType === 'query_access') {
    return normalized === 'mysql' || normalized === 'postgres' || normalized === 'postgresql' || normalized === 'redis'
  }
  return false
}

function normalizeWorkflowRulePatch(rule: WorkflowRule): WorkflowRule {
  const nextRule = { ...rule }
  if (nextRule.ticket_type === 'sql_export') {
    nextRule.export_sensitivity = nextRule.export_sensitivity === 'sensitive' ? 'sensitive' : 'normal'
  } else {
    nextRule.export_sensitivity = null
  }
  if (!isExecutableTicketType(nextRule.ticket_type)) {
    nextRule.executor_auth_groups = []
  }
  if (nextRule.execution_mode !== 'auto_after_approval') {
    nextRule.execution_mode = 'manual'
  }
  if (
    nextRule.execution_mode === 'auto_after_approval' &&
    nextRule.ticket_type !== 'ddl' &&
    nextRule.ticket_type !== 'dml' &&
    nextRule.ticket_type !== 'redis_command'
  ) {
    nextRule.execution_mode = 'manual'
  }
  return nextRule
}

// The environment variable behind each settings-page field that one can set.
const ENV_VAR_BY_SETTING: Record<string, string> = { lark_oauth_enabled: 'LARK_OAUTH_ENABLE', lark_oauth_site: 'LARK_SITE' }

function envVarFor(key: string) {
  return ENV_VAR_BY_SETTING[key] ?? key.toUpperCase()
}

/** Says which fields of a section an environment variable sets: those win over the page and are locked. */
function EnvLockedNotice({ keys, locked }: { keys: string[]; locked: (key: string) => boolean }) {
  const { t } = useTranslation()
  const names = keys.filter(locked).map(envVarFor)
  if (names.length === 0) return null
  return <InlineAlert tone="info" className="mt-3">{t('settingsPage.integrations.envLockedNotice', { names: names.join(', ') })}</InlineAlert>
}

function Field({
  label,
  value,
  onChange,
  placeholder,
  type = 'text',
  disabled = false,
}: {
  label: string
  value: string
  onChange: (value: string) => void
  placeholder?: string
  type?: string
  disabled?: boolean
}) {
  return (
    <label className="grid min-w-0 gap-2 text-[12px] font-medium text-muted">
      <span>{label}</span>
      <input
        type={type}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        disabled={disabled}
        className="h-10 min-w-0 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none transition focus:border-border-strong disabled:cursor-not-allowed disabled:bg-panel-soft disabled:text-muted"
      />
    </label>
  )
}

function Checklist<T extends string | number>({
  title,
  emptyMessage,
  items,
  selectedIDs,
  onChange,
}: {
  title: string
  emptyMessage: string
  items: Array<{ id: T; label: string }>
  selectedIDs: T[]
  onChange: (selectedIDs: T[]) => void
}) {
  return (
    <div className="grid gap-2">
      <p className="text-[12px] font-medium text-muted">{title}</p>
      {items.length === 0 ? (
        <p className="rounded-lg border border-dashed border-border bg-panel-soft px-3 py-2 text-[12px] text-muted">{emptyMessage}</p>
      ) : (
        <div className="grid max-h-40 gap-2 overflow-y-auto rounded-lg border border-border bg-panel p-2">
          {items.map((item) => {
            const checked = selectedIDs.includes(item.id)
            return (
              <label key={String(item.id)} className="flex items-center gap-2 rounded-lg px-2 py-1.5 text-[12px] text-ink hover:bg-panel-soft">
                <input
                  type="checkbox"
                  checked={checked}
                  onChange={() =>
                    onChange(
                      checked
                        ? selectedIDs.filter((selectedID) => selectedID !== item.id)
                        : [...selectedIDs, item.id],
                    )
                  }
                />
                <span className="truncate">{item.label}</span>
              </label>
            )
          })}
        </div>
      )}
    </div>
  )
}

function toForm(settings: PlatformSettings): SettingsForm {
  return {
    larkAppID: settings.lark_app_id,
    larkAppSecret: '',
    larkAppSecretConfigured: settings.lark_app_secret_configured,
    larkInteractiveCardsEnabled: settings.lark_interactive_cards_enabled,
    larkCardCallbackMode: settings.lark_card_callback_mode === 'long_connection' ? 'long_connection' : 'http',
    larkCardVerificationToken: '',
    larkCardVerificationTokenConfigured: settings.lark_card_verification_token_configured,
    larkOAuthEnabled: settings.lark_oauth_enabled,
    larkOAuthSite: settings.lark_oauth_site === 'feishu' ? 'feishu' : 'lark',
    larkOAuthRedirectURL: settings.lark_oauth_redirect_url,
    ssoOIDCEnabled: settings.sso_oidc_enabled,
    ssoOIDCDisplayName: settings.sso_oidc_display_name,
    ssoOIDCIssuerURL: settings.sso_oidc_issuer_url,
    ssoOIDCClientID: settings.sso_oidc_client_id,
    ssoOIDCClientSecret: '',
    ssoOIDCClientSecretConfigured: settings.sso_oidc_client_secret_configured,
    ssoOIDCRedirectURL: settings.sso_oidc_redirect_url,
    ssoOIDCScopes: settings.sso_oidc_scopes.join(', '),
    ssoOIDCTrustMFA: settings.sso_oidc_trust_mfa,
    cloudflareEnabled: settings.sso_cloudflare_enabled,
    cloudflareDisplayName: settings.sso_cloudflare_display_name,
    cloudflareIssuerURL: settings.sso_cloudflare_issuer_url,
    cloudflareClientID: settings.sso_cloudflare_client_id,
    cloudflareClientSecret: '',
    cloudflareClientSecretConfigured: settings.sso_cloudflare_client_secret_configured,
    cloudflareRedirectURL: settings.sso_cloudflare_redirect_url,
    sqlEditorAppTimeoutSeconds: String(settings.sql_editor_app_timeout_seconds),
    sqlEditorAdminAppTimeoutSeconds: String(settings.sql_editor_admin_app_timeout_seconds),
    sqlEditorMySQLMaxExecutionTimeMs: String(settings.sql_editor_mysql_max_execution_time_ms),
    sqlEditorPostgresStatementTimeoutMs: String(settings.sql_editor_postgres_statement_timeout_ms),
    sqlEditorMaxConcurrentQueriesPerUser: String(settings.sql_editor_max_concurrent_queries_per_user),
    sqlEditorQueriesPerMinutePerUser: String(settings.sql_editor_queries_per_minute_per_user),
    sqlEditorMaxConcurrentQueriesPerAgent: String(settings.sql_editor_max_concurrent_queries_per_agent),
    sqlEditorQueriesPerMinutePerAgent: String(settings.sql_editor_queries_per_minute_per_agent),
    agentUnmaskedRetentionMinutes: String(settings.agent_unmasked_retention_minutes),
    sqlExportAppTimeoutSeconds: String(settings.sql_export_app_timeout_seconds),
    sqlExportMySQLMaxExecutionTimeMs: String(settings.sql_export_mysql_max_execution_time_ms),
    sqlExportPostgresStatementTimeoutMs: String(settings.sql_export_postgres_statement_timeout_ms),
    mysqlRollbackEnabled: settings.mysql_rollback_enabled,
    mysqlRollbackEngine: settings.mysql_rollback_engine || 'hybrid',
    mysqlRollbackMy2SQLPath: settings.mysql_rollback_my2sql_path || 'my2sql',
    mysqlRollbackGenerationTimeoutSeconds: String(settings.mysql_rollback_generation_timeout_seconds || 30),
    mysqlRollbackMaxSQLBytes: String(settings.mysql_rollback_max_sql_bytes || 5 * 1024 * 1024),
    ddlGhostEnabled: settings.ddl_ghost_enabled,
    ddlPTOSCEnabled: settings.ddl_ptosc_enabled,
    ddlNativeLockWaitTimeoutSeconds: String(settings.ddl_native_lock_wait_timeout_seconds || 1),
    ddlNativeLockWaitMaxRetries: String(settings.ddl_native_lock_wait_max_retries || 3),
    ddlNativePrecheckLongTrxSeconds: String(settings.ddl_native_precheck_long_trx_seconds || 3),
    dataArchiveEnabled: settings.data_archive_enabled,
    changePlanCreationEnabled: settings.change_plan_creation_enabled,
    inventoryEnabled: settings.db_metadata_inventory_enabled,
    inventoryRegions: settings.db_metadata_inventory_regions.join(', '),
    inventoryEngines: settings.db_metadata_inventory_engines.join(', '),
    inventoryCron: settings.db_metadata_inventory_cron,
    objectEnabled: settings.db_metadata_object_enabled,
    objectConnectionIDs: settings.db_metadata_object_enabled_connection_ids,
    objectCron: settings.db_metadata_object_cron,
    partitionAlertDays: String(settings.db_metadata_partition_alert_days || 30),
    partitionSuggestCount: String(settings.db_metadata_partition_suggest_count || 3),
    snowflakeEpochMs: String(settings.db_metadata_snowflake_epoch_ms || 1600000000000),
    snowflakeShift: String(settings.db_metadata_snowflake_shift || 22),
    accountEnabled: settings.db_metadata_account_enabled,
    accountConnectionIDs: settings.db_metadata_account_enabled_connection_ids,
    accountCron: settings.db_metadata_account_cron,
    cronTimezone: settings.db_metadata_cron_timezone,
    approvalPolicies: settings.approval_policies,
    workflowRules: settings.workflow_rules,
    multiStepBypassUserIDs: settings.workflow_multi_step_bypass_user_ids,
    multiStepBypassAuthGroups: settings.workflow_multi_step_bypass_auth_groups,
    selfReviewBypassUserIDs: settings.workflow_self_review_bypass_user_ids,
    selfReviewBypassAuthGroups: settings.workflow_self_review_bypass_auth_groups,
    selfExecuteBypassUserIDs: settings.workflow_self_execute_bypass_user_ids,
    selfExecuteBypassAuthGroups: settings.workflow_self_execute_bypass_auth_groups,
  }
}

function toPayload(
  current: PlatformSettings | null,
  form: SettingsForm,
  connections: Array<Pick<DBConnection, 'id' | 'db_type'>> = [],
): PlatformSettings {
  const isProduction = current?.app_env === 'production'
  const connectionDBTypes = new Map(connections.map((connection) => [connection.id, connection.db_type]))
  const connectionIDs = new Set(connections.map((connection) => connection.id))
  return {
    sensitive_export_reviewer_user_ids: current?.sensitive_export_reviewer_user_ids ?? [],
    app_env: current?.app_env,
    sensitive_query_access_reviewer_user_ids: current?.sensitive_query_access_reviewer_user_ids ?? [],
    require_non_sensitive_export_review: current?.require_non_sensitive_export_review ?? true,
    lark_app_id: form.larkAppID.trim(),
    lark_app_secret: form.larkAppSecret,
    lark_app_secret_configured: form.larkAppSecretConfigured,
    lark_interactive_cards_enabled: form.larkInteractiveCardsEnabled,
    lark_card_callback_mode: form.larkCardCallbackMode,
    lark_card_verification_token: form.larkCardVerificationToken,
    lark_card_verification_token_configured: form.larkCardVerificationTokenConfigured,
    lark_oauth_enabled: form.larkOAuthEnabled,
    lark_oauth_site: form.larkOAuthSite,
    lark_oauth_redirect_url: form.larkOAuthRedirectURL.trim(),
    sso_oidc_enabled: form.ssoOIDCEnabled,
    sso_oidc_display_name: form.ssoOIDCDisplayName.trim(),
    sso_oidc_issuer_url: form.ssoOIDCIssuerURL.trim(),
    sso_oidc_client_id: form.ssoOIDCClientID.trim(),
    sso_oidc_client_secret: form.ssoOIDCClientSecret,
    sso_oidc_client_secret_configured: form.ssoOIDCClientSecretConfigured,
    sso_oidc_redirect_url: form.ssoOIDCRedirectURL.trim(),
    sso_oidc_scopes: splitCSV(form.ssoOIDCScopes),
    sso_oidc_trust_mfa: form.ssoOIDCTrustMFA,
    sso_cloudflare_enabled: form.cloudflareEnabled,
    sso_cloudflare_display_name: form.cloudflareDisplayName.trim(),
    sso_cloudflare_issuer_url: form.cloudflareIssuerURL.trim(),
    sso_cloudflare_client_id: form.cloudflareClientID.trim(),
    sso_cloudflare_client_secret: form.cloudflareClientSecret,
    sso_cloudflare_client_secret_configured: form.cloudflareClientSecretConfigured,
    sso_cloudflare_redirect_url: form.cloudflareRedirectURL.trim(),
    sql_editor_app_timeout_seconds: parsePositiveInt(form.sqlEditorAppTimeoutSeconds, 30),
    sql_editor_admin_app_timeout_seconds: parsePositiveInt(form.sqlEditorAdminAppTimeoutSeconds, 300),
    sql_editor_mysql_max_execution_time_ms: parsePositiveInt(form.sqlEditorMySQLMaxExecutionTimeMs, 25000),
    sql_editor_postgres_statement_timeout_ms: parsePositiveInt(form.sqlEditorPostgresStatementTimeoutMs, 25000),
    sql_editor_max_concurrent_queries_per_user: parsePositiveInt(form.sqlEditorMaxConcurrentQueriesPerUser, 2),
    sql_editor_queries_per_minute_per_user: parsePositiveInt(form.sqlEditorQueriesPerMinutePerUser, 10),
    sql_editor_max_concurrent_queries_per_agent: parsePositiveInt(form.sqlEditorMaxConcurrentQueriesPerAgent, 2),
    sql_editor_queries_per_minute_per_agent: parsePositiveInt(form.sqlEditorQueriesPerMinutePerAgent, 10),
    agent_unmasked_retention_minutes: parsePositiveInt(form.agentUnmaskedRetentionMinutes, 5),
    sql_export_app_timeout_seconds: parsePositiveInt(form.sqlExportAppTimeoutSeconds, 30),
    sql_export_mysql_max_execution_time_ms: parsePositiveInt(form.sqlExportMySQLMaxExecutionTimeMs, 25000),
    sql_export_postgres_statement_timeout_ms: parsePositiveInt(form.sqlExportPostgresStatementTimeoutMs, 25000),
    mysql_rollback_enabled: form.mysqlRollbackEnabled,
    mysql_rollback_engine: form.mysqlRollbackEngine,
    mysql_rollback_my2sql_path: form.mysqlRollbackMy2SQLPath.trim() || 'my2sql',
    mysql_rollback_generation_timeout_seconds: parsePositiveInt(form.mysqlRollbackGenerationTimeoutSeconds, 30),
    mysql_rollback_max_sql_bytes: parsePositiveInt(form.mysqlRollbackMaxSQLBytes, 5 * 1024 * 1024),
    db_metadata_inventory_enabled: form.inventoryEnabled,
    db_metadata_inventory_regions: splitCSV(form.inventoryRegions),
    db_metadata_inventory_engines: splitCSV(form.inventoryEngines),
    db_metadata_inventory_cron: form.inventoryCron.trim(),
    db_metadata_inventory_sync_interval_minutes: current?.db_metadata_inventory_sync_interval_minutes ?? 5,
    db_metadata_object_enabled: form.objectEnabled,
    db_metadata_object_enabled_connection_ids: form.objectConnectionIDs.filter((connectionID) => connectionIDs.has(connectionID)),
    db_metadata_object_cron: form.objectCron.trim(),
    db_metadata_partition_alert_days: parsePositiveInt(form.partitionAlertDays, 30),
    db_metadata_partition_suggest_count: parsePositiveInt(form.partitionSuggestCount, 3),
    db_metadata_snowflake_epoch_ms: parsePositiveInt(form.snowflakeEpochMs, 1600000000000),
    db_metadata_snowflake_shift: parsePositiveInt(form.snowflakeShift, 22),
    db_metadata_object_sync_interval_minutes: current?.db_metadata_object_sync_interval_minutes ?? 60,
    db_metadata_account_enabled: form.accountEnabled,
    db_metadata_account_enabled_connection_ids: form.accountConnectionIDs.filter((connectionID) => connectionIDs.has(connectionID)),
    db_metadata_account_cron: form.accountCron.trim(),
    db_metadata_account_sync_interval_minutes: current?.db_metadata_account_sync_interval_minutes ?? 60,
    db_metadata_cron_timezone: form.cronTimezone.trim(),
    ddl_ghost_enabled: form.ddlGhostEnabled,
    ddl_ptosc_enabled: form.ddlPTOSCEnabled,
    ddl_native_lock_wait_timeout_seconds: parsePositiveInt(form.ddlNativeLockWaitTimeoutSeconds, 1),
    ddl_native_lock_wait_max_retries: parsePositiveInt(form.ddlNativeLockWaitMaxRetries, 3),
    ddl_native_precheck_long_trx_seconds: parsePositiveInt(form.ddlNativePrecheckLongTrxSeconds, 3),
    data_archive_enabled: form.dataArchiveEnabled,
    change_plan_creation_enabled: form.changePlanCreationEnabled,
    approval_policies: form.approvalPolicies,
    workflow_rules: form.workflowRules.map((rule) => {
      const dbType = rule.db_connection_id == null ? null : connectionDBTypes.get(rule.db_connection_id)
      const compatibleDBConnectionID = dbType && workflowRuleSupportsDBType(rule.ticket_type, dbType) ? rule.db_connection_id : null
      const nextRule = { ...rule, db_connection_id: compatibleDBConnectionID }
      return isProduction
        ? normalizeWorkflowRulePatch({ ...nextRule, approval_enabled: true, execution_mode: 'manual' })
        : normalizeWorkflowRulePatch(nextRule)
    }),
    workflow_multi_step_bypass_user_ids: form.multiStepBypassUserIDs,
    workflow_multi_step_bypass_auth_groups: form.multiStepBypassAuthGroups,
    workflow_self_review_bypass_user_ids: form.selfReviewBypassUserIDs,
    workflow_self_review_bypass_auth_groups: form.selfReviewBypassAuthGroups,
    workflow_self_execute_bypass_user_ids: form.selfExecuteBypassUserIDs,
    workflow_self_execute_bypass_auth_groups: form.selfExecuteBypassAuthGroups,
  }
}

function splitCSV(value: string) {
  return value
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
}

function parsePositiveInt(value: string, fallback: number) {
  const parsed = Number.parseInt(value, 10)
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return fallback
  }
  return parsed
}

function connectionPickGroups(connections: Array<Pick<DBConnection, 'id' | 'name' | 'db_type'>>): PickListGroup[] {
  const byEngine = new Map<string, PickListGroup['items']>()
  for (const connection of connections) {
    const engine = formatDBType(connection.db_type)
    byEngine.set(engine, [...(byEngine.get(engine) ?? []), { id: String(connection.id), label: connection.name }])
  }
  return [...byEngine.entries()]
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([label, items]) => ({ label, items: items.sort((left, right) => left.label.localeCompare(right.label)) }))
}

/** The id list after ticking or clearing some connections, kept sorted as the settings store it. */
function toggleConnectionIDs(current: number[], ids: string[], checked: boolean) {
  const changed = new Set(ids.map(Number))
  const next = checked ? [...new Set([...current, ...changed])] : current.filter((id) => !changed.has(id))
  return next.sort((left, right) => left - right)
}

function formatDBType(dbType: string) {
  if (dbType === 'postgres') {
    return 'PostgreSQL'
  }
  if (dbType === 'redis') {
    return 'Redis'
  }
  return 'MySQL'
}
