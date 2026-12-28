package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

type PartitionPolicyRepo struct{ db *sqlx.DB }

func NewPartitionPolicyRepo(db *sqlx.DB) *PartitionPolicyRepo { return &PartitionPolicyRepo{db: db} }

const partitionPolicySelect = `SELECT p.id, p.db_connection_id, c.name AS connection_name, c.deleted_at AS connection_deleted_at,
	p.database_name, p.table_name, p.enabled, p.key_kind, p.lead_value, p.create_count, p.run_hour,
	p.retention_mode, p.retention_value, p.retention_unit, p.retention_auto, p.archive_database,
	DATE_FORMAT(p.last_checked_on, '%Y-%m-%d') AS last_checked_on, p.created_by, p.updated_by,
	IFNULL(u.username, '') AS updated_by_name, p.created_at, p.updated_at
	FROM partition_policies p
	INNER JOIN db_connections c ON c.id = p.db_connection_id
	LEFT JOIN users u ON u.id = p.updated_by`

const partitionPolicyRunSelect = `SELECT r.id, r.policy_id, r.action, r.trigger_kind, r.actor_id, u.username AS actor_name, r.outcome, r.reason_code,
	r.message, r.sql_text, r.started_at, r.finished_at
	FROM partition_policy_runs r
	LEFT JOIN users u ON u.id = r.actor_id`

// List returns every policy with its most recent run, ordered by connection and table.
func (r *PartitionPolicyRepo) List(ctx context.Context) ([]model.PartitionPolicy, error) {
	items := []model.PartitionPolicy{}
	if err := r.db.SelectContext(ctx, &items, partitionPolicySelect+` ORDER BY c.name, p.database_name, p.table_name`); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	runs := []model.PartitionPolicyRun{}
	if err := r.db.SelectContext(ctx, &runs, partitionPolicyRunSelect+` WHERE r.id IN (SELECT MAX(id) FROM partition_policy_runs GROUP BY policy_id, action)`); err != nil {
		return nil, err
	}
	for index := range runs {
		for item := range items {
			if items[item].ID != runs[index].PolicyID {
				continue
			}
			if runs[index].Action == model.PartitionPolicyActionDrop {
				items[item].LastDropRun = &runs[index]
			} else {
				items[item].LastRun = &runs[index]
			}
		}
	}
	return items, nil
}

func (r *PartitionPolicyRepo) Get(ctx context.Context, id uint64) (*model.PartitionPolicy, error) {
	var item model.PartitionPolicy
	if err := r.db.GetContext(ctx, &item, partitionPolicySelect+` WHERE p.id = ?`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// Create returns ErrAlreadyExists when the table already has a policy. skipDay, when set, marks that day as
// already checked: saving a policy must not start a check, see PartitionPolicySkipDay.
func (r *PartitionPolicyRepo) Create(ctx context.Context, policy model.PartitionPolicy, skipDay *string) (uint64, error) {
	result, err := r.db.ExecContext(ctx, `INSERT INTO partition_policies
		(db_connection_id, database_name, table_name, enabled, key_kind, lead_value, create_count, run_hour,
		 retention_mode, retention_value, retention_unit, retention_auto, archive_database, last_checked_on, created_by, updated_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		policy.DBConnectionID, policy.DatabaseName, policy.TableName, policy.Enabled, policy.KeyKind, policy.LeadValue, policy.CreateCount, policy.RunHour,
		policy.RetentionMode, policy.RetentionValue, policy.RetentionUnit, policy.RetentionAuto, policy.ArchiveDatabase, skipDay, policy.CreatedBy, policy.UpdatedBy)
	if err != nil {
		if IsDuplicate(err) {
			return 0, ErrAlreadyExists
		}
		return 0, err
	}
	id, err := result.LastInsertId()
	return uint64(id), err
}

// Update changes what a policy does; the table it is for never changes. skipDay as in Create.
func (r *PartitionPolicyRepo) Update(ctx context.Context, policy model.PartitionPolicy, skipDay *string) (bool, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE partition_policies
		SET enabled = ?, lead_value = ?, create_count = ?, run_hour = ?, updated_by = ?,
		    retention_mode = ?, retention_value = ?, retention_unit = ?, retention_auto = ?, archive_database = ?,
		    last_checked_on = IF(? IS NOT NULL AND (last_checked_on IS NULL OR last_checked_on < ?), ?, last_checked_on)
		WHERE id = ?`,
		policy.Enabled, policy.LeadValue, policy.CreateCount, policy.RunHour, policy.UpdatedBy,
		policy.RetentionMode, policy.RetentionValue, policy.RetentionUnit, policy.RetentionAuto, policy.ArchiveDatabase, skipDay, skipDay, skipDay, policy.ID)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (r *PartitionPolicyRepo) Delete(ctx context.Context, id uint64) (bool, error) {
	result, err := r.db.ExecContext(ctx, `DELETE FROM partition_policies WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

// ListDue returns the enabled policies not yet checked on localDate whose run hour has come.
// Policies of a deleted connection are never due.
func (r *PartitionPolicyRepo) ListDue(ctx context.Context, localDate string, localHour int) ([]model.PartitionPolicy, error) {
	items := []model.PartitionPolicy{}
	err := r.db.SelectContext(ctx, &items, partitionPolicySelect+`
		WHERE p.enabled = 1 AND c.deleted_at IS NULL AND p.run_hour <= ?
		  AND (p.last_checked_on IS NULL OR p.last_checked_on < ?)
		ORDER BY p.id`, localHour, localDate)
	return items, err
}

// ClaimDailyCheck marks the policy as checked on localDate and reports whether this caller did so: with
// several app instances, only the one that wins runs the check.
func (r *PartitionPolicyRepo) ClaimDailyCheck(ctx context.Context, id uint64, localDate string) (bool, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE partition_policies SET last_checked_on = ?, updated_at = updated_at
		WHERE id = ? AND enabled = 1 AND (last_checked_on IS NULL OR last_checked_on < ?)`, localDate, id, localDate)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (r *PartitionPolicyRepo) RecordRun(ctx context.Context, run model.PartitionPolicyRun) (uint64, error) {
	result, err := r.db.ExecContext(ctx, `INSERT INTO partition_policy_runs
		(policy_id, action, trigger_kind, actor_id, outcome, reason_code, message, sql_text, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.PolicyID, run.Action, run.TriggerKind, run.ActorID, run.Outcome, run.ReasonCode, run.Message, run.SQLText, run.StartedAt.UTC(), run.FinishedAt.UTC())
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	return uint64(id), err
}

func (r *PartitionPolicyRepo) ListRuns(ctx context.Context, policyID uint64, limit int) ([]model.PartitionPolicyRun, error) {
	runs := []model.PartitionPolicyRun{}
	err := r.db.SelectContext(ctx, &runs, partitionPolicyRunSelect+` WHERE r.policy_id = ? ORDER BY r.id DESC LIMIT ?`, policyID, limit)
	return runs, err
}

// PurgeRunsBefore drops run history older than cutoff, keeping each policy's latest run.
func (r *PartitionPolicyRepo) PurgeRunsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := r.db.ExecContext(ctx, `DELETE r FROM partition_policy_runs r
		LEFT JOIN (SELECT MAX(id) AS id FROM partition_policy_runs GROUP BY policy_id) latest ON latest.id = r.id
		WHERE r.finished_at < ? AND latest.id IS NULL`, cutoff.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
