import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SettingsPage } from '@/modules/settings/pages/SettingsPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { ToastProvider } from '@/shared/ui/ToastContext'
import type { PlatformSettings } from '@/shared/types/settings'

vi.mock('@/modules/settings/api', () => ({
  getSettings: vi.fn(),
  listSettingsDBConnections: vi.fn(),
  patchSettings: vi.fn(),
  previewWorkflowRules: vi.fn(),
  listSettingsUsers: vi.fn(),
}))
vi.mock('@/modules/users/api', () => ({
  listUsers: vi.fn(),
}))
vi.mock('@/modules/auth-groups/api', () => ({
  listAuthGroups: vi.fn(),
}))
vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({
    user: { permissions: ['settings.read', 'settings.write'] },
  }),
}))

import { getSettings, listSettingsDBConnections, listSettingsUsers, patchSettings, previewWorkflowRules } from '@/modules/settings/api'
import { listAuthGroups } from '@/modules/auth-groups/api'
import { listUsers } from '@/modules/users/api'

const mockedGetSettings = vi.mocked(getSettings)
const mockedListSettingsDBConnections = vi.mocked(listSettingsDBConnections)
const mockedPreviewWorkflowRules = vi.mocked(previewWorkflowRules)
const mockedListSettingsUsers = vi.mocked(listSettingsUsers)
const mockedPatchSettings = vi.mocked(patchSettings)
const mockedListUsers = vi.mocked(listUsers)
const mockedListAuthGroups = vi.mocked(listAuthGroups)

function makeSettings(overrides: Partial<PlatformSettings> = {}): PlatformSettings {
  return {
    app_env: '',
    lark_app_id: '',
    lark_app_secret_configured: false,
    lark_interactive_cards_enabled: false,
    lark_card_callback_mode: 'http',
    lark_card_verification_token_configured: false,
    lark_oauth_enabled: false,
    lark_oauth_site: 'lark',
    lark_oauth_redirect_url: '',
    sso_oidc_enabled: false,
    sso_oidc_display_name: 'Authentik',
    sso_oidc_issuer_url: '',
    sso_oidc_client_id: '',
    sso_oidc_client_secret: '',
    sso_oidc_client_secret_configured: false,
    sso_oidc_redirect_url: '',
    sso_oidc_scopes: ['openid', 'profile', 'email', 'dbre'],
    sso_oidc_trust_mfa: false,
    sso_cloudflare_enabled: false,
    sso_cloudflare_display_name: 'Cloudflare',
    sso_cloudflare_issuer_url: '',
    sso_cloudflare_client_id: '',
    sso_cloudflare_client_secret: '',
    sso_cloudflare_client_secret_configured: false,
    sso_cloudflare_redirect_url: '',
    sensitive_export_reviewer_user_ids: [],
    sensitive_query_access_reviewer_user_ids: [],
    require_non_sensitive_export_review: true,
    workflow_multi_step_bypass_user_ids: [],
    workflow_multi_step_bypass_auth_groups: [],
    workflow_self_review_bypass_user_ids: [],
    workflow_self_review_bypass_auth_groups: [],
    workflow_self_execute_bypass_user_ids: [],
    workflow_self_execute_bypass_auth_groups: [],
    approval_policies: [],
    workflow_rules: [
      {
        id: 1,
        rule_name: 'Global DDL',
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
    sql_editor_app_timeout_seconds: 30,
    sql_editor_admin_app_timeout_seconds: 300,
    sql_editor_mysql_max_execution_time_ms: 25000,
    sql_editor_postgres_statement_timeout_ms: 25000,
    sql_editor_max_concurrent_queries_per_user: 2,
    sql_editor_queries_per_minute_per_user: 10,
    sql_editor_max_concurrent_queries_per_agent: 2,
    sql_editor_queries_per_minute_per_agent: 10,
    agent_unmasked_retention_minutes: 5,
    sql_export_app_timeout_seconds: 120,
    sql_export_mysql_max_execution_time_ms: 90000,
    sql_export_postgres_statement_timeout_ms: 90000,
    mysql_rollback_enabled: false,
    mysql_rollback_engine: 'hybrid',
    mysql_rollback_my2sql_path: 'my2sql',
    mysql_rollback_generation_timeout_seconds: 30,
    mysql_rollback_max_sql_bytes: 5 * 1024 * 1024,
    db_metadata_inventory_enabled: true,
    db_metadata_inventory_regions: ['ap-northeast-1'],
    db_metadata_inventory_engines: ['aurora-mysql', 'aurora-postgresql', 'redis'],
    db_metadata_inventory_cron: '0 9 * * *',
    db_metadata_inventory_sync_interval_minutes: 5,
    db_metadata_object_enabled: true,
    db_metadata_object_enabled_connection_ids: [12, 18],
    db_metadata_object_cron: '0 10 * * *',
    db_metadata_object_sync_interval_minutes: 60,
    db_metadata_account_enabled: false,
    db_metadata_account_enabled_connection_ids: [],
    db_metadata_account_cron: '0 11 * * *',
    db_metadata_account_sync_interval_minutes: 60,
    db_metadata_cron_timezone: 'Asia/Taipei',
    ddl_ghost_enabled: false,
    ddl_ptosc_enabled: false,
    ddl_native_lock_wait_timeout_seconds: 1,
    ddl_native_lock_wait_max_retries: 3,
    ddl_native_precheck_long_trx_seconds: 3,
    db_metadata_partition_alert_days: 30,
    db_metadata_partition_suggest_count: 3,
    db_metadata_snowflake_epoch_ms: 1600000000000,
    db_metadata_snowflake_shift: 22,
    data_archive_enabled: false,
    change_plan_creation_enabled: false,
    ...overrides,
  }
}

function mockSettingsDependencies() {
  mockedListSettingsDBConnections.mockResolvedValue({
    connections: [
      { id: 12, name: 'analytics-ro', db_type: 'mysql', host: 'db-a.internal', port: 3306 },
      { id: 18, name: 'warehouse-ro', db_type: 'postgres', host: 'pg-a.internal', port: 5432 },
      { id: 19, name: 'cache-redis', db_type: 'redis', host: 'redis.internal', port: 6379 },
    ],
  })
  mockedListUsers.mockResolvedValue({ users: [] })
  mockedListSettingsUsers.mockResolvedValue({ users: [] })
  mockedListAuthGroups.mockResolvedValue({
    auth_groups: [
      { name: 'data_owner', label: 'Data Owner', description: '', system_defined: true, user_count: 1 },
      { name: 'dba', label: 'DBA', description: '', system_defined: true, user_count: 1 },
    ],
  })
}

function renderSettingsPage() {
  return renderSettingsPageSection('workflow')
}

function renderSettingsPageSection(section: 'workflow' | 'scans' | 'query-execution' | 'integrations') {
  render(
    <MemoryRouter initialEntries={[`/settings/${section}`]}>
      <ToastProvider>
        <SettingsPage section={section} />
      </ToastProvider>
    </MemoryRouter>,
  )
}

describe('SettingsPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    mockedGetSettings.mockReset()
    mockedListSettingsDBConnections.mockReset()
    mockedPreviewWorkflowRules.mockReset()
    mockedListUsers.mockReset()
    mockedListSettingsUsers.mockReset()
    mockedListAuthGroups.mockReset()
    mockedPatchSettings.mockReset()
    mockedPreviewWorkflowRules.mockResolvedValue({ previews: [] })
    mockedListSettingsUsers.mockResolvedValue({ users: [] })
  })

  it('共用 save handler 會儲存目前 section 的設定', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({ ddl_ghost_enabled: true, ddl_ptosc_enabled: true })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('workflow')
    expect(await screen.findByText('工作流程安全例外')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalled())
    expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      ddl_ghost_enabled: true,
      ddl_ptosc_enabled: true,
      workflow_rules: settings.workflow_rules,
    }))
    expect(await screen.findByText('平台設定已更新。')).toBeInTheDocument()
  })

  it('query execution 顯示 Online DDL binary readiness 並可更新 enablement', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({
      ddl_ghost_enabled: false,
      online_ddl_tools: { 'gh-ost': { available: true, version: '1.1.6' }, 'pt-osc': { available: false } },
      data_archive_tool: { available: true, version: '3.7.1' },
    })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue({ ...settings, ddl_ghost_enabled: true })
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    expect(await screen.findByText('可用 · 1.1.6')).toBeInTheDocument()
    expect(screen.getByText('此 image 未提供 binary')).toBeInTheDocument()
    expect(screen.getByText('Hybrid：prior backup + my2sql fallback')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('switch', { name: '啟用 gh-ost DDL 執行' }))
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      sql_editor_app_timeout_seconds: 30,
      sql_editor_admin_app_timeout_seconds: 300,
      sql_editor_mysql_max_execution_time_ms: 25000,
      sql_editor_postgres_statement_timeout_ms: 25000,
      sql_editor_max_concurrent_queries_per_user: 2,
      sql_editor_queries_per_minute_per_user: 10,
      sql_editor_max_concurrent_queries_per_agent: 2,
      sql_editor_queries_per_minute_per_agent: 10,
      agent_unmasked_retention_minutes: 5,
      sql_export_app_timeout_seconds: 120,
      sql_export_mysql_max_execution_time_ms: 90000,
      sql_export_postgres_statement_timeout_ms: 90000,
      mysql_rollback_enabled: false,
      mysql_rollback_engine: 'hybrid',
      mysql_rollback_my2sql_path: 'my2sql',
      mysql_rollback_generation_timeout_seconds: 30,
      mysql_rollback_max_sql_bytes: 5 * 1024 * 1024,
      ddl_ghost_enabled: true,
      ddl_ptosc_enabled: false,
    })))
    expect(screen.getByText('可用 · 1.1.6')).toBeInTheDocument()
  })

  // The native DDL lock wait guard is what keeps a queued ALTER from blocking a hot table;
  // if the form dropped these values, every save would silently reset the DBA's tuning.
  it('query execution 可調整原生 DDL lock_wait_timeout 與重試次數', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({ ddl_native_lock_wait_timeout_seconds: 1, ddl_native_lock_wait_max_retries: 3 })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    fireEvent.change(await screen.findByLabelText('lock_wait_timeout（秒，1–60）'), { target: { value: '2' } })
    fireEvent.change(screen.getByLabelText('每句最多手動重試次數（1–10）'), { target: { value: '5' } })
    fireEvent.change(screen.getByLabelText('執行前檢查：長交易門檻（秒，1–3600）'), { target: { value: '10' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      ddl_native_lock_wait_timeout_seconds: 2,
      ddl_native_lock_wait_max_retries: 5,
      ddl_native_precheck_long_trx_seconds: 10,
    })))
  })

  // The per-user query limits are what stop a bot from saturating a prod replica with
  // short heavy queries; if the form dropped them, the backend would reject every save.
  // One agent account answers for many people, so its limits are set apart from a person's: raising them must
  // not raise what each person gets, and the other way round.
  it('query execution 可單獨調整 agent 帳號的查詢上限，不影響每人的上限', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings()
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    fireEvent.change(await screen.findByLabelText('每個 agent 同時執行查詢上限'), { target: { value: '8' } })
    fireEvent.change(screen.getByLabelText('每個 agent 每分鐘查詢上限'), { target: { value: '60' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      sql_editor_max_concurrent_queries_per_user: 2,
      sql_editor_queries_per_minute_per_user: 10,
      sql_editor_max_concurrent_queries_per_agent: 8,
      sql_editor_queries_per_minute_per_agent: 60,
      agent_unmasked_retention_minutes: 5,
    })))
  })

  it('query execution 可調整 SQL Editor 每人併發與每分鐘查詢上限', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings()
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    fireEvent.change(await screen.findByLabelText('每人同時執行查詢上限'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('每人每分鐘查詢上限'), { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      sql_editor_max_concurrent_queries_per_user: 1,
      sql_editor_queries_per_minute_per_user: 5,
      sql_editor_max_concurrent_queries_per_agent: 2,
      sql_editor_queries_per_minute_per_agent: 10,
      agent_unmasked_retention_minutes: 5,
    })))
  })

  // The save payload is built from explicit form fields; a field the form forgets
  // would be sent as missing and silently turn Data Archive off on every save.
  it('從其他 section 儲存時保留已啟用的資料歸檔旗標', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({ data_archive_enabled: true })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('workflow')
    expect(await screen.findByText('工作流程安全例外')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({ data_archive_enabled: true })))
  })

  it('query execution 顯示 pt-archiver readiness 並可切換資料歸檔', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({ data_archive_enabled: false, data_archive_tool: { available: true, version: '3.7.1' } })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue({ ...settings, data_archive_enabled: true })
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    expect(await screen.findByText('可用 · pt-archiver 3.7.1')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('switch', { name: '啟用資料歸檔' }))
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({ data_archive_enabled: true })))
  })

  it('query execution 可切換變更計畫建立，讓管理員不需重啟服務即可開關', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({ change_plan_creation_enabled: false })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue({ ...settings, change_plan_creation_enabled: true })
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')
    fireEvent.click(await screen.findByRole('switch', { name: '啟用變更計畫建立' }))
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({ change_plan_creation_enabled: true })))
  })

  it('共用 save handler 失敗時在 integrations route 顯示錯誤', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings())
    mockedPatchSettings.mockRejectedValue(new Error('offline'))
    mockSettingsDependencies()
    renderSettingsPageSection('integrations')
    fireEvent.click(await screen.findByRole('button', { name: 'Save Settings' }))
    expect(await screen.findByText('Failed to update platform settings.')).toBeInTheDocument()
  })

  it('繁中 Integrations 保留 enum、URL、scope 與既有 secret 契約', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({
      lark_app_id: 'cli_raw',
      lark_app_secret_configured: true,
      lark_card_verification_token_configured: true,
      lark_oauth_redirect_url: 'https://maestro.example.com/api/auth/lark/login/callback',
      sso_oidc_client_secret_configured: true,
      sso_oidc_issuer_url: 'https://auth.example.com/application/o/dbre-maestro',
      sso_oidc_client_id: 'dbre-client',
      sso_oidc_redirect_url: 'https://dbre.example.com/api/auth/sso/callback',
    })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue({ ...settings, lark_interactive_cards_enabled: true, sso_oidc_enabled: true })
    mockSettingsDependencies()

    renderSettingsPageSection('integrations')

    expect(await screen.findByText('Lark 通知')).toBeInTheDocument()
    expect(screen.getByText('OIDC SSO')).toBeInTheDocument()
    expect(screen.getByText('Lark App Secret（已設定）')).toBeInTheDocument()
    expect(screen.getByText('Client Secret（已設定）')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('switch', { name: '啟用互動式工單卡片' }))
    fireEvent.click(screen.getByRole('switch', { name: '啟用 OIDC SSO 登入' }))
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))

    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      lark_app_id: 'cli_raw',
      lark_app_secret: '',
      lark_app_secret_configured: true,
      lark_interactive_cards_enabled: true,
      lark_card_callback_mode: 'http',
      lark_card_verification_token: '',
      lark_card_verification_token_configured: true,
      lark_oauth_site: 'lark',
      lark_oauth_redirect_url: 'https://maestro.example.com/api/auth/lark/login/callback',
      sso_oidc_enabled: true,
      sso_oidc_client_id: 'dbre-client',
      sso_oidc_client_secret: '',
      sso_oidc_client_secret_configured: true,
      sso_oidc_issuer_url: 'https://auth.example.com/application/o/dbre-maestro',
      sso_oidc_redirect_url: 'https://dbre.example.com/api/auth/sso/callback',
      sso_oidc_scopes: ['openid', 'profile', 'email', 'dbre'],
    })))
  })

  // The Cloudflare login used to be set only by environment variables, so nobody could see on the platform
  // whether it was on. It is set up here like the Authentik login, and its secret is never sent back.
  it('sets up the Cloudflare login on the integrations page like the OIDC SSO, keeping a stored secret', async () => {
    const settings = makeSettings({
      sso_cloudflare_issuer_url: 'https://team.cloudflareaccess.com/cdn-cgi/access/sso/oidc/abc',
      sso_cloudflare_client_id: 'cf-client',
      sso_cloudflare_client_secret_configured: true,
      sso_cloudflare_redirect_url: 'https://dbre.example.com/api/auth/sso/callback',
    })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue({ ...settings, sso_cloudflare_enabled: true })
    mockSettingsDependencies()
    renderSettingsPageSection('integrations')

    expect(await screen.findByText('Cloudflare Login')).toBeInTheDocument()
    expect(screen.getByText(/Cloudflare MFA is never trusted/)).toBeInTheDocument()
    expect(screen.getByText('Cloudflare Client Secret (Configured)')).toBeInTheDocument()
    // Cloudflare has no trust-MFA switch: the provider's MFA is never trusted.
    expect(screen.getAllByRole('switch', { name: /Trust provider MFA/ })).toHaveLength(1)

    fireEvent.click(screen.getByRole('switch', { name: 'Enable Cloudflare login' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      sso_cloudflare_enabled: true,
      sso_cloudflare_display_name: 'Cloudflare',
      sso_cloudflare_issuer_url: 'https://team.cloudflareaccess.com/cdn-cgi/access/sso/oidc/abc',
      sso_cloudflare_client_id: 'cf-client',
      sso_cloudflare_client_secret: '',
      sso_cloudflare_client_secret_configured: true,
      sso_cloudflare_redirect_url: 'https://dbre.example.com/api/auth/sso/callback',
    })))
  })

  // Environment variables win over the page field by field (the test environment today: the OIDC client id
  // and secret come from a Kubernetes secret, the rest is on the page). A field the environment sets is shown
  // locked with its variable named; every other field stays editable, so a partial environment never leaves
  // a login that nobody can complete.
  it('locks only the fields that environment variables set, and names those variables', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings({
      env_locked_fields: ['lark_app_id', 'sso_oidc_client_id', 'sso_oidc_client_secret'],
      lark_app_id: 'cli_env',
      sso_oidc_client_id: 'env-client',
      sso_oidc_client_secret_configured: true,
      sso_oidc_issuer_url: 'https://auth.example.com/o/page',
    }))
    mockSettingsDependencies()
    renderSettingsPageSection('integrations')

    expect(await screen.findByText(/SSO_OIDC_CLIENT_ID, SSO_OIDC_CLIENT_SECRET\. These fields are read-only here/)).toBeInTheDocument()
    expect(screen.getByText(/environment variables, which take precedence over this page: LARK_APP_ID\./)).toBeInTheDocument()
    expect(screen.getByDisplayValue('env-client')).toBeDisabled()
    expect(screen.getByDisplayValue('cli_env')).toBeDisabled()
    // Fields the environment does not set stay editable.
    expect(screen.getByDisplayValue('https://auth.example.com/o/page')).toBeEnabled()
    expect(screen.getByRole('switch', { name: 'Enable OIDC SSO login' })).toBeEnabled()
    expect(screen.getByRole('switch', { name: 'Enable Cloudflare login' })).toBeEnabled()
    // The Cloudflare section has no locked field, so no note.
    expect(screen.queryByText(/SSO_CLOUDFLARE_/)).not.toBeInTheDocument()
  })

  it('loads the settings page without depending on the users API', async () => {
    mockedGetSettings.mockResolvedValue({
      ...makeSettings(),
      lark_app_id: '',
      lark_app_secret_configured: false,
      lark_interactive_cards_enabled: false,
      lark_card_callback_mode: 'http',
      lark_card_verification_token_configured: false,
      lark_oauth_enabled: false,
      lark_oauth_site: 'lark',
      lark_oauth_redirect_url: '',
      sensitive_export_reviewer_user_ids: [],
      sensitive_query_access_reviewer_user_ids: [],
      require_non_sensitive_export_review: true,
      approval_policies: [
        { workflow_type: 'ddl', reviewer_user_ids: [7], reviewer_auth_groups: ['reviewer'], enabled: true },
        { workflow_type: 'sql_export_sensitive', reviewer_user_ids: [], reviewer_auth_groups: ['reviewer'], enabled: true },
      ],
      workflow_rules: [
        {
          id: 1,
          rule_name: 'Global DDL',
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
      sql_editor_app_timeout_seconds: 30,
      sql_editor_admin_app_timeout_seconds: 300,
      sql_editor_mysql_max_execution_time_ms: 25000,
      sql_editor_postgres_statement_timeout_ms: 25000,
      sql_editor_max_concurrent_queries_per_user: 2,
      sql_editor_queries_per_minute_per_user: 10,
      sql_editor_max_concurrent_queries_per_agent: 2,
      sql_editor_queries_per_minute_per_agent: 10,
      agent_unmasked_retention_minutes: 5,
      sql_export_app_timeout_seconds: 120,
      sql_export_mysql_max_execution_time_ms: 90000,
      sql_export_postgres_statement_timeout_ms: 90000,
      db_metadata_inventory_enabled: true,
      db_metadata_inventory_regions: ['ap-northeast-1'],
      db_metadata_inventory_engines: ['aurora-mysql', 'aurora-postgresql', 'redis'],
      db_metadata_inventory_cron: '0 9 * * *',
      db_metadata_inventory_sync_interval_minutes: 5,
      db_metadata_object_enabled: true,
      db_metadata_object_enabled_connection_ids: [12, 18],
      db_metadata_object_cron: '0 10 * * *',
      db_metadata_object_sync_interval_minutes: 60,
      db_metadata_account_enabled: false,
      db_metadata_account_enabled_connection_ids: [],
      db_metadata_account_cron: '0 11 * * *',
      db_metadata_account_sync_interval_minutes: 60,
      db_metadata_cron_timezone: 'Asia/Taipei',
    })
    mockedListSettingsDBConnections.mockResolvedValue({
      connections: [
        { id: 12, name: 'analytics-ro', db_type: 'mysql', host: 'db-a.internal', port: 3306 },
        { id: 18, name: 'warehouse-ro', db_type: 'postgres', host: 'pg-a.internal', port: 5432 },
      ],
    })
    mockedListUsers.mockResolvedValue({
      users: [
        { id: 7, username: 'leader', email: 'leader@example.com', lark_recipient: '', auth_groups: ['reviewer'], permissions: ['tickets.review', 'sql_editor.export_review'], db_connection_ids: [], protected: false, is_active: true, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z' },
      ],
    })
    mockedListAuthGroups.mockResolvedValue({
      auth_groups: [
        { name: 'data_owner', label: 'Data Owner', description: '', system_defined: true, user_count: 1 },
        { name: 'dba', label: 'DBA', description: '', system_defined: true, user_count: 1 },
      ],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SettingsPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('Workflow Rules')).toBeInTheDocument())
    expect(screen.getByText('Workflow Safety Exceptions')).toBeInTheDocument()
    expect(screen.queryByText('Metadata Scope')).not.toBeInTheDocument()
    expect(screen.getByDisplayValue('ap-northeast-1')).toBeInTheDocument()
    expect(screen.getByDisplayValue('0 9 * * *')).toBeInTheDocument()
    expect(screen.getByDisplayValue('Asia/Taipei')).toBeInTheDocument()
    expect(screen.getByDisplayValue('Global DDL')).toBeInTheDocument()
    expect(screen.getByText('Export timeout')).toBeInTheDocument()
    expect(screen.getByDisplayValue('120')).toBeInTheDocument()
    expect(screen.getAllByDisplayValue('90000')).toHaveLength(2)
    expect(screen.getAllByText('Data Owner').length).toBeGreaterThan(0)
    expect(screen.getAllByText('DBA').length).toBeGreaterThan(0)
    expect(screen.getAllByText('analytics-ro').length).toBeGreaterThan(0)
    expect(screen.getAllByText('warehouse-ro').length).toBeGreaterThan(0)
    expect(screen.getByText('2 selected of 2')).toBeInTheDocument()
    expect(screen.queryByText('Export Approval')).not.toBeInTheDocument()
    expect(screen.getAllByRole('checkbox', { name: 'analytics-ro' }).some((box) => (box as HTMLInputElement).checked)).toBe(true)
    expect(screen.getAllByRole('checkbox', { name: 'warehouse-ro' }).length).toBeGreaterThan(0)
    expect(screen.queryByText('ID 12')).not.toBeInTheDocument()
    expect(screen.queryByText('db-a.internal:3306')).not.toBeInTheDocument()
    expect(mockedListUsers).not.toHaveBeenCalled()
  })

  it('groups related settings into route-backed subpages', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings())
    mockSettingsDependencies()

    renderSettingsPage()

    const workflowSection = (await screen.findByText('Workflow Safety Exceptions')).closest('section')
    const scanSection = screen.getByText('Inventory Scan').closest('section')
    expect(workflowSection).not.toHaveClass('hidden')
    expect(scanSection).toHaveClass('hidden')

    expect(screen.getByRole('link', { name: 'Scans' })).toHaveAttribute('href', '/settings/scans')
  })

  it('shows the section selected by the route', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings())
    mockSettingsDependencies()

    renderSettingsPageSection('scans')

    const scanSection = (await screen.findByText('Inventory Scan')).closest('section')
    expect(scanSection).not.toHaveClass('hidden')
    expect(screen.getByText('Workflow Rules').closest('section')).toHaveClass('hidden')
  })

  it('繁中 Scans 顯示不改寫排程、引擎與連線 payload', async () => {
    await i18n.changeLanguage('zh-TW')
    const settings = makeSettings({
      db_metadata_account_enabled: true,
      db_metadata_account_enabled_connection_ids: [12],
    })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()

    renderSettingsPageSection('scans')

    expect(await screen.findByText('資料庫帳號掃描')).toBeInTheDocument()
    expect(screen.getByText('Inventory 掃描')).toBeInTheDocument()
    expect(screen.getByText('物件掃描')).toBeInTheDocument()
    expect(screen.getByDisplayValue('ap-northeast-1')).toBeInTheDocument()
    expect(screen.getByDisplayValue('aurora-mysql, aurora-postgresql, redis')).toBeInTheDocument()
    expect(screen.getByDisplayValue('Asia/Taipei')).toBeInTheDocument()
    expect(screen.getAllByRole('checkbox', { name: 'analytics-ro' }).every((box) => (box as HTMLInputElement).checked)).toBe(true)

    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      db_metadata_inventory_enabled: true,
      db_metadata_inventory_regions: ['ap-northeast-1'],
      db_metadata_inventory_engines: ['aurora-mysql', 'aurora-postgresql', 'redis'],
      db_metadata_inventory_cron: '0 9 * * *',
      db_metadata_object_enabled: true,
      db_metadata_object_enabled_connection_ids: [12, 18],
      db_metadata_object_cron: '0 10 * * *',
      db_metadata_account_enabled: true,
      db_metadata_account_enabled_connection_ids: [12],
      db_metadata_account_cron: '0 11 * * *',
      db_metadata_cron_timezone: 'Asia/Taipei',
    })))
  })

  it('locks production workflow execution switches to approval required and manual execution', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings({
      app_env: 'production',
      workflow_rules: [
        {
          id: 1,
          rule_name: 'Global DDL',
          ticket_type: 'ddl',
          db_connection_id: null,
          export_sensitivity: null,
          approval_enabled: false,
          execution_mode: 'auto_after_approval',
          approval_auth_groups: ['data_owner'],
          executor_auth_groups: ['dba'],
          priority: 100,
          enabled: true,
        },
      ],
    }))
    mockSettingsDependencies()

    renderSettingsPage()

    const approval = await screen.findByRole('switch', { name: 'Global DDL approval enabled' })
    const autoExecute = screen.getByRole('switch', { name: 'Global DDL auto execute after approval' })
    expect(approval).toBeDisabled()
    expect(approval).toHaveAttribute('aria-checked', 'true')
    expect(autoExecute).toBeDisabled()
    expect(autoExecute).toHaveAttribute('aria-checked', 'false')
  })

  it('allows non-production redis workflow rules to combine no approval with auto execution', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings({
      app_env: 'staging',
      workflow_rules: [
        {
          id: 1,
          rule_name: 'Global Redis Command',
          ticket_type: 'redis_command',
          db_connection_id: null,
          export_sensitivity: null,
          approval_enabled: false,
          execution_mode: 'auto_after_approval',
          approval_auth_groups: [],
          executor_auth_groups: [],
          priority: 100,
          enabled: true,
        },
      ],
    }))
    mockSettingsDependencies()

    renderSettingsPage()

    const approval = await screen.findByRole('switch', { name: 'Global Redis Command approval enabled' })
    const autoExecute = screen.getByRole('switch', { name: 'Global Redis Command auto execute after approval' })
    expect(approval).not.toBeDisabled()
    expect(approval).toHaveAttribute('aria-checked', 'false')
    expect(autoExecute).not.toBeDisabled()
    expect(autoExecute).toHaveAttribute('aria-checked', 'true')
  })

  // Without approval the platform approves the ticket itself. Offering approval groups there suggests a
  // person still reviews it, so the picker is replaced by an explanation until approval is turned on.
  it('hides the approval group picker while a workflow rule needs no approval', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings({
      app_env: 'staging',
      workflow_rules: [
        {
          id: 1,
          rule_name: 'Global DDL',
          ticket_type: 'ddl',
          db_connection_id: null,
          export_sensitivity: null,
          approval_enabled: false,
          execution_mode: 'auto_after_approval',
          approval_auth_groups: ['dba'],
          executor_auth_groups: [],
          priority: 100,
          enabled: true,
        },
      ],
    }))
    mockSettingsDependencies()

    renderSettingsPage()

    const approval = await screen.findByRole('switch', { name: 'Global DDL approval enabled' })
    expect(screen.getByText('Approval is off for this rule: the platform approves the ticket itself, so approval auth groups are not used.')).toBeInTheDocument()
    // Other settings on the page have their own group checkboxes, so compare the count.
    const before = screen.queryAllByRole('checkbox', { name: 'DBA' }).length

    fireEvent.click(approval)
    await waitFor(() => expect(screen.queryByText(/Approval is off for this rule/)).not.toBeInTheDocument())
    expect(screen.queryAllByRole('checkbox', { name: 'DBA' })).toHaveLength(before + 1)
  })

  it('filters workflow DB connection options by ticket type', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings({
      workflow_rules: [
        {
          id: 1,
          rule_name: 'Global DDL',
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
        {
          id: 2,
          rule_name: 'Global Redis Command',
          ticket_type: 'redis_command',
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
    }))
    mockSettingsDependencies()

    renderSettingsPage()

    const ddlConnection = await screen.findByRole('button', { name: 'Workflow rule 1 DB connection' })
    fireEvent.click(ddlConnection)
    let options = within(screen.getByRole('listbox', { name: 'Workflow rule 1 DB connection options' }))
    expect(options.getByRole('option', { name: 'analytics-ro' })).toBeInTheDocument()
    expect(options.getByRole('option', { name: 'warehouse-ro' })).toBeInTheDocument()
    expect(options.queryByRole('option', { name: 'cache-redis' })).not.toBeInTheDocument()

    fireEvent.click(ddlConnection)
    const redisConnection = screen.getByRole('button', { name: 'Workflow rule 2 DB connection' })
    fireEvent.click(redisConnection)
    options = within(screen.getByRole('listbox', { name: 'Workflow rule 2 DB connection options' }))
    expect(options.getByRole('option', { name: 'cache-redis' })).toBeInTheDocument()
    expect(options.queryByRole('option', { name: 'analytics-ro' })).not.toBeInTheDocument()
    expect(options.queryByRole('option', { name: 'warehouse-ro' })).not.toBeInTheDocument()
  })

  // The 250ms delay before recomputing the workflow preview is there for
  // editing. Applying it to the first load only made the page finish later.
  it('頁面載入後立即請求審批規則預覽，不套用編輯時的延遲', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings())
    mockSettingsDependencies()

    renderSettingsPage()

    const startedAt = performance.now()
    await waitFor(() => expect(mockedPreviewWorkflowRules).toHaveBeenCalledTimes(1), { interval: 10 })
    expect(performance.now() - startedAt).toBeLessThan(200)
  })

  // The page had nine blocks in the order they were added, with the SQL Editor's four spread across it
  // (timeout, limits, then DDL and archive blocks, then the editor's admin and export timeouts). Settings for
  // one feature sit in one block: the editor's together, ticket execution together, data archive on its own.
  it('groups query and execution settings by the feature they belong to', async () => {
    mockedGetSettings.mockResolvedValue(makeSettings())
    mockSettingsDependencies()
    renderSettingsPageSection('query-execution')

    const blockOf = (title: string) => screen.getByText(title).closest('section') as HTMLElement
    const editor = blockOf(await screen.findByText('SQL Editor').then((node) => node.textContent as string))
    for (const part of ['Query timeout', 'Query limits', 'Administrator console timeout', 'Export timeout']) {
      expect(within(editor).getByText(part)).toBeInTheDocument()
    }
    const tickets = blockOf('Ticket Execution')
    for (const part of ['Change Plan', 'Online DDL Tools', 'Native DDL Lock Wait Guard', 'MySQL Rollback']) {
      expect(within(tickets).getByText(part)).toBeInTheDocument()
    }
    expect(within(tickets).queryByText('Export timeout')).not.toBeInTheDocument()
    expect(blockOf('Data Archive (pt-archiver)')).not.toBe(tickets)
  })

  // Each scan chooses which connections it covers. They were one large card per connection, three to a row,
  // in two places: fine for five connections, hundreds of rows for a thousand. A fixed-height list with a
  // search and "select all shown" keeps the page the same length and makes picking many of them practical.
  it('picks scan connections from a searchable list, in bulk, and saves the same id lists', async () => {
    const settings = makeSettings({ db_metadata_account_enabled_connection_ids: [], db_metadata_object_enabled_connection_ids: [] })
    mockedGetSettings.mockResolvedValue(settings)
    mockedPatchSettings.mockResolvedValue(settings)
    mockSettingsDependencies()
    renderSettingsPageSection('scans')

    const lists = await screen.findAllByRole('group', { name: 'Included DB Connections' })
    expect(lists).toHaveLength(2)
    const [accountList, objectList] = lists
    // One connection, ticked on its own.
    fireEvent.click(within(accountList).getByRole('checkbox', { name: 'analytics-ro' }))
    // Many at once: narrow the object list with the search, then take everything shown.
    const searches = screen.getAllByLabelText('Search Included DB Connections')
    fireEvent.change(searches[1], { target: { value: 'warehouse' } })
    fireEvent.click(within(objectList.parentElement as HTMLElement).getByRole('button', { name: 'Select all shown (1)' }))

    fireEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(mockedPatchSettings).toHaveBeenCalledWith(expect.objectContaining({
      db_metadata_account_enabled_connection_ids: [12],
      db_metadata_object_enabled_connection_ids: [18],
    })))
  })
})
