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
