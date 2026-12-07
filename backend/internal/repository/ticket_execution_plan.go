package repository

import (
	"context"
	"fmt"

	"github.com/dbre-maestro/maestro/internal/model"
)

// EnsureExecutionPlans stores the suggested plan of a ticket once. A ticket that already has plan rows is
// left untouched, so a later call never overwrites what an executor changed or confirmed.
func (r *TicketRepo) EnsureExecutionPlans(ctx context.Context, ticketID uint64, plans []model.TicketExecutionPlan) error {
	if len(plans) == 0 {
		return nil
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin ensure ticket execution plans tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	// Lock the ticket's execution rows so two concurrent callers cannot both see "no plan yet".
	var executions int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ticket_executions WHERE ticket_id = ? FOR UPDATE`, ticketID).Scan(&executions); err != nil {
		return fmt.Errorf("lock ticket executions: %w", err)
	}
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ticket_execution_plans WHERE ticket_id = ?`, ticketID).Scan(&existing); err != nil {
		return fmt.Errorf("count ticket execution plans: %w", err)
	}
	if existing == 0 {
		if err := insertRowsInBatches(ctx, tx,
			`INSERT INTO ticket_execution_plans (ticket_id, execution_id, sql_sha256, mode, parameters, preset, category, reasons, status, source, confirmed_at) VALUES `,
			`(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(plans), func(i int) []any {
				plan := plans[i]
				return []any{ticketID, plan.ExecutionID, plan.SQLSHA256, plan.Mode, nullableJSON(plan.Parameters), plan.Preset,
					plan.Category, nullableJSON(plan.Reasons), plan.Status, plan.Source, plan.ConfirmedAt}
			}); err != nil {
			return fmt.Errorf("create ticket execution plans: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit ensure ticket execution plans tx: %w", err)
	}
	tx = nil
	return nil
}

// ListExecutionPlans returns the plan items of a ticket in statement order.
func (r *TicketRepo) ListExecutionPlans(ctx context.Context, ticketID uint64) ([]model.TicketExecutionPlan, error) {
	var plans []model.TicketExecutionPlan
	if err := r.db.SelectContext(ctx, &plans,
		`SELECT p.* FROM ticket_execution_plans p JOIN ticket_executions e ON e.id = p.execution_id
		 WHERE p.ticket_id = ? ORDER BY e.seq`, ticketID); err != nil {
		return nil, fmt.Errorf("list ticket execution plans: %w", err)
	}
	return plans, nil
}

// GetExecutionPlan returns the plan item of one statement, nil when the statement has no plan.
func (r *TicketRepo) GetExecutionPlan(ctx context.Context, ticketID, executionID uint64) (*model.TicketExecutionPlan, error) {
	var plans []model.TicketExecutionPlan
	if err := r.db.SelectContext(ctx, &plans,
		`SELECT * FROM ticket_execution_plans WHERE ticket_id = ? AND execution_id = ?`, ticketID, executionID); err != nil {
		return nil, fmt.Errorf("get ticket execution plan: %w", err)
	}
	if len(plans) == 0 {
		return nil, nil
	}
	return &plans[0], nil
}

// UpdateExecutionPlanChoice stores the mode and parameters an executor picked. The item goes back to
// needs_confirm and loses its dry-run and confirmation, because both belonged to the previous choice.
// It returns false when the version is stale or a dry-run is running for the item.
func (r *TicketRepo) UpdateExecutionPlanChoice(ctx context.Context, id uint64, version int, mode string, parameters []byte, preset string) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans
		    SET mode = ?, parameters = ?, preset = ?, source = ?, status = 'needs_confirm',
		        dry_run_at = NULL, dry_run_result = NULL, confirmed_by = NULL, confirmed_at = NULL, version = version + 1
		  WHERE id = ? AND version = ? AND status <> 'confirming'`,
		mode, nullableJSON(parameters), preset, model.TicketExecutionPlanSourceManual, id, version)
	if err != nil {
		return false, fmt.Errorf("update ticket execution plan choice: %w", err)
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

// ConfirmExecutionPlanNative confirms a native item; no dry-run is involved. confirmedBy is nil when the
// platform confirms on its own (automatic execution).
func (r *TicketRepo) ConfirmExecutionPlanNative(ctx context.Context, id uint64, version int, confirmedBy *uint64) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans
		    SET status = 'confirmed', confirmed_by = ?, confirmed_at = NOW(3), version = version + 1
		  WHERE id = ? AND version = ? AND status = 'needs_confirm' AND mode = 'native'`, confirmedBy, id, version)
	if err != nil {
		return false, fmt.Errorf("confirm native ticket execution plan: %w", err)
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

// StartExecutionPlanDryRun moves an external tool item to confirming so only one dry-run runs for it.
func (r *TicketRepo) StartExecutionPlanDryRun(ctx context.Context, id uint64, version int) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans SET status = 'confirming', version = version + 1
		  WHERE id = ? AND version = ? AND status = 'needs_confirm' AND mode IN ('gh-ost', 'pt-osc')`, id, version)
	if err != nil {
		return false, fmt.Errorf("start ticket execution plan dry-run: %w", err)
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

// FinishExecutionPlanDryRun records the outcome of a dry-run. confirmedBy is nil when the item was not
// confirmed (the dry-run failed) or when the platform confirmed it without a person.
func (r *TicketRepo) FinishExecutionPlanDryRun(ctx context.Context, id uint64, status, mode string, parameters, dryRunResult []byte, confirmedBy *uint64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans
		    SET status = ?, mode = ?, parameters = ?, dry_run_at = NOW(3), dry_run_result = ?,
		        confirmed_by = ?, confirmed_at = IF(? = 'confirmed', NOW(3), NULL), version = version + 1
		  WHERE id = ? AND status = 'confirming'`,
		status, mode, nullableJSON(parameters), nullableJSON(dryRunResult), confirmedBy, status, id)
	if err != nil {
		return fmt.Errorf("finish ticket execution plan dry-run: %w", err)
	}
	return nil
}

// ResetStaleExecutionPlanDryRuns returns items stuck in confirming (the app restarted during a dry-run)
// to needs_confirm so they can be confirmed again.
func (r *TicketRepo) ResetStaleExecutionPlanDryRuns(ctx context.Context, ticketID uint64, olderThanSeconds int) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans SET status = 'needs_confirm', version = version + 1
		  WHERE ticket_id = ? AND status = 'confirming' AND updated_at < NOW(3) - INTERVAL ? SECOND`, ticketID, olderThanSeconds)
	if err != nil {
		return fmt.Errorf("reset stale ticket execution plan dry-runs: %w", err)
	}
	return nil
}

// ExpireExecutionPlanDryRuns moves confirmed external tool items whose dry-run is too old back to
// needs_confirm, so confirming the plan again re-runs the dry-run.
func (r *TicketRepo) ExpireExecutionPlanDryRuns(ctx context.Context, ticketID uint64, olderThanSeconds int) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE ticket_execution_plans
		    SET status = 'needs_confirm', confirmed_by = NULL, confirmed_at = NULL, version = version + 1
		  WHERE ticket_id = ? AND status = 'confirmed' AND mode IN ('gh-ost', 'pt-osc')
		    AND (dry_run_at IS NULL OR dry_run_at < NOW(3) - INTERVAL ? SECOND)`, ticketID, olderThanSeconds)
	if err != nil {
		return fmt.Errorf("expire ticket execution plan dry-runs: %w", err)
	}
	return nil
}
