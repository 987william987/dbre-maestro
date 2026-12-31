package model

import (
	"sort"
	"strings"
)

const (
	MySQLRollbackEngineMy2SQL      = "my2sql"
	MySQLRollbackEnginePriorBackup = "prior_backup"
	MySQLRollbackEngineHybrid      = "hybrid"
)

func NormalizeMySQLRollbackEngine(value string) string {
	switch strings.TrimSpace(value) {
	case MySQLRollbackEngineMy2SQL:
		return MySQLRollbackEngineMy2SQL
	case MySQLRollbackEnginePriorBackup:
		return MySQLRollbackEnginePriorBackup
	case MySQLRollbackEngineHybrid:
		return MySQLRollbackEngineHybrid
	default:
		return MySQLRollbackEngineHybrid
	}
}

// Range partition inspection flags tables whose last bound is closer than AlertDays and suggests
// SuggestCount new partitions in the fix SQL.
const (
	DefaultDBMetadataPartitionAlertDays    = 30
	MaxDBMetadataPartitionAlertDays        = 3650
	DefaultDBMetadataPartitionSuggestCount = 3
	MaxDBMetadataPartitionSuggestCount     = 24
	// Snowflake IDs used as RANGE partition keys embed (unix_ms - epoch) << shift; the defaults match
	// a common Snowflake ID generator (TWEPOCH 1600000000000, TIMESTAMP_LEFT_SHIFT 22).
	DefaultDBMetadataSnowflakeEpochMs = 1600000000000
	DefaultDBMetadataSnowflakeShift   = 22
	MaxDBMetadataSnowflakeShift       = 62
)

// Native MySQL DDL sets a short session lock_wait_timeout so a pending exclusive MDL request
// cannot queue every later query on a hot table; executors may manually retry the timeout.
const (
	DefaultDDLNativeLockWaitTimeoutSeconds = 1
	MaxDDLNativeLockWaitTimeoutSeconds     = 60
	DefaultDDLNativeLockWaitMaxRetries     = 3
	MaxDDLNativeLockWaitMaxRetries         = 10
	// Before native DDL runs, transactions open longer than this are reported to the executor.
	DefaultDDLNativePrecheckLongTrxSeconds = 3
	MaxDDLNativePrecheckLongTrxSeconds     = 3600
)

type PlatformSettings struct {
	AppEnv string `json:"app_env,omitempty"`
	// Deprecated: reviewer routing is now controlled by ApprovalPolicies.
	SensitiveExportReviewerUserIDs []uint64 `json:"sensitive_export_reviewer_user_ids"`
	// Deprecated: reviewer routing is now controlled by ApprovalPolicies.
	SensitiveQueryAccessReviewerUserIDs []uint64         `json:"sensitive_query_access_reviewer_user_ids"`
	RequireNonSensitiveExportReview     bool             `json:"require_non_sensitive_export_review"`
	ApprovalPolicies                    []ApprovalPolicy `json:"approval_policies"`
	WorkflowRules                       []WorkflowRule   `json:"workflow_rules"`
	WorkflowMultiStepBypassUserIDs      []uint64         `json:"workflow_multi_step_bypass_user_ids"`
	WorkflowMultiStepBypassAuthGroups   []AuthGroup      `json:"workflow_multi_step_bypass_auth_groups"`
	WorkflowSelfReviewBypassUserIDs     []uint64         `json:"workflow_self_review_bypass_user_ids"`
	WorkflowSelfReviewBypassAuthGroups  []AuthGroup      `json:"workflow_self_review_bypass_auth_groups"`
	WorkflowSelfExecuteBypassUserIDs    []uint64         `json:"workflow_self_execute_bypass_user_ids"`
	WorkflowSelfExecuteBypassAuthGroups []AuthGroup      `json:"workflow_self_execute_bypass_auth_groups"`
	LarkAppID                           string           `json:"lark_app_id"`
	LarkAppSecret                       string           `json:"lark_app_secret,omitempty"`
	LarkAppSecretConfigured             bool             `json:"lark_app_secret_configured"`
	LarkInteractiveCardsEnabled         bool             `json:"lark_interactive_cards_enabled"`
	LarkCardCallbackMode                string           `json:"lark_card_callback_mode"`
	LarkCardVerificationToken           string           `json:"lark_card_verification_token,omitempty"`
	LarkCardVerificationTokenConfigured bool             `json:"lark_card_verification_token_configured"`
	LarkOAuthEnabled                    bool             `json:"lark_oauth_enabled"`
	LarkOAuthSite                       string           `json:"lark_oauth_site"`
	LarkOAuthRedirectURL                string           `json:"lark_oauth_redirect_url"`
	SSOOIDCEnabled                      bool             `json:"sso_oidc_enabled"`
	SSOOIDCDisplayName                  string           `json:"sso_oidc_display_name"`
	SSOOIDCIssuerURL                    string           `json:"sso_oidc_issuer_url"`
	SSOOIDCClientID                     string           `json:"sso_oidc_client_id"`
	SSOOIDCClientSecret                 string           `json:"sso_oidc_client_secret,omitempty"`
	SSOOIDCClientSecretConfigured       bool             `json:"sso_oidc_client_secret_configured"`
	SSOOIDCRedirectURL                  string           `json:"sso_oidc_redirect_url"`
	SSOOIDCScopes                       []string         `json:"sso_oidc_scopes"`
	SSOOIDCTrustMFA                     bool             `json:"sso_oidc_trust_mfa"`
	// Cloudflare Access login, next to the OIDC SSO above. It signs in to existing users by email only and
	// never trusts the provider's MFA, so it has no scopes or trust-MFA setting.
	SSOCloudflareEnabled                bool   `json:"sso_cloudflare_enabled"`
	SSOCloudflareDisplayName            string `json:"sso_cloudflare_display_name"`
	SSOCloudflareIssuerURL              string `json:"sso_cloudflare_issuer_url"`
	SSOCloudflareClientID               string `json:"sso_cloudflare_client_id"`
	SSOCloudflareClientSecret           string `json:"sso_cloudflare_client_secret,omitempty"`
	SSOCloudflareClientSecretConfigured bool   `json:"sso_cloudflare_client_secret_configured"`
	SSOCloudflareRedirectURL            string `json:"sso_cloudflare_redirect_url"`
	// EnvLockedFields lists the settings an environment variable sets (by their JSON name). Those take
	// precedence over the page, are shown with the environment's value and cannot be changed here. Response
	// only, never stored.
	EnvLockedFields                      []string `json:"env_locked_fields,omitempty"`
	SQLEditorAppTimeoutSeconds           int      `json:"sql_editor_app_timeout_seconds"`
	SQLEditorAdminAppTimeoutSeconds      int      `json:"sql_editor_admin_app_timeout_seconds"`
	SQLEditorMySQLMaxExecutionTimeMs     int      `json:"sql_editor_mysql_max_execution_time_ms"`
	SQLEditorPostgresStatementTimeoutMs  int      `json:"sql_editor_postgres_statement_timeout_ms"`
	SQLEditorMaxConcurrentQueriesPerUser int      `json:"sql_editor_max_concurrent_queries_per_user"`
	SQLEditorQueriesPerMinutePerUser     int      `json:"sql_editor_queries_per_minute_per_user"`
	// The same two limits for agent accounts. An agent's limit is shared by everyone asking through it.
	SQLEditorMaxConcurrentQueriesPerAgent int `json:"sql_editor_max_concurrent_queries_per_agent"`
	// How long unmasked sensitive data an agent passed on in a private chat may stay there before the agent
	// has to recall its message.
	AgentUnmaskedRetentionMinutes         int      `json:"agent_unmasked_retention_minutes"`
	SQLEditorQueriesPerMinutePerAgent     int      `json:"sql_editor_queries_per_minute_per_agent"`
	SQLExportAppTimeoutSeconds            int      `json:"sql_export_app_timeout_seconds"`
	SQLExportMySQLMaxExecutionTimeMs      int      `json:"sql_export_mysql_max_execution_time_ms"`
	SQLExportPostgresStatementTimeoutMs   int      `json:"sql_export_postgres_statement_timeout_ms"`
	MySQLRollbackEnabled                  bool     `json:"mysql_rollback_enabled"`
	MySQLRollbackEngine                   string   `json:"mysql_rollback_engine"`
	MySQLRollbackMy2SQLPath               string   `json:"mysql_rollback_my2sql_path"`
	MySQLRollbackGenerationTimeoutSeconds int      `json:"mysql_rollback_generation_timeout_seconds"`
	MySQLRollbackMaxSQLBytes              int      `json:"mysql_rollback_max_sql_bytes"`
	DBMetadataInventoryEnabled            bool     `json:"db_metadata_inventory_enabled"`
	DBMetadataInventoryRegions            []string `json:"db_metadata_inventory_regions"`
	DBMetadataInventoryEngines            []string `json:"db_metadata_inventory_engines"`
	DBMetadataInventoryCron               string   `json:"db_metadata_inventory_cron"`
	DBMetadataInventorySyncIntervalMins   int      `json:"db_metadata_inventory_sync_interval_minutes"`
	DBMetadataObjectEnabled               bool     `json:"db_metadata_object_enabled"`
	DBMetadataObjectEnabledConnectionIDs  []uint64 `json:"db_metadata_object_enabled_connection_ids"`
	DBMetadataObjectCron                  string   `json:"db_metadata_object_cron"`
	DBMetadataObjectSyncIntervalMins      int      `json:"db_metadata_object_sync_interval_minutes"`
	DBMetadataPartitionAlertDays          int      `json:"db_metadata_partition_alert_days"`
	DBMetadataPartitionSuggestCount       int      `json:"db_metadata_partition_suggest_count"`
	DBMetadataSnowflakeEpochMs            int      `json:"db_metadata_snowflake_epoch_ms"`
	DBMetadataSnowflakeShift              int      `json:"db_metadata_snowflake_shift"`
	DBMetadataAccountEnabled              bool     `json:"db_metadata_account_enabled"`
	DBMetadataAccountEnabledConnectionIDs []uint64 `json:"db_metadata_account_enabled_connection_ids"`
	DBMetadataAccountCron                 string   `json:"db_metadata_account_cron"`
	DBMetadataAccountSyncIntervalMins     int      `json:"db_metadata_account_sync_interval_minutes"`
	DBMetadataCronTimezone                string   `json:"db_metadata_cron_timezone"`
	DDLGhostEnabled                       bool     `json:"ddl_ghost_enabled"`
	DDLPTOSCEnabled                       bool     `json:"ddl_ptosc_enabled"`
	DDLNativeLockWaitTimeoutSeconds       int      `json:"ddl_native_lock_wait_timeout_seconds"`
	DDLNativeLockWaitMaxRetries           int      `json:"ddl_native_lock_wait_max_retries"`
	DDLNativePrecheckLongTrxSeconds       int      `json:"ddl_native_precheck_long_trx_seconds"`
	DataArchiveEnabled                    bool     `json:"data_archive_enabled"`
	ChangePlanCreationEnabled             bool     `json:"change_plan_creation_enabled"`
}

type ApprovalWorkflowType string

const (
	ApprovalWorkflowDDL                  ApprovalWorkflowType = "ddl"
	ApprovalWorkflowDML                  ApprovalWorkflowType = "dml"
	ApprovalWorkflowRedisCommand         ApprovalWorkflowType = "redis_command"
	ApprovalWorkflowQueryAccess          ApprovalWorkflowType = "query_access"
	ApprovalWorkflowSQLExportNormal      ApprovalWorkflowType = "sql_export_normal"
	ApprovalWorkflowSQLExportSensitive   ApprovalWorkflowType = "sql_export_sensitive"
	ApprovalWorkflowSensitiveQueryAccess ApprovalWorkflowType = "sensitive_query_access"
)

type ApprovalPolicy struct {
	WorkflowType       ApprovalWorkflowType `db:"workflow_type" json:"workflow_type"`
	ReviewerUserIDs    []uint64             `json:"reviewer_user_ids"`
	ReviewerAuthGroups []AuthGroup          `json:"reviewer_auth_groups"`
	Enabled            bool                 `db:"enabled" json:"enabled"`
}

type WorkflowRule struct {
	ID                 uint64      `db:"id" json:"id"`
	RuleName           string      `db:"rule_name" json:"rule_name"`
	TicketType         TicketType  `db:"ticket_type" json:"ticket_type"`
	DBConnectionID     *uint64     `db:"db_connection_id" json:"db_connection_id,omitempty"`
	ExportSensitivity  *string     `db:"export_sensitivity" json:"export_sensitivity,omitempty"`
	ApprovalEnabled    bool        `db:"approval_enabled" json:"approval_enabled"`
	ExecutionMode      string      `db:"execution_mode" json:"execution_mode"`
	ApprovalAuthGroups []AuthGroup `json:"approval_auth_groups"`
	ExecutorAuthGroups []AuthGroup `json:"executor_auth_groups"`
	Priority           int         `db:"priority" json:"priority"`
	Enabled            bool        `db:"enabled" json:"enabled"`
}

type WorkflowExcludedUser struct {
	UserID   uint64 `json:"user_id"`
	Reason   string `json:"reason"`
	Username string `json:"username,omitempty"`
}

type WorkflowResolution struct {
	RuleID                *uint64                `json:"rule_id,omitempty"`
	RuleName              string                 `json:"rule_name"`
	TicketType            TicketType             `json:"ticket_type"`
	DBConnectionID        *uint64                `json:"db_connection_id,omitempty"`
	ExportSensitivity     *string                `json:"export_sensitivity,omitempty"`
	ApprovalEnabled       bool                   `json:"approval_enabled"`
	ExecutionMode         string                 `json:"execution_mode"`
	ApprovalUserIDs       []uint64               `json:"approval_user_ids"`
	ExecutorUserIDs       []uint64               `json:"executor_user_ids"`
	AdminUserIDs          []uint64               `json:"admin_user_ids,omitempty"`
	MissingApprovalGroups []AuthGroup            `json:"missing_approval_groups"`
	MissingExecutorGroups []AuthGroup            `json:"missing_executor_groups"`
	ExcludedApprovalUsers []WorkflowExcludedUser `json:"excluded_approval_users"`
	ExcludedExecutorUsers []WorkflowExcludedUser `json:"excluded_executor_users"`
	ErrorCode             string                 `json:"error_code"`
	ErrorMessage          string                 `json:"error_message"`
}

type WorkflowRulePreview struct {
	Rule               WorkflowRule       `json:"rule"`
	Resolution         WorkflowResolution `json:"resolution"`
	ApprovalUsers      []WorkflowRuleUser `json:"approval_users"`
	ExecutorUsers      []WorkflowRuleUser `json:"executor_users"`
	AdminUsers         []WorkflowRuleUser `json:"admin_users"`
	Effective          bool               `json:"effective"`
	ShadowedByRuleID   *uint64            `json:"shadowed_by_rule_id,omitempty"`
	ShadowedByRuleName string             `json:"shadowed_by_rule_name,omitempty"`
	ConflictRuleIDs    []uint64           `json:"conflict_rule_ids"`
	ConflictRuleNames  []string           `json:"conflict_rule_names"`
}

type WorkflowRuleUser struct {
	ID       uint64 `json:"id"`
	Username string `json:"username"`
}

// SettingsEnvOverrides holds the settings that environment variables (or the Secrets Manager payload) set,
// keyed by setting name. Each one wins over the value saved on the settings page, field by field.
type SettingsEnvOverrides struct {
	Bools   map[string]bool
	Strings map[string]string
	Lists   map[string][]string
	Secrets map[string]string
}

// Has reports whether the environment sets the named setting.
func (o SettingsEnvOverrides) Has(key string) bool {
	if _, ok := o.Bools[key]; ok {
		return true
	}
	if _, ok := o.Strings[key]; ok {
		return true
	}
	if _, ok := o.Lists[key]; ok {
		return true
	}
	_, ok := o.Secrets[key]
	return ok
}

// Keys lists the overridden settings, sorted.
func (o SettingsEnvOverrides) Keys() []string {
	keys := []string{}
	for key := range o.Bools {
		keys = append(keys, key)
	}
	for key := range o.Strings {
		keys = append(keys, key)
	}
	for key := range o.Lists {
		keys = append(keys, key)
	}
	for key := range o.Secrets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
