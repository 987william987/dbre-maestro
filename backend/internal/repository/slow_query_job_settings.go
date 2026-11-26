package repository

import (
	"context"
	"fmt"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Slow query job toggles live in platform_settings but are read and written on
// their own (Settings > 慢查詢治理), separate from PlatformSettings.Replace.
// See docs/specs/active/20261126-slow-query-governance-migration-spec.md.
const settingSlowQueryJobRollupEnabled = "slow_query_job_rollup_enabled"

// GetSlowQueryJobSettings reads the slow query job toggles; every job defaults to off.
func (r *SettingsRepo) GetSlowQueryJobSettings(ctx context.Context) (*model.SlowQueryJobSettings, error) {
	settings := &model.SlowQueryJobSettings{}
	rollup, err := r.getBool(ctx, settingSlowQueryJobRollupEnabled)
	if err != nil {
		return nil, err
	}
	if rollup != nil {
		settings.RollupEnabled = *rollup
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
	if err := upsertBool(ctx, tx, settingSlowQueryJobRollupEnabled, settings.RollupEnabled); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit slow query job settings: %w", err)
	}
	return nil
}
