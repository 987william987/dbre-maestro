import { apiClient } from '@/shared/api/client'
import type { DBConnection } from '@/shared/types/dbConnection'
import type { PlatformSettings, WorkflowRule, WorkflowRulePreview } from '@/shared/types/settings'

function normalizeSettings(settings: PlatformSettings): PlatformSettings {
  return {
    app_env: typeof settings.app_env === 'string' ? settings.app_env : '',
    sensitive_export_reviewer_user_ids: Array.isArray(settings.sensitive_export_reviewer_user_ids)
      ? settings.sensitive_export_reviewer_user_ids
      : [],
    sensitive_query_access_reviewer_user_ids: Array.isArray(settings.sensitive_query_access_reviewer_user_ids)
      ? settings.sensitive_query_access_reviewer_user_ids
      : [],
    workflow_multi_step_bypass_user_ids: Array.isArray(settings.workflow_multi_step_bypass_user_ids) ? settings.workflow_multi_step_bypass_user_ids : [],
    workflow_multi_step_bypass_auth_groups: Array.isArray(settings.workflow_multi_step_bypass_auth_groups) ? settings.workflow_multi_step_bypass_auth_groups : [],
    workflow_self_review_bypass_user_ids: Array.isArray(settings.workflow_self_review_bypass_user_ids) ? settings.workflow_self_review_bypass_user_ids : [],
    workflow_self_review_bypass_auth_groups: Array.isArray(settings.workflow_self_review_bypass_auth_groups) ? settings.workflow_self_review_bypass_auth_groups : [],
    workflow_self_execute_bypass_user_ids: Array.isArray(settings.workflow_self_execute_bypass_user_ids) ? settings.workflow_self_execute_bypass_user_ids : [],
    workflow_self_execute_bypass_auth_groups: Array.isArray(settings.workflow_self_execute_bypass_auth_groups) ? settings.workflow_self_execute_bypass_auth_groups : [],
    require_non_sensitive_export_review: typeof settings.require_non_sensitive_export_review === 'boolean'
      ? settings.require_non_sensitive_export_review
      : true,
    approval_policies: Array.isArray(settings.approval_policies)
      ? settings.approval_policies.map((policy) => ({
          workflow_type: policy.workflow_type,
          reviewer_user_ids: Array.isArray(policy.reviewer_user_ids) ? policy.reviewer_user_ids : [],
          reviewer_auth_groups: Array.isArray(policy.reviewer_auth_groups) ? policy.reviewer_auth_groups : [],
          enabled: typeof policy.enabled === 'boolean' ? policy.enabled : true,
        }))
      : [],
    workflow_rules: Array.isArray(settings.workflow_rules)
      ? settings.workflow_rules.map(normalizeWorkflowRule)
      : [],
    lark_app_id: typeof settings.lark_app_id === 'string' ? settings.lark_app_id : '',
    lark_app_secret: typeof settings.lark_app_secret === 'string' ? settings.lark_app_secret : '',
    lark_app_secret_configured: typeof settings.lark_app_secret_configured === 'boolean' ? settings.lark_app_secret_configured : false,
    lark_interactive_cards_enabled: typeof settings.lark_interactive_cards_enabled === 'boolean' ? settings.lark_interactive_cards_enabled : false,
    lark_card_callback_mode: settings.lark_card_callback_mode === 'long_connection' ? 'long_connection' : 'http',
    lark_card_verification_token: typeof settings.lark_card_verification_token === 'string' ? settings.lark_card_verification_token : '',
    lark_card_verification_token_configured: typeof settings.lark_card_verification_token_configured === 'boolean' ? settings.lark_card_verification_token_configured : false,
    lark_oauth_enabled: typeof settings.lark_oauth_enabled === 'boolean' ? settings.lark_oauth_enabled : false,
    lark_oauth_site: settings.lark_oauth_site === 'feishu' ? 'feishu' : 'lark',
    lark_oauth_redirect_url: typeof settings.lark_oauth_redirect_url === 'string' ? settings.lark_oauth_redirect_url : '',
    sso_oidc_enabled: typeof settings.sso_oidc_enabled === 'boolean' ? settings.sso_oidc_enabled : false,
    sso_oidc_display_name: typeof settings.sso_oidc_display_name === 'string' ? settings.sso_oidc_display_name : 'Authentik',
    sso_oidc_issuer_url: typeof settings.sso_oidc_issuer_url === 'string' ? settings.sso_oidc_issuer_url : '',
    sso_oidc_client_id: typeof settings.sso_oidc_client_id === 'string' ? settings.sso_oidc_client_id : '',
    sso_oidc_client_secret: typeof settings.sso_oidc_client_secret === 'string' ? settings.sso_oidc_client_secret : '',
    sso_oidc_client_secret_configured: typeof settings.sso_oidc_client_secret_configured === 'boolean' ? settings.sso_oidc_client_secret_configured : false,
    sso_oidc_redirect_url: typeof settings.sso_oidc_redirect_url === 'string' ? settings.sso_oidc_redirect_url : '',
    sso_oidc_scopes: Array.isArray(settings.sso_oidc_scopes) ? settings.sso_oidc_scopes : ['openid', 'profile', 'email', 'dbre'],
    sso_oidc_trust_mfa: typeof settings.sso_oidc_trust_mfa === 'boolean' ? settings.sso_oidc_trust_mfa : false,
    sso_cloudflare_enabled: typeof settings.sso_cloudflare_enabled === 'boolean' ? settings.sso_cloudflare_enabled : false,
    sso_cloudflare_display_name: typeof settings.sso_cloudflare_display_name === 'string' ? settings.sso_cloudflare_display_name : 'Cloudflare',
    sso_cloudflare_issuer_url: typeof settings.sso_cloudflare_issuer_url === 'string' ? settings.sso_cloudflare_issuer_url : '',
    sso_cloudflare_client_id: typeof settings.sso_cloudflare_client_id === 'string' ? settings.sso_cloudflare_client_id : '',
    sso_cloudflare_client_secret: typeof settings.sso_cloudflare_client_secret === 'string' ? settings.sso_cloudflare_client_secret : '',
    sso_cloudflare_client_secret_configured: typeof settings.sso_cloudflare_client_secret_configured === 'boolean' ? settings.sso_cloudflare_client_secret_configured : false,
    sso_cloudflare_redirect_url: typeof settings.sso_cloudflare_redirect_url === 'string' ? settings.sso_cloudflare_redirect_url : '',
    env_locked_fields: Array.isArray(settings.env_locked_fields) ? settings.env_locked_fields : [],
    sql_editor_app_timeout_seconds:
      typeof settings.sql_editor_app_timeout_seconds === 'number' ? settings.sql_editor_app_timeout_seconds : 30,
    sql_editor_admin_app_timeout_seconds:
      typeof settings.sql_editor_admin_app_timeout_seconds === 'number' ? settings.sql_editor_admin_app_timeout_seconds : 300,
    sql_editor_mysql_max_execution_time_ms:
      typeof settings.sql_editor_mysql_max_execution_time_ms === 'number' ? settings.sql_editor_mysql_max_execution_time_ms : 25000,
    sql_editor_postgres_statement_timeout_ms:
      typeof settings.sql_editor_postgres_statement_timeout_ms === 'number' ? settings.sql_editor_postgres_statement_timeout_ms : 25000,
    sql_editor_max_concurrent_queries_per_user:
      typeof settings.sql_editor_max_concurrent_queries_per_user === 'number' ? settings.sql_editor_max_concurrent_queries_per_user : 2,
    sql_editor_queries_per_minute_per_user:
      typeof settings.sql_editor_queries_per_minute_per_user === 'number' ? settings.sql_editor_queries_per_minute_per_user : 10,
    sql_editor_max_concurrent_queries_per_agent:
      typeof settings.sql_editor_max_concurrent_queries_per_agent === 'number' ? settings.sql_editor_max_concurrent_queries_per_agent : 2,
    sql_editor_queries_per_minute_per_agent:
      typeof settings.sql_editor_queries_per_minute_per_agent === 'number' ? settings.sql_editor_queries_per_minute_per_agent : 10,
    agent_unmasked_retention_minutes:
      typeof settings.agent_unmasked_retention_minutes === 'number' ? settings.agent_unmasked_retention_minutes : 5,
    sql_export_app_timeout_seconds:
      typeof settings.sql_export_app_timeout_seconds === 'number' ? settings.sql_export_app_timeout_seconds : 30,
    sql_export_mysql_max_execution_time_ms:
      typeof settings.sql_export_mysql_max_execution_time_ms === 'number' ? settings.sql_export_mysql_max_execution_time_ms : 25000,
    sql_export_postgres_statement_timeout_ms:
      typeof settings.sql_export_postgres_statement_timeout_ms === 'number' ? settings.sql_export_postgres_statement_timeout_ms : 25000,
    mysql_rollback_enabled: typeof settings.mysql_rollback_enabled === 'boolean' ? settings.mysql_rollback_enabled : false,
    mysql_rollback_engine:
      settings.mysql_rollback_engine === 'my2sql' || settings.mysql_rollback_engine === 'prior_backup' || settings.mysql_rollback_engine === 'hybrid'
        ? settings.mysql_rollback_engine
        : 'hybrid',
    mysql_rollback_my2sql_path: typeof settings.mysql_rollback_my2sql_path === 'string' ? settings.mysql_rollback_my2sql_path : 'my2sql',
    mysql_rollback_generation_timeout_seconds:
      typeof settings.mysql_rollback_generation_timeout_seconds === 'number' ? settings.mysql_rollback_generation_timeout_seconds : 30,
    mysql_rollback_max_sql_bytes:
      typeof settings.mysql_rollback_max_sql_bytes === 'number' ? settings.mysql_rollback_max_sql_bytes : 5 * 1024 * 1024,
    db_metadata_inventory_enabled: typeof settings.db_metadata_inventory_enabled === 'boolean' ? settings.db_metadata_inventory_enabled : true,
    db_metadata_inventory_regions: Array.isArray(settings.db_metadata_inventory_regions) ? settings.db_metadata_inventory_regions : [],
    db_metadata_inventory_engines: Array.isArray(settings.db_metadata_inventory_engines) ? settings.db_metadata_inventory_engines : ['aurora-mysql', 'aurora-postgresql', 'redis'],
    db_metadata_inventory_cron: typeof settings.db_metadata_inventory_cron === 'string' ? settings.db_metadata_inventory_cron : '0 9 * * *',
    db_metadata_inventory_sync_interval_minutes:
      typeof settings.db_metadata_inventory_sync_interval_minutes === 'number' ? settings.db_metadata_inventory_sync_interval_minutes : 5,
    db_metadata_object_enabled: typeof settings.db_metadata_object_enabled === 'boolean' ? settings.db_metadata_object_enabled : true,
    db_metadata_object_enabled_connection_ids: Array.isArray(settings.db_metadata_object_enabled_connection_ids)
      ? settings.db_metadata_object_enabled_connection_ids
      : [],
    db_metadata_object_cron: typeof settings.db_metadata_object_cron === 'string' ? settings.db_metadata_object_cron : '0 10 * * *',
    db_metadata_object_sync_interval_minutes:
      typeof settings.db_metadata_object_sync_interval_minutes === 'number' ? settings.db_metadata_object_sync_interval_minutes : 60,
    db_metadata_partition_alert_days:
      typeof settings.db_metadata_partition_alert_days === 'number' ? settings.db_metadata_partition_alert_days : 30,
    db_metadata_partition_suggest_count:
      typeof settings.db_metadata_partition_suggest_count === 'number' ? settings.db_metadata_partition_suggest_count : 3,
    db_metadata_snowflake_epoch_ms:
      typeof settings.db_metadata_snowflake_epoch_ms === 'number' ? settings.db_metadata_snowflake_epoch_ms : 1600000000000,
    db_metadata_snowflake_shift:
      typeof settings.db_metadata_snowflake_shift === 'number' ? settings.db_metadata_snowflake_shift : 22,
    db_metadata_account_enabled: typeof settings.db_metadata_account_enabled === 'boolean' ? settings.db_metadata_account_enabled : false,
    db_metadata_account_enabled_connection_ids: Array.isArray(settings.db_metadata_account_enabled_connection_ids)
      ? settings.db_metadata_account_enabled_connection_ids
      : [],
    db_metadata_account_cron: typeof settings.db_metadata_account_cron === 'string' ? settings.db_metadata_account_cron : '0 11 * * *',
    db_metadata_account_sync_interval_minutes:
      typeof settings.db_metadata_account_sync_interval_minutes === 'number' ? settings.db_metadata_account_sync_interval_minutes : 60,
    db_metadata_cron_timezone: typeof settings.db_metadata_cron_timezone === 'string' ? settings.db_metadata_cron_timezone : 'Asia/Taipei',
    ddl_ghost_enabled: typeof settings.ddl_ghost_enabled === 'boolean' ? settings.ddl_ghost_enabled : false,
    ddl_ptosc_enabled: typeof settings.ddl_ptosc_enabled === 'boolean' ? settings.ddl_ptosc_enabled : false,
    ddl_native_lock_wait_timeout_seconds:
      typeof settings.ddl_native_lock_wait_timeout_seconds === 'number' ? settings.ddl_native_lock_wait_timeout_seconds : 1,
    ddl_native_lock_wait_max_retries:
      typeof settings.ddl_native_lock_wait_max_retries === 'number' ? settings.ddl_native_lock_wait_max_retries : 3,
    ddl_native_precheck_long_trx_seconds:
      typeof settings.ddl_native_precheck_long_trx_seconds === 'number' ? settings.ddl_native_precheck_long_trx_seconds : 3,
    online_ddl_tools: {
      'gh-ost': settings.online_ddl_tools?.['gh-ost'] ?? { available: false },
      'pt-osc': settings.online_ddl_tools?.['pt-osc'] ?? { available: false },
    },
    data_archive_enabled: typeof settings.data_archive_enabled === 'boolean' ? settings.data_archive_enabled : false,
    data_archive_tool: settings.data_archive_tool ?? { available: false },
    change_plan_creation_enabled: typeof settings.change_plan_creation_enabled === 'boolean' ? settings.change_plan_creation_enabled : false,
  }
}

function normalizeWorkflowRule(rule: WorkflowRule): WorkflowRule {
  return {
    id: typeof rule.id === 'number' ? rule.id : undefined,
    rule_name: typeof rule.rule_name === 'string' ? rule.rule_name : '',
    ticket_type: rule.ticket_type,
    db_connection_id: typeof rule.db_connection_id === 'number' ? rule.db_connection_id : null,
    export_sensitivity: rule.export_sensitivity === 'normal' || rule.export_sensitivity === 'sensitive' ? rule.export_sensitivity : null,
    approval_enabled: typeof rule.approval_enabled === 'boolean' ? rule.approval_enabled : true,
    execution_mode: rule.execution_mode === 'auto_after_approval' ? 'auto_after_approval' : 'manual',
    approval_auth_groups: Array.isArray(rule.approval_auth_groups) ? rule.approval_auth_groups : [],
    executor_auth_groups: Array.isArray(rule.executor_auth_groups) ? rule.executor_auth_groups : [],
    priority: typeof rule.priority === 'number' ? rule.priority : 100,
    enabled: typeof rule.enabled === 'boolean' ? rule.enabled : true,
  }
}

export function getSettings() {
  return apiClient.get<PlatformSettings>('/settings').then(normalizeSettings)
}

export function patchSettings(payload: PlatformSettings) {
  return apiClient.patch<PlatformSettings>('/settings', payload).then(normalizeSettings)
}

export function previewWorkflowRules(workflowRules: WorkflowRule[]) {
  return apiClient.post<{ previews: WorkflowRulePreview[] }>('/settings/workflow-rules/effective-preview', {
    workflow_rules: workflowRules,
  }).then((response) => ({
    previews: Array.isArray(response.previews) ? response.previews : [],
  }))
}

type SettingsDBConnectionsResponse = {
  connections: Array<Pick<DBConnection, 'id' | 'name' | 'db_type' | 'host' | 'port'>>
}

export function listSettingsDBConnections() {
  return apiClient.get<SettingsDBConnectionsResponse>('/settings/db-connections').then((response) => ({
    ...response,
    connections: Array.isArray(response.connections) ? response.connections : [],
  }))
}

export function listSettingsUsers() {
	return apiClient.get<{ users: Array<{ id: number; username: string }> }>('/settings/users').then((response) => ({
		users: Array.isArray(response.users) ? response.users : [],
	}))
}
