package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/dbre-maestro/maestro/internal/crypto"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/timeutil"
	"github.com/jmoiron/sqlx"
)

const (
	settingSensitiveExportReviewers        = "sensitive_export_reviewer_user_ids"
	settingSensitiveQueryAccessReviewers   = "sensitive_query_access_reviewer_user_ids"
	settingRequireNonSensitiveExportRev    = "require_non_sensitive_export_review"
	settingWorkflowMultiStepBypassUsers    = "workflow_multi_step_bypass_user_ids"
	settingWorkflowMultiStepBypassGroups   = "workflow_multi_step_bypass_auth_groups"
	settingWorkflowSelfReviewBypassUsers   = "workflow_self_review_bypass_user_ids"
	settingWorkflowSelfReviewBypassGroups  = "workflow_self_review_bypass_auth_groups"
	settingWorkflowSelfExecuteBypassUsers  = "workflow_self_execute_bypass_user_ids"
	settingWorkflowSelfExecuteBypassGroups = "workflow_self_execute_bypass_auth_groups"
	settingLarkAppID                       = "lark_app_id"
	settingLarkAppSecret                   = "lark_app_secret"
	settingLarkInteractiveCardsEnabled     = "lark_interactive_cards_enabled"
	settingLarkCardCallbackMode            = "lark_card_callback_mode"
	settingLarkCardVerificationToken       = "lark_card_verification_token"
	settingLarkOAuthEnabled                = "lark_oauth_enabled"
	settingLarkOAuthSite                   = "lark_oauth_site"
	settingLarkOAuthRedirectURL            = "lark_oauth_redirect_url"
	settingSSOOIDCEnabled                  = "sso_oidc_enabled"
	settingSSOOIDCDisplayName              = "sso_oidc_display_name"
	settingSSOOIDCIssuerURL                = "sso_oidc_issuer_url"
	settingSSOOIDCClientID                 = "sso_oidc_client_id"
	settingSSOOIDCClientSecret             = "sso_oidc_client_secret"
	settingSSOOIDCRedirectURL              = "sso_oidc_redirect_url"
	settingSSOOIDCScopes                   = "sso_oidc_scopes"
	settingSSOOIDCTrustMFA                 = "sso_oidc_trust_mfa"
	settingSSOCloudflareEnabled            = "sso_cloudflare_enabled"
	settingSSOCloudflareDisplayName        = "sso_cloudflare_display_name"
	settingSSOCloudflareIssuerURL          = "sso_cloudflare_issuer_url"
	settingSSOCloudflareClientID           = "sso_cloudflare_client_id"
	settingSSOCloudflareClientSecret       = "sso_cloudflare_client_secret"
	settingSSOCloudflareRedirectURL        = "sso_cloudflare_redirect_url"
	settingSQLEditorAppTimeoutSeconds      = "sql_editor_app_timeout_seconds"
	settingSQLEditorAdminAppTimeoutSeconds = "sql_editor_admin_app_timeout_seconds"
	settingSQLEditorMySQLMaxExecTimeMs     = "sql_editor_mysql_max_execution_time_ms"
	settingSQLEditorPGStatementTimeoutMs   = "sql_editor_postgres_statement_timeout_ms"
	settingSQLEditorMaxConcurrentPerUser   = "sql_editor_max_concurrent_queries_per_user"
	settingSQLEditorQueriesPerMinute       = "sql_editor_queries_per_minute_per_user"
	settingSQLEditorMaxConcurrentPerAgent  = "sql_editor_max_concurrent_queries_per_agent"
	settingSQLEditorQueriesPerMinuteAgent  = "sql_editor_queries_per_minute_per_agent"
	settingAgentUnmaskedRetentionMinutes   = "agent_unmasked_retention_minutes"
	settingSQLExportAppTimeoutSeconds      = "sql_export_app_timeout_seconds"
	settingSQLExportMySQLMaxExecTimeMs     = "sql_export_mysql_max_execution_time_ms"
	settingSQLExportPGStatementTimeoutMs   = "sql_export_postgres_statement_timeout_ms"
	settingMySQLRollbackEnabled            = "mysql_rollback_enabled"
	settingMySQLRollbackEngine             = "mysql_rollback_engine"
	settingMySQLRollbackMy2SQLPath         = "mysql_rollback_my2sql_path"
	settingMySQLRollbackTimeoutSeconds     = "mysql_rollback_generation_timeout_seconds"
	settingMySQLRollbackMaxSQLBytes        = "mysql_rollback_max_sql_bytes"
	settingDBMetadataInventoryEnabled      = "db_metadata_inventory_enabled"
	settingDBMetadataInventoryRegions      = "db_metadata_inventory_regions"
	settingDBMetadataInventoryEngines      = "db_metadata_inventory_engines"
	settingDBMetadataInventoryCron         = "db_metadata_inventory_cron"
	settingDBMetadataInventorySyncMins     = "db_metadata_inventory_sync_interval_minutes"
	settingDBMetadataObjectEnabled         = "db_metadata_object_enabled"
	settingDBMetadataObjectConnectionIDs   = "db_metadata_object_enabled_connection_ids"
	settingDBMetadataObjectCron            = "db_metadata_object_cron"
	settingDBMetadataObjectSyncMins        = "db_metadata_object_sync_interval_minutes"
	settingDBMetadataPartitionAlertDays    = "db_metadata_partition_alert_days"
	settingDBMetadataPartitionSuggestCount = "db_metadata_partition_suggest_count"
	settingDBMetadataSnowflakeEpochMs      = "db_metadata_snowflake_epoch_ms"
	settingDBMetadataSnowflakeShift        = "db_metadata_snowflake_shift"
	settingDBMetadataAccountEnabled        = "db_metadata_account_enabled"
	settingDBMetadataAccountConnectionIDs  = "db_metadata_account_enabled_connection_ids"
	settingDBMetadataAccountCron           = "db_metadata_account_cron"
	settingDBMetadataAccountSyncMins       = "db_metadata_account_sync_interval_minutes"
	settingDBMetadataCronTimezone          = "db_metadata_cron_timezone"
	settingDDLGhostEnabled                 = "ddl_ghost_enabled"
	settingDDLPTOSCEnabled                 = "ddl_ptosc_enabled"
	settingDDLNativeLockWaitTimeoutSeconds = "ddl_native_lock_wait_timeout_seconds"
	settingDDLNativeLockWaitMaxRetries     = "ddl_native_lock_wait_max_retries"
	settingDDLNativePrecheckLongTrxSeconds = "ddl_native_precheck_long_trx_seconds"
	settingDataArchiveEnabled              = "data_archive_enabled"
	settingChangePlanCreationEnabled       = "change_plan_creation_enabled"
)

type SettingsRepo struct {
	// env holds the settings the environment sets; they win over the stored values, field by field.
	env    model.SettingsEnvOverrides
	db     *sqlx.DB
	encKey []byte
}

func (r *SettingsRepo) GetWorkflowMultiStepBypass(ctx context.Context) ([]uint64, []model.AuthGroup, error) {
	return r.getWorkflowBypass(ctx, settingWorkflowMultiStepBypassUsers, settingWorkflowMultiStepBypassGroups)
}

func (r *SettingsRepo) GetWorkflowSelfReviewBypass(ctx context.Context) ([]uint64, []model.AuthGroup, error) {
	return r.getWorkflowBypass(ctx, settingWorkflowSelfReviewBypassUsers, settingWorkflowSelfReviewBypassGroups)
}

func (r *SettingsRepo) GetWorkflowSelfExecuteBypass(ctx context.Context) ([]uint64, []model.AuthGroup, error) {
	return r.getWorkflowBypass(ctx, settingWorkflowSelfExecuteBypassUsers, settingWorkflowSelfExecuteBypassGroups)
}

func (r *SettingsRepo) getWorkflowBypass(ctx context.Context, userKey, groupKey string) ([]uint64, []model.AuthGroup, error) {
	userIDs, err := r.getUint64List(ctx, userKey)
	if err != nil {
		return nil, nil, err
	}
	groups, err := r.getStringList(ctx, groupKey)
	if err != nil {
		return nil, nil, err
	}
	return userIDs, stringListToAuthGroups(groups), nil
}

type settingsSnapshotKey struct{}

// withSettingsSnapshot loads all settings rows once; readSetting serves reads from it for this context.
func (r *SettingsRepo) withSettingsSnapshot(ctx context.Context) (context.Context, error) {
	rows := []struct {
		Key   string `db:"key_name"`
		Value string `db:"value"`
	}{}
	if err := r.db.SelectContext(ctx, &rows, `SELECT key_name, value FROM platform_settings`); err != nil {
		return ctx, fmt.Errorf("load settings: %w", err)
	}
	snapshot := make(map[string]string, len(rows))
	for _, row := range rows {
		snapshot[row.Key] = row.Value
	}
	return context.WithValue(ctx, settingsSnapshotKey{}, snapshot), nil
}

// readSetting reads one setting's raw value, from the snapshot when the context carries one; a missing key
// returns sql.ErrNoRows either way.
func (r *SettingsRepo) readSetting(ctx context.Context, raw *string, key string) error {
	if snapshot, ok := ctx.Value(settingsSnapshotKey{}).(map[string]string); ok {
		value, found := snapshot[key]
		if !found {
			return sql.ErrNoRows
		}
		*raw = value
		return nil
	}
	return r.db.GetContext(ctx, raw, `SELECT value FROM platform_settings WHERE key_name = ?`, key)
}

// SetEnvOverrides makes the given environment values win over the stored ones from now on.
func (r *SettingsRepo) SetEnvOverrides(overrides model.SettingsEnvOverrides) {
	r.env = overrides
}

func NewSettingsRepo(db *sqlx.DB, encKey []byte) *SettingsRepo {
	return &SettingsRepo{db: db, encKey: encKey}
}

func (r *SettingsRepo) Get(ctx context.Context) (*model.PlatformSettings, error) {
	// Load every setting in one query; reading each key separately cost ~70 round trips per call.
	ctx, err := r.withSettingsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	settings := &model.PlatformSettings{
		SQLEditorAppTimeoutSeconds:            30,
		SQLEditorAdminAppTimeoutSeconds:       300,
		RequireNonSensitiveExportReview:       true,
		SQLEditorMySQLMaxExecutionTimeMs:      25000,
		SQLEditorPostgresStatementTimeoutMs:   25000,
		SQLEditorMaxConcurrentQueriesPerUser:  2,
		SQLEditorQueriesPerMinutePerUser:      10,
		AgentUnmaskedRetentionMinutes:         5,
		SQLExportAppTimeoutSeconds:            30,
		SQLExportMySQLMaxExecutionTimeMs:      25000,
		SQLExportPostgresStatementTimeoutMs:   25000,
		MySQLRollbackMy2SQLPath:               "my2sql",
		MySQLRollbackEngine:                   model.MySQLRollbackEngineHybrid,
		MySQLRollbackGenerationTimeoutSeconds: 30,
		MySQLRollbackMaxSQLBytes:              5 * 1024 * 1024,
		DDLNativeLockWaitTimeoutSeconds:       model.DefaultDDLNativeLockWaitTimeoutSeconds,
		DDLNativeLockWaitMaxRetries:           model.DefaultDDLNativeLockWaitMaxRetries,
		DDLNativePrecheckLongTrxSeconds:       model.DefaultDDLNativePrecheckLongTrxSeconds,
		DBMetadataInventoryEnabled:            true,
		DBMetadataInventoryRegions:            []string{},
		DBMetadataInventoryEngines:            []string{"aurora-mysql", "aurora-postgresql", "redis"},
		DBMetadataInventoryCron:               "0 9 * * *",
		DBMetadataInventorySyncIntervalMins:   5,
		DBMetadataObjectEnabled:               true,
		DBMetadataObjectEnabledConnectionIDs:  []uint64{},
		DBMetadataObjectCron:                  "0 10 * * *",
		DBMetadataObjectSyncIntervalMins:      60,
		DBMetadataPartitionAlertDays:          model.DefaultDBMetadataPartitionAlertDays,
		DBMetadataPartitionSuggestCount:       model.DefaultDBMetadataPartitionSuggestCount,
		DBMetadataSnowflakeEpochMs:            model.DefaultDBMetadataSnowflakeEpochMs,
		DBMetadataSnowflakeShift:              model.DefaultDBMetadataSnowflakeShift,
		DBMetadataAccountEnabled:              false,
		DBMetadataAccountEnabledConnectionIDs: []uint64{},
		DBMetadataAccountCron:                 "0 11 * * *",
		DBMetadataAccountSyncIntervalMins:     60,
		DBMetadataCronTimezone:                "Asia/Taipei",
		LarkOAuthSite:                         "lark",
		LarkCardCallbackMode:                  "http",
		SSOOIDCDisplayName:                    "Authentik",
		SSOOIDCScopes:                         []string{"openid", "profile", "email", "dbre"},
		SSOCloudflareDisplayName:              "Cloudflare",
	}
	exportReviewerIDs, err := r.getUint64List(ctx, settingSensitiveExportReviewers)
	if err != nil {
		return nil, err
	}
	sensitiveReviewerIDs, err := r.getUint64List(ctx, settingSensitiveQueryAccessReviewers)
	if err != nil {
		return nil, err
	}
	settings.SensitiveExportReviewerUserIDs = exportReviewerIDs
	settings.SensitiveQueryAccessReviewerUserIDs = sensitiveReviewerIDs
	settings.WorkflowMultiStepBypassUserIDs, err = r.getUint64List(ctx, settingWorkflowMultiStepBypassUsers)
	if err != nil {
		return nil, err
	}
	multiStepGroups, err := r.getStringList(ctx, settingWorkflowMultiStepBypassGroups)
	if err != nil {
		return nil, err
	}
	settings.WorkflowMultiStepBypassAuthGroups = stringListToAuthGroups(multiStepGroups)
	settings.WorkflowSelfReviewBypassUserIDs, err = r.getUint64List(ctx, settingWorkflowSelfReviewBypassUsers)
	if err != nil {
		return nil, err
	}
	selfReviewGroups, err := r.getStringList(ctx, settingWorkflowSelfReviewBypassGroups)
	if err != nil {
		return nil, err
	}
	settings.WorkflowSelfReviewBypassAuthGroups = stringListToAuthGroups(selfReviewGroups)
	settings.WorkflowSelfExecuteBypassUserIDs, err = r.getUint64List(ctx, settingWorkflowSelfExecuteBypassUsers)
	if err != nil {
		return nil, err
	}
	selfExecuteGroups, err := r.getStringList(ctx, settingWorkflowSelfExecuteBypassGroups)
	if err != nil {
		return nil, err
	}
	settings.WorkflowSelfExecuteBypassAuthGroups = stringListToAuthGroups(selfExecuteGroups)
	settings.ApprovalPolicies = []model.ApprovalPolicy{}
	workflowRules, err := r.ListWorkflowRules(ctx)
	if err != nil {
		return nil, err
	}
	settings.WorkflowRules = workflowRules
	requireNonSensitiveExportReview, err := r.getBool(ctx, settingRequireNonSensitiveExportRev)
	if err != nil {
		return nil, err
	}
	if requireNonSensitiveExportReview != nil {
		settings.RequireNonSensitiveExportReview = *requireNonSensitiveExportReview
	}
	larkAppID, err := r.getString(ctx, settingLarkAppID)
	if err != nil {
		return nil, err
	}
	if larkAppID != nil {
		settings.LarkAppID = *larkAppID
	}
	larkAppSecretConfigured, err := r.hasValue(ctx, settingLarkAppSecret)
	if err != nil {
		return nil, err
	}
	settings.LarkAppSecretConfigured = larkAppSecretConfigured
	larkInteractiveCardsEnabled, err := r.getBool(ctx, settingLarkInteractiveCardsEnabled)
	if err != nil {
		return nil, err
	}
	if larkInteractiveCardsEnabled != nil {
		settings.LarkInteractiveCardsEnabled = *larkInteractiveCardsEnabled
	}
	larkCardCallbackMode, err := r.getString(ctx, settingLarkCardCallbackMode)
	if err != nil {
		return nil, err
	}
	if larkCardCallbackMode != nil {
		settings.LarkCardCallbackMode = normalizeLarkCardCallbackMode(*larkCardCallbackMode)
	}
	larkCardVerificationTokenConfigured, err := r.hasValue(ctx, settingLarkCardVerificationToken)
	if err != nil {
		return nil, err
	}
	settings.LarkCardVerificationTokenConfigured = larkCardVerificationTokenConfigured
	larkOAuthEnabled, err := r.getBool(ctx, settingLarkOAuthEnabled)
	if err != nil {
		return nil, err
	}
	if larkOAuthEnabled != nil {
		settings.LarkOAuthEnabled = *larkOAuthEnabled
	}
	larkOAuthSite, err := r.getString(ctx, settingLarkOAuthSite)
	if err != nil {
		return nil, err
	}
	if larkOAuthSite != nil && *larkOAuthSite != "" {
		settings.LarkOAuthSite = normalizeLarkOAuthSite(*larkOAuthSite)
	}
	larkOAuthRedirectURL, err := r.getString(ctx, settingLarkOAuthRedirectURL)
	if err != nil {
		return nil, err
	}
	if larkOAuthRedirectURL != nil {
		settings.LarkOAuthRedirectURL = strings.TrimSpace(*larkOAuthRedirectURL)
	}
	ssoOIDCEnabled, err := r.getBool(ctx, settingSSOOIDCEnabled)
	if err != nil {
		return nil, err
	}
	if ssoOIDCEnabled != nil {
		settings.SSOOIDCEnabled = *ssoOIDCEnabled
	}
	ssoOIDCDisplayName, err := r.getString(ctx, settingSSOOIDCDisplayName)
	if err != nil {
		return nil, err
	}
	if ssoOIDCDisplayName != nil && strings.TrimSpace(*ssoOIDCDisplayName) != "" {
		settings.SSOOIDCDisplayName = strings.TrimSpace(*ssoOIDCDisplayName)
	}
	if settings.SSOOIDCDisplayName == "" {
		settings.SSOOIDCDisplayName = "Authentik"
	}
	ssoOIDCIssuerURL, err := r.getString(ctx, settingSSOOIDCIssuerURL)
	if err != nil {
		return nil, err
	}
	if ssoOIDCIssuerURL != nil {
		settings.SSOOIDCIssuerURL = strings.TrimRight(strings.TrimSpace(*ssoOIDCIssuerURL), "/")
	}
	ssoOIDCClientID, err := r.getString(ctx, settingSSOOIDCClientID)
	if err != nil {
		return nil, err
	}
	if ssoOIDCClientID != nil {
		settings.SSOOIDCClientID = strings.TrimSpace(*ssoOIDCClientID)
	}
	ssoOIDCSecretConfigured, err := r.hasValue(ctx, settingSSOOIDCClientSecret)
	if err != nil {
		return nil, err
	}
	settings.SSOOIDCClientSecretConfigured = ssoOIDCSecretConfigured
	ssoOIDCRedirectURL, err := r.getString(ctx, settingSSOOIDCRedirectURL)
	if err != nil {
		return nil, err
	}
	if ssoOIDCRedirectURL != nil {
		settings.SSOOIDCRedirectURL = strings.TrimSpace(*ssoOIDCRedirectURL)
	}
	ssoOIDCScopes, err := r.getStringList(ctx, settingSSOOIDCScopes)
	if err != nil {
		return nil, err
	}
	if len(ssoOIDCScopes) > 0 {
		settings.SSOOIDCScopes = ssoOIDCScopes
	}
	ssoOIDCTrustMFA, err := r.getBool(ctx, settingSSOOIDCTrustMFA)
	if err != nil {
		return nil, err
	}
	if ssoOIDCTrustMFA != nil {
		settings.SSOOIDCTrustMFA = *ssoOIDCTrustMFA
	}
	if err := r.loadCloudflareSSO(ctx, settings); err != nil {
		return nil, err
	}
	sqlEditorAppTimeoutSeconds, err := r.getInt(ctx, settingSQLEditorAppTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if sqlEditorAppTimeoutSeconds != nil {
		settings.SQLEditorAppTimeoutSeconds = *sqlEditorAppTimeoutSeconds
	}
	sqlEditorAdminAppTimeoutSeconds, err := r.getInt(ctx, settingSQLEditorAdminAppTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if sqlEditorAdminAppTimeoutSeconds != nil {
		settings.SQLEditorAdminAppTimeoutSeconds = *sqlEditorAdminAppTimeoutSeconds
	}
	sqlEditorMySQLMaxExecTimeMs, err := r.getInt(ctx, settingSQLEditorMySQLMaxExecTimeMs)
	if err != nil {
		return nil, err
	}
	if sqlEditorMySQLMaxExecTimeMs != nil {
		settings.SQLEditorMySQLMaxExecutionTimeMs = *sqlEditorMySQLMaxExecTimeMs
	}
	sqlEditorPGStatementTimeoutMs, err := r.getInt(ctx, settingSQLEditorPGStatementTimeoutMs)
	if err != nil {
		return nil, err
	}
	if sqlEditorPGStatementTimeoutMs != nil {
		settings.SQLEditorPostgresStatementTimeoutMs = *sqlEditorPGStatementTimeoutMs
	}
	sqlEditorMaxConcurrentPerUser, err := r.getInt(ctx, settingSQLEditorMaxConcurrentPerUser)
	if err != nil {
		return nil, err
	}
	if sqlEditorMaxConcurrentPerUser != nil {
		settings.SQLEditorMaxConcurrentQueriesPerUser = *sqlEditorMaxConcurrentPerUser
	}
	sqlEditorQueriesPerMinute, err := r.getInt(ctx, settingSQLEditorQueriesPerMinute)
	if err != nil {
		return nil, err
	}
	if sqlEditorQueriesPerMinute != nil {
		settings.SQLEditorQueriesPerMinutePerUser = *sqlEditorQueriesPerMinute
	}
	// Until an agent limit is saved it equals the per-user limit, which is what agent accounts were under
	// before they had limits of their own.
	settings.SQLEditorMaxConcurrentQueriesPerAgent = settings.SQLEditorMaxConcurrentQueriesPerUser
	settings.SQLEditorQueriesPerMinutePerAgent = settings.SQLEditorQueriesPerMinutePerUser
	sqlEditorMaxConcurrentPerAgent, err := r.getInt(ctx, settingSQLEditorMaxConcurrentPerAgent)
	if err != nil {
		return nil, err
	}
	if sqlEditorMaxConcurrentPerAgent != nil {
		settings.SQLEditorMaxConcurrentQueriesPerAgent = *sqlEditorMaxConcurrentPerAgent
	}
	sqlEditorQueriesPerMinuteAgent, err := r.getInt(ctx, settingSQLEditorQueriesPerMinuteAgent)
	if err != nil {
		return nil, err
	}
	if sqlEditorQueriesPerMinuteAgent != nil {
		settings.SQLEditorQueriesPerMinutePerAgent = *sqlEditorQueriesPerMinuteAgent
	}
	agentUnmaskedRetentionMinutes, err := r.getInt(ctx, settingAgentUnmaskedRetentionMinutes)
	if err != nil {
		return nil, err
	}
	if agentUnmaskedRetentionMinutes != nil {
		settings.AgentUnmaskedRetentionMinutes = *agentUnmaskedRetentionMinutes
	}
	sqlExportAppTimeoutSeconds, err := r.getInt(ctx, settingSQLExportAppTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if sqlExportAppTimeoutSeconds != nil {
		settings.SQLExportAppTimeoutSeconds = *sqlExportAppTimeoutSeconds
	}
	sqlExportMySQLMaxExecTimeMs, err := r.getInt(ctx, settingSQLExportMySQLMaxExecTimeMs)
	if err != nil {
		return nil, err
	}
	if sqlExportMySQLMaxExecTimeMs != nil {
		settings.SQLExportMySQLMaxExecutionTimeMs = *sqlExportMySQLMaxExecTimeMs
	}
	sqlExportPGStatementTimeoutMs, err := r.getInt(ctx, settingSQLExportPGStatementTimeoutMs)
	if err != nil {
		return nil, err
	}
	if sqlExportPGStatementTimeoutMs != nil {
		settings.SQLExportPostgresStatementTimeoutMs = *sqlExportPGStatementTimeoutMs
	}
	mysqlRollbackEnabled, err := r.getBool(ctx, settingMySQLRollbackEnabled)
	if err != nil {
		return nil, err
	}
	if mysqlRollbackEnabled != nil {
		settings.MySQLRollbackEnabled = *mysqlRollbackEnabled
	}
	mysqlRollbackEngine, err := r.getString(ctx, settingMySQLRollbackEngine)
	if err != nil {
		return nil, err
	}
	if mysqlRollbackEngine != nil {
		settings.MySQLRollbackEngine = model.NormalizeMySQLRollbackEngine(*mysqlRollbackEngine)
	}
	mysqlRollbackMy2SQLPath, err := r.getString(ctx, settingMySQLRollbackMy2SQLPath)
	if err != nil {
		return nil, err
	}
	if mysqlRollbackMy2SQLPath != nil && strings.TrimSpace(*mysqlRollbackMy2SQLPath) != "" {
		settings.MySQLRollbackMy2SQLPath = strings.TrimSpace(*mysqlRollbackMy2SQLPath)
	}
	mysqlRollbackTimeoutSeconds, err := r.getInt(ctx, settingMySQLRollbackTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if mysqlRollbackTimeoutSeconds != nil {
		settings.MySQLRollbackGenerationTimeoutSeconds = *mysqlRollbackTimeoutSeconds
	}
	mysqlRollbackMaxSQLBytes, err := r.getInt(ctx, settingMySQLRollbackMaxSQLBytes)
	if err != nil {
		return nil, err
	}
	if mysqlRollbackMaxSQLBytes != nil {
		settings.MySQLRollbackMaxSQLBytes = *mysqlRollbackMaxSQLBytes
	}

	inventoryEnabled, err := r.getBool(ctx, settingDBMetadataInventoryEnabled)
	if err != nil {
		return nil, err
	}
	if inventoryEnabled != nil {
		settings.DBMetadataInventoryEnabled = *inventoryEnabled
	}

	regions, err := r.getStringList(ctx, settingDBMetadataInventoryRegions)
	if err != nil {
		return nil, err
	}
	if regions != nil {
		settings.DBMetadataInventoryRegions = regions
	}

	engines, err := r.getStringList(ctx, settingDBMetadataInventoryEngines)
	if err != nil {
		return nil, err
	}
	if engines != nil {
		settings.DBMetadataInventoryEngines = engines
	}
	inventoryCron, err := r.getString(ctx, settingDBMetadataInventoryCron)
	if err != nil {
		return nil, err
	}
	if inventoryCron != nil && *inventoryCron != "" {
		settings.DBMetadataInventoryCron = *inventoryCron
	}

	inventorySyncMins, err := r.getInt(ctx, settingDBMetadataInventorySyncMins)
	if err != nil {
		return nil, err
	}
	if inventorySyncMins != nil {
		settings.DBMetadataInventorySyncIntervalMins = *inventorySyncMins
	}

	objectEnabled, err := r.getBool(ctx, settingDBMetadataObjectEnabled)
	if err != nil {
		return nil, err
	}
	if objectEnabled != nil {
		settings.DBMetadataObjectEnabled = *objectEnabled
	}

	objectConnectionIDs, err := r.getUint64List(ctx, settingDBMetadataObjectConnectionIDs)
	if err != nil {
		return nil, err
	}
	settings.DBMetadataObjectEnabledConnectionIDs = objectConnectionIDs
	objectCron, err := r.getString(ctx, settingDBMetadataObjectCron)
	if err != nil {
		return nil, err
	}
	if objectCron != nil && *objectCron != "" {
		settings.DBMetadataObjectCron = *objectCron
	}

	objectSyncMins, err := r.getInt(ctx, settingDBMetadataObjectSyncMins)
	if err != nil {
		return nil, err
	}
	if objectSyncMins != nil {
		settings.DBMetadataObjectSyncIntervalMins = *objectSyncMins
	}
	partitionAlertDays, err := r.getInt(ctx, settingDBMetadataPartitionAlertDays)
	if err != nil {
		return nil, err
	}
	if partitionAlertDays != nil {
		settings.DBMetadataPartitionAlertDays = *partitionAlertDays
	}
	partitionSuggestCount, err := r.getInt(ctx, settingDBMetadataPartitionSuggestCount)
	if err != nil {
		return nil, err
	}
	if partitionSuggestCount != nil {
		settings.DBMetadataPartitionSuggestCount = *partitionSuggestCount
	}
	snowflakeEpochMs, err := r.getInt(ctx, settingDBMetadataSnowflakeEpochMs)
	if err != nil {
		return nil, err
	}
	if snowflakeEpochMs != nil {
		settings.DBMetadataSnowflakeEpochMs = *snowflakeEpochMs
	}
	snowflakeShift, err := r.getInt(ctx, settingDBMetadataSnowflakeShift)
	if err != nil {
		return nil, err
	}
	if snowflakeShift != nil {
		settings.DBMetadataSnowflakeShift = *snowflakeShift
	}
	accountEnabled, err := r.getBool(ctx, settingDBMetadataAccountEnabled)
	if err != nil {
		return nil, err
	}
	if accountEnabled != nil {
		settings.DBMetadataAccountEnabled = *accountEnabled
	}
	accountConnectionIDs, err := r.getUint64List(ctx, settingDBMetadataAccountConnectionIDs)
	if err != nil {
		return nil, err
	}
	settings.DBMetadataAccountEnabledConnectionIDs = accountConnectionIDs
	accountCron, err := r.getString(ctx, settingDBMetadataAccountCron)
	if err != nil {
		return nil, err
	}
	if accountCron != nil && *accountCron != "" {
		settings.DBMetadataAccountCron = *accountCron
	}
	accountSyncMins, err := r.getInt(ctx, settingDBMetadataAccountSyncMins)
	if err != nil {
		return nil, err
	}
	if accountSyncMins != nil {
		settings.DBMetadataAccountSyncIntervalMins = *accountSyncMins
	}
	cronTimezone, err := r.getString(ctx, settingDBMetadataCronTimezone)
	if err != nil {
		return nil, err
	}
	if cronTimezone != nil && *cronTimezone != "" {
		settings.DBMetadataCronTimezone = *cronTimezone
	}
	ghostEnabled, err := r.getBool(ctx, settingDDLGhostEnabled)
	if err != nil {
		return nil, err
	}
	if ghostEnabled != nil {
		settings.DDLGhostEnabled = *ghostEnabled
	}
	ptoscEnabled, err := r.getBool(ctx, settingDDLPTOSCEnabled)
	if err != nil {
		return nil, err
	}
	if ptoscEnabled != nil {
		settings.DDLPTOSCEnabled = *ptoscEnabled
	}
	nativeLockWaitTimeoutSeconds, err := r.getInt(ctx, settingDDLNativeLockWaitTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if nativeLockWaitTimeoutSeconds != nil {
		settings.DDLNativeLockWaitTimeoutSeconds = *nativeLockWaitTimeoutSeconds
	}
	nativeLockWaitMaxRetries, err := r.getInt(ctx, settingDDLNativeLockWaitMaxRetries)
	if err != nil {
		return nil, err
	}
	if nativeLockWaitMaxRetries != nil {
		settings.DDLNativeLockWaitMaxRetries = *nativeLockWaitMaxRetries
	}
	nativePrecheckLongTrxSeconds, err := r.getInt(ctx, settingDDLNativePrecheckLongTrxSeconds)
	if err != nil {
		return nil, err
	}
	if nativePrecheckLongTrxSeconds != nil {
		settings.DDLNativePrecheckLongTrxSeconds = *nativePrecheckLongTrxSeconds
	}
	dataArchiveEnabled, err := r.getBool(ctx, settingDataArchiveEnabled)
	if err != nil {
		return nil, err
	}
	if dataArchiveEnabled != nil {
		settings.DataArchiveEnabled = *dataArchiveEnabled
	}
	changePlanCreationEnabled, err := r.getBool(ctx, settingChangePlanCreationEnabled)
	if err != nil {
		return nil, err
	}
	if changePlanCreationEnabled != nil {
		settings.ChangePlanCreationEnabled = *changePlanCreationEnabled
	}
	r.applyEnvOverrides(settings)
	return settings, nil
}

func (r *SettingsRepo) Replace(ctx context.Context, settings *model.PlatformSettings) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin settings tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if err := upsertUint64List(ctx, tx, settingSensitiveExportReviewers, settings.SensitiveExportReviewerUserIDs); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingSensitiveQueryAccessReviewers, settings.SensitiveQueryAccessReviewerUserIDs); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingRequireNonSensitiveExportRev, settings.RequireNonSensitiveExportReview); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingWorkflowMultiStepBypassUsers, settings.WorkflowMultiStepBypassUserIDs); err != nil {
		return err
	}
	if err := upsertStringList(ctx, tx, settingWorkflowMultiStepBypassGroups, authGroupsToStringList(settings.WorkflowMultiStepBypassAuthGroups)); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingWorkflowSelfReviewBypassUsers, settings.WorkflowSelfReviewBypassUserIDs); err != nil {
		return err
	}
	if err := upsertStringList(ctx, tx, settingWorkflowSelfReviewBypassGroups, authGroupsToStringList(settings.WorkflowSelfReviewBypassAuthGroups)); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingWorkflowSelfExecuteBypassUsers, settings.WorkflowSelfExecuteBypassUserIDs); err != nil {
		return err
	}
	if err := upsertStringList(ctx, tx, settingWorkflowSelfExecuteBypassGroups, authGroupsToStringList(settings.WorkflowSelfExecuteBypassAuthGroups)); err != nil {
		return err
	}
	if err := r.unlessEnv(settingLarkAppID, func() error { return upsertString(ctx, tx, settingLarkAppID, settings.LarkAppID) }); err != nil {
		return err
	}
	if settings.LarkAppSecret != "" {
		if err := r.unlessEnv(settingLarkAppSecret, func() error { return r.upsertEncryptedString(ctx, tx, settingLarkAppSecret, settings.LarkAppSecret) }); err != nil {
			return err
		}
	}
	if err := upsertBool(ctx, tx, settingLarkInteractiveCardsEnabled, settings.LarkInteractiveCardsEnabled); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingLarkCardCallbackMode, normalizeLarkCardCallbackMode(settings.LarkCardCallbackMode)); err != nil {
		return err
	}
	if settings.LarkCardVerificationToken != "" {
		if err := r.upsertEncryptedString(ctx, tx, settingLarkCardVerificationToken, settings.LarkCardVerificationToken); err != nil {
			return err
		}
	}
	if err := r.unlessEnv(settingLarkOAuthEnabled, func() error { return upsertBool(ctx, tx, settingLarkOAuthEnabled, settings.LarkOAuthEnabled) }); err != nil {
		return err
	}
	if err := r.unlessEnv(settingLarkOAuthSite, func() error {
		return upsertString(ctx, tx, settingLarkOAuthSite, normalizeLarkOAuthSite(settings.LarkOAuthSite))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingLarkOAuthRedirectURL, func() error {
		return upsertString(ctx, tx, settingLarkOAuthRedirectURL, strings.TrimSpace(settings.LarkOAuthRedirectURL))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCEnabled, func() error { return upsertBool(ctx, tx, settingSSOOIDCEnabled, settings.SSOOIDCEnabled) }); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCDisplayName, func() error {
		return upsertString(ctx, tx, settingSSOOIDCDisplayName, strings.TrimSpace(settings.SSOOIDCDisplayName))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCIssuerURL, func() error {
		return upsertString(ctx, tx, settingSSOOIDCIssuerURL, strings.TrimRight(strings.TrimSpace(settings.SSOOIDCIssuerURL), "/"))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCClientID, func() error {
		return upsertString(ctx, tx, settingSSOOIDCClientID, strings.TrimSpace(settings.SSOOIDCClientID))
	}); err != nil {
		return err
	}
	if settings.SSOOIDCClientSecret != "" {
		if err := r.unlessEnv(settingSSOOIDCClientSecret, func() error {
			return r.upsertEncryptedString(ctx, tx, settingSSOOIDCClientSecret, settings.SSOOIDCClientSecret)
		}); err != nil {
			return err
		}
	}
	if err := r.unlessEnv(settingSSOOIDCRedirectURL, func() error {
		return upsertString(ctx, tx, settingSSOOIDCRedirectURL, strings.TrimSpace(settings.SSOOIDCRedirectURL))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCScopes, func() error {
		return upsertStringList(ctx, tx, settingSSOOIDCScopes, defaultOIDCScopes(settings.SSOOIDCScopes))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOOIDCTrustMFA, func() error { return upsertBool(ctx, tx, settingSSOOIDCTrustMFA, settings.SSOOIDCTrustMFA) }); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOCloudflareEnabled, func() error { return upsertBool(ctx, tx, settingSSOCloudflareEnabled, settings.SSOCloudflareEnabled) }); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingSSOCloudflareDisplayName, strings.TrimSpace(settings.SSOCloudflareDisplayName)); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOCloudflareIssuerURL, func() error {
		return upsertString(ctx, tx, settingSSOCloudflareIssuerURL, strings.TrimRight(strings.TrimSpace(settings.SSOCloudflareIssuerURL), "/"))
	}); err != nil {
		return err
	}
	if err := r.unlessEnv(settingSSOCloudflareClientID, func() error {
		return upsertString(ctx, tx, settingSSOCloudflareClientID, strings.TrimSpace(settings.SSOCloudflareClientID))
	}); err != nil {
		return err
	}
	if settings.SSOCloudflareClientSecret != "" {
		if err := r.unlessEnv(settingSSOCloudflareClientSecret, func() error {
			return r.upsertEncryptedString(ctx, tx, settingSSOCloudflareClientSecret, settings.SSOCloudflareClientSecret)
		}); err != nil {
			return err
		}
	}
	if err := r.unlessEnv(settingSSOCloudflareRedirectURL, func() error {
		return upsertString(ctx, tx, settingSSOCloudflareRedirectURL, strings.TrimSpace(settings.SSOCloudflareRedirectURL))
	}); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorAppTimeoutSeconds, settings.SQLEditorAppTimeoutSeconds); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorAdminAppTimeoutSeconds, settings.SQLEditorAdminAppTimeoutSeconds); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorMySQLMaxExecTimeMs, settings.SQLEditorMySQLMaxExecutionTimeMs); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorPGStatementTimeoutMs, settings.SQLEditorPostgresStatementTimeoutMs); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorMaxConcurrentPerUser, settings.SQLEditorMaxConcurrentQueriesPerUser); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorQueriesPerMinute, settings.SQLEditorQueriesPerMinutePerUser); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorMaxConcurrentPerAgent, settings.SQLEditorMaxConcurrentQueriesPerAgent); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLEditorQueriesPerMinuteAgent, settings.SQLEditorQueriesPerMinutePerAgent); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingAgentUnmaskedRetentionMinutes, settings.AgentUnmaskedRetentionMinutes); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLExportAppTimeoutSeconds, settings.SQLExportAppTimeoutSeconds); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLExportMySQLMaxExecTimeMs, settings.SQLExportMySQLMaxExecutionTimeMs); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingSQLExportPGStatementTimeoutMs, settings.SQLExportPostgresStatementTimeoutMs); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingMySQLRollbackEnabled, settings.MySQLRollbackEnabled); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingMySQLRollbackEngine, model.NormalizeMySQLRollbackEngine(settings.MySQLRollbackEngine)); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingMySQLRollbackMy2SQLPath, strings.TrimSpace(settings.MySQLRollbackMy2SQLPath)); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingMySQLRollbackTimeoutSeconds, settings.MySQLRollbackGenerationTimeoutSeconds); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingMySQLRollbackMaxSQLBytes, settings.MySQLRollbackMaxSQLBytes); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDBMetadataInventoryEnabled, settings.DBMetadataInventoryEnabled); err != nil {
		return err
	}
	if err := upsertStringList(ctx, tx, settingDBMetadataInventoryRegions, settings.DBMetadataInventoryRegions); err != nil {
		return err
	}
	if err := upsertStringList(ctx, tx, settingDBMetadataInventoryEngines, settings.DBMetadataInventoryEngines); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingDBMetadataInventoryCron, settings.DBMetadataInventoryCron); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataInventorySyncMins, settings.DBMetadataInventorySyncIntervalMins); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDBMetadataObjectEnabled, settings.DBMetadataObjectEnabled); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingDBMetadataObjectConnectionIDs, settings.DBMetadataObjectEnabledConnectionIDs); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingDBMetadataObjectCron, settings.DBMetadataObjectCron); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataObjectSyncMins, settings.DBMetadataObjectSyncIntervalMins); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataPartitionAlertDays, settings.DBMetadataPartitionAlertDays); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataPartitionSuggestCount, settings.DBMetadataPartitionSuggestCount); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataSnowflakeEpochMs, settings.DBMetadataSnowflakeEpochMs); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataSnowflakeShift, settings.DBMetadataSnowflakeShift); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDBMetadataAccountEnabled, settings.DBMetadataAccountEnabled); err != nil {
		return err
	}
	if err := upsertUint64List(ctx, tx, settingDBMetadataAccountConnectionIDs, settings.DBMetadataAccountEnabledConnectionIDs); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingDBMetadataAccountCron, settings.DBMetadataAccountCron); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDBMetadataAccountSyncMins, settings.DBMetadataAccountSyncIntervalMins); err != nil {
		return err
	}
	if err := upsertString(ctx, tx, settingDBMetadataCronTimezone, settings.DBMetadataCronTimezone); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDDLGhostEnabled, settings.DDLGhostEnabled); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDDLPTOSCEnabled, settings.DDLPTOSCEnabled); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDDLNativeLockWaitTimeoutSeconds, settings.DDLNativeLockWaitTimeoutSeconds); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDDLNativeLockWaitMaxRetries, settings.DDLNativeLockWaitMaxRetries); err != nil {
		return err
	}
	if err := upsertInt(ctx, tx, settingDDLNativePrecheckLongTrxSeconds, settings.DDLNativePrecheckLongTrxSeconds); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingDataArchiveEnabled, settings.DataArchiveEnabled); err != nil {
		return err
	}
	if err := upsertBool(ctx, tx, settingChangePlanCreationEnabled, settings.ChangePlanCreationEnabled); err != nil {
		return err
	}
	if settings.WorkflowRules != nil {
		if err := replaceWorkflowRules(ctx, tx, settings.WorkflowRules); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settings tx: %w", err)
	}
	tx = nil
	return nil
}

func (r *SettingsRepo) RequireNonSensitiveExportReview(ctx context.Context) (bool, error) {
	value, err := r.getBool(ctx, settingRequireNonSensitiveExportRev)
	if err != nil {
		return true, err
	}
	if value == nil {
		return true, nil
	}
	return *value, nil
}

func (r *SettingsRepo) GetLarkAppSecret(ctx context.Context) (string, error) {
	if secret, ok := r.env.Secrets[settingLarkAppSecret]; ok {
		return secret, nil
	}
	return r.getEncryptedString(ctx, settingLarkAppSecret)
}

func (r *SettingsRepo) GetLarkCardVerificationToken(ctx context.Context) (string, error) {
	return r.getEncryptedString(ctx, settingLarkCardVerificationToken)
}

func (r *SettingsRepo) GetSSOOIDCClientSecret(ctx context.Context) (string, error) {
	if secret, ok := r.env.Secrets[settingSSOOIDCClientSecret]; ok {
		return secret, nil
	}
	return r.getEncryptedString(ctx, settingSSOOIDCClientSecret)
}

func (r *SettingsRepo) GetSSOCloudflareClientSecret(ctx context.Context) (string, error) {
	if secret, ok := r.env.Secrets[settingSSOCloudflareClientSecret]; ok {
		return secret, nil
	}
	return r.getEncryptedString(ctx, settingSSOCloudflareClientSecret)
}

// loadCloudflareSSO reads the Cloudflare login settings. The client secret is never returned, only whether
// one is stored.
func (r *SettingsRepo) loadCloudflareSSO(ctx context.Context, settings *model.PlatformSettings) error {
	enabled, err := r.getBool(ctx, settingSSOCloudflareEnabled)
	if err != nil {
		return err
	}
	if enabled != nil {
		settings.SSOCloudflareEnabled = *enabled
	}
	displayName, err := r.getString(ctx, settingSSOCloudflareDisplayName)
	if err != nil {
		return err
	}
	if displayName != nil && strings.TrimSpace(*displayName) != "" {
		settings.SSOCloudflareDisplayName = strings.TrimSpace(*displayName)
	}
	if settings.SSOCloudflareDisplayName == "" {
		settings.SSOCloudflareDisplayName = "Cloudflare"
	}
	issuerURL, err := r.getString(ctx, settingSSOCloudflareIssuerURL)
	if err != nil {
		return err
	}
	if issuerURL != nil {
		settings.SSOCloudflareIssuerURL = strings.TrimRight(strings.TrimSpace(*issuerURL), "/")
	}
	clientID, err := r.getString(ctx, settingSSOCloudflareClientID)
	if err != nil {
		return err
	}
	if clientID != nil {
		settings.SSOCloudflareClientID = strings.TrimSpace(*clientID)
	}
	secretConfigured, err := r.hasValue(ctx, settingSSOCloudflareClientSecret)
	if err != nil {
		return err
	}
	settings.SSOCloudflareClientSecretConfigured = secretConfigured
	redirectURL, err := r.getString(ctx, settingSSOCloudflareRedirectURL)
	if err != nil {
		return err
	}
	if redirectURL != nil {
		settings.SSOCloudflareRedirectURL = strings.TrimSpace(*redirectURL)
	}
	return nil
}

func defaultOIDCScopes(scopes []string) []string {
	if len(scopes) > 0 {
		return scopes
	}
	return []string{"openid", "profile", "email", "dbre"}
}

func normalizeLarkOAuthSite(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "feishu":
		return "feishu"
	default:
		return "lark"
	}
}

func normalizeLarkCardCallbackMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "long_connection":
		return "long_connection"
	default:
		return "http"
	}
}

func normalizeWorkflowExecutionMode(mode string) string {
	if strings.TrimSpace(mode) == "auto_after_approval" {
		return "auto_after_approval"
	}
	return "manual"
}

func (r *SettingsRepo) ListWorkflowRules(ctx context.Context) ([]model.WorkflowRule, error) {
	var rows []struct {
		ID                 uint64           `db:"id"`
		RuleName           string           `db:"rule_name"`
		TicketType         model.TicketType `db:"ticket_type"`
		DBConnectionID     *uint64          `db:"db_connection_id"`
		ExportSensitivity  *string          `db:"export_sensitivity"`
		ApprovalEnabled    bool             `db:"approval_enabled"`
		ApprovalAuthGroups string           `db:"approval_auth_groups"`
		ExecutorAuthGroups string           `db:"executor_auth_groups"`
		Priority           int              `db:"priority"`
		ExecutionMode      string           `db:"execution_mode"`
		Enabled            bool             `db:"enabled"`
	}
	if err := r.db.SelectContext(ctx, &rows, `
		SELECT id, rule_name, ticket_type, db_connection_id, export_sensitivity,
		       approval_enabled, approval_auth_groups, executor_auth_groups, priority, execution_mode, enabled
		FROM workflow_rules
		ORDER BY priority ASC, id ASC
	`); err != nil {
		return nil, fmt.Errorf("list workflow rules: %w", err)
	}
	rules := make([]model.WorkflowRule, 0, len(rows))
	for _, row := range rows {
		approvalGroups, err := decodeAuthGroups(row.ApprovalAuthGroups)
		if err != nil {
			return nil, fmt.Errorf("decode workflow rule approval groups %d: %w", row.ID, err)
		}
		executorGroups, err := decodeAuthGroups(row.ExecutorAuthGroups)
		if err != nil {
			return nil, fmt.Errorf("decode workflow rule executor groups %d: %w", row.ID, err)
		}
		rules = append(rules, model.WorkflowRule{
			ID:                 row.ID,
			RuleName:           row.RuleName,
			TicketType:         row.TicketType,
			DBConnectionID:     row.DBConnectionID,
			ExportSensitivity:  row.ExportSensitivity,
			ApprovalEnabled:    row.ApprovalEnabled,
			ApprovalAuthGroups: approvalGroups,
			ExecutorAuthGroups: executorGroups,
			Priority:           row.Priority,
			ExecutionMode:      normalizeWorkflowExecutionMode(row.ExecutionMode),
			Enabled:            row.Enabled,
		})
	}
	return rules, nil
}

func (r *SettingsRepo) ReplaceWorkflowRules(ctx context.Context, rules []model.WorkflowRule) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin workflow rules tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if err := replaceWorkflowRules(ctx, tx, rules); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit workflow rules tx: %w", err)
	}
	tx = nil
	return nil
}

func (r *SettingsRepo) MatchWorkflowRule(ctx context.Context, ticketType model.TicketType, dbConnectionID *uint64, exportSensitivity *string) (*model.WorkflowRule, error) {
	rules, err := r.ListWorkflowRules(ctx)
	if err != nil {
		return nil, err
	}
	var best *model.WorkflowRule
	bestScore := -1
	for i := range rules {
		rule := &rules[i]
		if !rule.Enabled || rule.TicketType != ticketType {
			continue
		}
		if rule.DBConnectionID != nil {
			if dbConnectionID == nil || *rule.DBConnectionID != *dbConnectionID {
				continue
			}
		}
		if rule.ExportSensitivity != nil {
			if exportSensitivity == nil || *rule.ExportSensitivity != *exportSensitivity {
				continue
			}
		}
		score := 0
		if rule.DBConnectionID != nil {
			score += 2
		}
		if rule.ExportSensitivity != nil {
			score++
		}
		if best == nil || score > bestScore || (score == bestScore && (rule.Priority < best.Priority || (rule.Priority == best.Priority && rule.ID < best.ID))) {
			copyRule := *rule
			best = &copyRule
			bestScore = score
		}
	}
	return best, nil
}

func replaceWorkflowRules(ctx context.Context, tx *sqlx.Tx, rules []model.WorkflowRule) error {
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_rules`); err != nil {
		return fmt.Errorf("delete workflow rules: %w", err)
	}
	for _, rule := range rules {
		rule.ApprovalAuthGroups = normalizeAuthGroups(rule.ApprovalAuthGroups)
		rule.ExecutorAuthGroups = normalizeAuthGroups(rule.ExecutorAuthGroups)
		approvalRaw, err := json.Marshal(rule.ApprovalAuthGroups)
		if err != nil {
			return fmt.Errorf("encode workflow rule approval groups %s: %w", rule.RuleName, err)
		}
		executorRaw, err := json.Marshal(rule.ExecutorAuthGroups)
		if err != nil {
			return fmt.Errorf("encode workflow rule executor groups %s: %w", rule.RuleName, err)
		}
		if strings.TrimSpace(rule.RuleName) == "" {
			rule.RuleName = string(rule.TicketType)
		}
		if rule.Priority == 0 {
			rule.Priority = 100
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO workflow_rules
			 (rule_name, ticket_type, db_connection_id, export_sensitivity, approval_enabled, approval_auth_groups, executor_auth_groups, priority, execution_mode, enabled, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rule.RuleName, rule.TicketType, rule.DBConnectionID, rule.ExportSensitivity, rule.ApprovalEnabled,
			string(approvalRaw), string(executorRaw), rule.Priority, normalizeWorkflowExecutionMode(rule.ExecutionMode), rule.Enabled, now, now,
		); err != nil {
			return fmt.Errorf("insert workflow rule %s: %w", rule.RuleName, err)
		}
	}
	return nil
}

func decodeAuthGroups(raw string) ([]model.AuthGroup, error) {
	if strings.TrimSpace(raw) == "" {
		return []model.AuthGroup{}, nil
	}
	var groups []model.AuthGroup
	if err := json.Unmarshal([]byte(raw), &groups); err != nil {
		return nil, err
	}
	return normalizeAuthGroups(groups), nil
}

func stringListToAuthGroups(values []string) []model.AuthGroup {
	groups := make([]model.AuthGroup, 0, len(values))
	for _, value := range values {
		groups = append(groups, model.AuthGroup(value))
	}
	return groups
}

func authGroupsToStringList(groups []model.AuthGroup) []string {
	values := make([]string, 0, len(groups))
	for _, group := range groups {
		values = append(values, string(group))
	}
	return values
}

func normalizeAuthGroups(groups []model.AuthGroup) []model.AuthGroup {
	seen := make(map[model.AuthGroup]struct{}, len(groups))
	normalized := make([]model.AuthGroup, 0, len(groups))
	for _, group := range groups {
		group = model.AuthGroup(strings.TrimSpace(string(group)))
		if group == "" {
			continue
		}
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		normalized = append(normalized, group)
	}
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i] < normalized[j]
	})
	return normalized
}

func (r *SettingsRepo) getUint64List(ctx context.Context, key string) ([]uint64, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return []uint64{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setting %s: %w", key, err)
	}
	if raw == "" {
		return []uint64{}, nil
	}
	var items []uint64
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("decode setting %s: %w", key, err)
	}
	return items, nil
}

func (r *SettingsRepo) getStringList(ctx context.Context, key string) ([]string, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setting %s: %w", key, err)
	}
	if raw == "" {
		return []string{}, nil
	}
	var items []string
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("decode setting %s: %w", key, err)
	}
	return items, nil
}

func (r *SettingsRepo) getString(ctx context.Context, key string) (*string, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setting %s: %w", key, err)
	}
	var value string
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, fmt.Errorf("decode setting %s: %w", key, err)
	}
	return &value, nil
}

func (r *SettingsRepo) getBool(ctx context.Context, key string) (*bool, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setting %s: %w", key, err)
	}
	var value bool
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, fmt.Errorf("decode setting %s: %w", key, err)
	}
	return &value, nil
}

func (r *SettingsRepo) getInt(ctx context.Context, key string) (*int, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get setting %s: %w", key, err)
	}
	var value int
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, fmt.Errorf("decode setting %s: %w", key, err)
	}
	return &value, nil
}

func (r *SettingsRepo) hasValue(ctx context.Context, key string) (bool, error) {
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("count setting %s: %w", key, err)
	}
	return raw != "", nil
}

func (r *SettingsRepo) getEncryptedString(ctx context.Context, key string) (string, error) {
	if len(r.encKey) == 0 {
		return "", errors.New("settings encryption key is not configured")
	}
	var raw string
	err := r.readSetting(ctx, &raw, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting %s: %w", key, err)
	}
	if raw == "" {
		return "", nil
	}
	ciphertext, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("decode encrypted setting %s: %w", key, err)
	}
	plain, err := crypto.Decrypt(r.encKey, ciphertext)
	if err != nil {
		return "", fmt.Errorf("decrypt setting %s: %w", key, err)
	}
	return string(plain), nil
}

func upsertUint64List(ctx context.Context, tx *sqlx.Tx, key string, items []uint64) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, string(raw), now, now,
	); err != nil {
		return fmt.Errorf("upsert setting %s: %w", key, err)
	}
	return nil
}

func upsertStringList(ctx context.Context, tx *sqlx.Tx, key string, items []string) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, string(raw), now, now,
	); err != nil {
		return fmt.Errorf("upsert setting %s: %w", key, err)
	}
	return nil
}

func upsertBool(ctx context.Context, tx *sqlx.Tx, key string, value bool) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, string(raw), now, now,
	); err != nil {
		return fmt.Errorf("upsert setting %s: %w", key, err)
	}
	return nil
}

func upsertString(ctx context.Context, tx *sqlx.Tx, key, value string) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, string(raw), now, now,
	); err != nil {
		return fmt.Errorf("upsert setting %s: %w", key, err)
	}
	return nil
}

func (r *SettingsRepo) upsertEncryptedString(ctx context.Context, tx *sqlx.Tx, key, value string) error {
	if len(r.encKey) == 0 {
		return errors.New("settings encryption key is not configured")
	}
	ciphertext, err := crypto.Encrypt(r.encKey, []byte(value))
	if err != nil {
		return fmt.Errorf("encrypt setting %s: %w", key, err)
	}
	encoded := base64.StdEncoding.EncodeToString(ciphertext)
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, encoded, now, now,
	); err != nil {
		return fmt.Errorf("upsert encrypted setting %s: %w", key, err)
	}
	return nil
}

func upsertInt(ctx context.Context, tx *sqlx.Tx, key string, value int) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	now := timeutil.NowUTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`,
		key, string(raw), now, now,
	); err != nil {
		return fmt.Errorf("upsert setting %s: %w", key, err)
	}
	return nil
}

// unlessEnv writes a setting only when the environment does not set it: a value the environment sets is
// shown read-only on the page, and what is stored under it stays as it was.
func (r *SettingsRepo) unlessEnv(key string, write func() error) error {
	if r.env.Has(key) {
		return nil
	}
	return write()
}

// applyEnvOverrides puts the environment's values over the stored ones and records which fields they are.
func (r *SettingsRepo) applyEnvOverrides(settings *model.PlatformSettings) {
	bools := map[string]*bool{
		settingSSOOIDCEnabled: &settings.SSOOIDCEnabled, settingSSOOIDCTrustMFA: &settings.SSOOIDCTrustMFA,
		settingSSOCloudflareEnabled: &settings.SSOCloudflareEnabled, settingLarkOAuthEnabled: &settings.LarkOAuthEnabled,
	}
	stringsByKey := map[string]*string{
		settingSSOOIDCDisplayName: &settings.SSOOIDCDisplayName, settingSSOOIDCIssuerURL: &settings.SSOOIDCIssuerURL, settingSSOOIDCClientID: &settings.SSOOIDCClientID,
		settingSSOOIDCRedirectURL: &settings.SSOOIDCRedirectURL, settingSSOCloudflareIssuerURL: &settings.SSOCloudflareIssuerURL,
		settingSSOCloudflareClientID: &settings.SSOCloudflareClientID, settingSSOCloudflareRedirectURL: &settings.SSOCloudflareRedirectURL,
		settingLarkAppID: &settings.LarkAppID, settingLarkOAuthSite: &settings.LarkOAuthSite, settingLarkOAuthRedirectURL: &settings.LarkOAuthRedirectURL,
	}
	secretConfigured := map[string]*bool{
		settingSSOOIDCClientSecret: &settings.SSOOIDCClientSecretConfigured, settingSSOCloudflareClientSecret: &settings.SSOCloudflareClientSecretConfigured,
		settingLarkAppSecret: &settings.LarkAppSecretConfigured,
	}
	for key, value := range r.env.Bools {
		if target, ok := bools[key]; ok {
			*target = value
		}
	}
	for key, value := range r.env.Strings {
		if target, ok := stringsByKey[key]; ok {
			*target = value
		}
	}
	if scopes, ok := r.env.Lists[settingSSOOIDCScopes]; ok {
		settings.SSOOIDCScopes = scopes
	}
	for key := range r.env.Secrets {
		if target, ok := secretConfigured[key]; ok {
			*target = true
		}
	}
	settings.EnvLockedFields = r.env.Keys()
}

// EnvOverrideDifferences names the settings the environment sets whose value stored on the page is
// different, so a deployment can tell when the page held something else. Values are never returned.
func (r *SettingsRepo) EnvOverrideDifferences(ctx context.Context) ([]string, error) {
	differ := []string{}
	for key, value := range r.env.Strings {
		stored, err := r.getString(ctx, key)
		if err != nil {
			return nil, err
		}
		if stored != nil && strings.TrimSpace(*stored) != "" && strings.TrimRight(strings.TrimSpace(*stored), "/") != strings.TrimRight(value, "/") {
			differ = append(differ, key)
		}
	}
	for key, value := range r.env.Secrets {
		stored, err := r.getEncryptedString(ctx, key)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(stored) != "" && strings.TrimSpace(stored) != value {
			differ = append(differ, key)
		}
	}
	sort.Strings(differ)
	return differ, nil
}
