package repository

import (
	"context"
	"fmt"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Slow query job toggles live in platform_settings but are read and written on
// their own (Settings > 慢查詢治理), separate from PlatformSettings.Replace.
// See docs/specs/active/20261126-slow-query-governance-migration-spec.md.
const (
	settingSlowQueryJobRollupEnabled       = "slow_query_job_rollup_enabled"
	settingSlowQueryJobDailyDigestEnabled  = "slow_query_job_daily_digest_enabled"
	settingSlowQueryJobWeeklyDigestEnabled = "slow_query_job_weekly_digest_enabled"
	settingSlowQueryDailyChatID            = "slow_query_daily_chat_id"
	settingSlowQueryWeeklyChatID           = "slow_query_weekly_chat_id"
	settingSlowQueryExcludedUsers          = "slow_query_excluded_users"
	settingSlowQueryExcludedClusters       = "slow_query_excluded_clusters"
	settingSlowQueryGrafanaDatasourceUID   = "slow_query_grafana_datasource_uid"
)

// GetSlowQueryJobSettings reads the slow query job toggles; every job defaults to off.
func (r *SettingsRepo) GetSlowQueryJobSettings(ctx context.Context) (*model.SlowQueryJobSettings, error) {
	settings := &model.SlowQueryJobSettings{ExcludedUsers: []string{}, ExcludedClusters: []string{}}
	for key, dst := range map[string]*bool{
		settingSlowQueryJobRollupEnabled:       &settings.RollupEnabled,
		settingSlowQueryJobDailyDigestEnabled:  &settings.DailyDigestEnabled,
		settingSlowQueryJobWeeklyDigestEnabled: &settings.WeeklyDigestEnabled,
	} {
		value, err := r.getBool(ctx, key)
		if err != nil {
			return nil, err
		}
		if value != nil {
			*dst = *value
		}
	}
	for key, dst := range map[string]*string{
		settingSlowQueryDailyChatID:          &settings.DailyChatID,
		settingSlowQueryWeeklyChatID:         &settings.WeeklyChatID,
		settingSlowQueryGrafanaDatasourceUID: &settings.GrafanaDatasourceUID,
	} {
		value, err := r.getString(ctx, key)
		if err != nil {
			return nil, err
		}
		if value != nil {
			*dst = *value
		}
	}
	for key, dst := range map[string]*[]string{
		settingSlowQueryExcludedUsers:    &settings.ExcludedUsers,
		settingSlowQueryExcludedClusters: &settings.ExcludedClusters,
	} {
		value, err := r.getStringList(ctx, key)
		if err != nil {
			return nil, err
		}
		if value != nil {
			*dst = value
		}
	}
	return settings, nil
}

// UpdateSlowQueryJobSettings stores the slow query job toggles.
func (r *SettingsRepo) UpdateSlowQueryJobSettings(ctx context.Context, settings *model.SlowQueryJobSettings) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin slow query job settings tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for key, value := range map[string]bool{
		settingSlowQueryJobRollupEnabled:       settings.RollupEnabled,
		settingSlowQueryJobDailyDigestEnabled:  settings.DailyDigestEnabled,
		settingSlowQueryJobWeeklyDigestEnabled: settings.WeeklyDigestEnabled,
	} {
		if err := upsertBool(ctx, tx, key, value); err != nil {
			return err
		}
	}
	for key, value := range map[string]string{
		settingSlowQueryDailyChatID:          settings.DailyChatID,
		settingSlowQueryWeeklyChatID:         settings.WeeklyChatID,
		settingSlowQueryGrafanaDatasourceUID: settings.GrafanaDatasourceUID,
	} {
		if err := upsertString(ctx, tx, key, value); err != nil {
			return err
		}
	}
	for key, value := range map[string][]string{
		settingSlowQueryExcludedUsers:    settings.ExcludedUsers,
		settingSlowQueryExcludedClusters: settings.ExcludedClusters,
	} {
		if err := upsertStringList(ctx, tx, key, value); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit slow query job settings: %w", err)
	}
	return nil
}
