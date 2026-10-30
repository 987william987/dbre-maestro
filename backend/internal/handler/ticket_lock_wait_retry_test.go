package handler

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/go-sql-driver/mysql"
)

// Only MySQL 1205 marks a statement as safely retryable; any other failure keeps the original
// "failure fails the ticket" rule, so misclassifying it would let executors re-run broken DDL.
func TestIsMySQLLockWaitTimeoutOnlyMatches1205(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"lock wait timeout", &mysql.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded"}, true},
		{"wrapped lock wait timeout", fmt.Errorf("exec: %w", &mysql.MySQLError{Number: 1205}), true},
		{"duplicate column", &mysql.MySQLError{Number: 1060}, false},
		{"deadlock", &mysql.MySQLError{Number: 1213}, false},
		{"connection error", errors.New("invalid connection"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := isMySQLLockWaitTimeout(tc.err); got != tc.want {
			t.Fatalf("%s: isMySQLLockWaitTimeout() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The retry entry point must stay closed for DML, change plan tickets and finished tickets; these
// paths are outside the native DDL lock wait scope and reopening them would break their state rules.
func TestCanRetryTicketLockWaitRejectsOutOfScopeTickets(t *testing.T) {
	planItemID := uint64(9)
	cases := []struct {
		name   string
		ticket *model.Ticket
	}{
		{"nil ticket", nil},
		{"dml ticket", &model.Ticket{TicketType: model.TicketTypeDML, Status: model.TicketStatusFailed}},
		{"change plan ticket", &model.Ticket{TicketType: model.TicketTypeDDL, Status: model.TicketStatusFailed, SourceChangePlanItemID: &planItemID}},
		{"completed ticket", &model.Ticket{TicketType: model.TicketTypeDDL, Status: model.TicketStatusCompleted}},
		{"stopped ticket", &model.Ticket{TicketType: model.TicketTypeDDL, Status: model.TicketStatusStopped}},
		{"pending execution ticket", &model.Ticket{TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}},
	}
	h := &TicketHandler{}
	for _, tc := range cases {
		allowed, err := h.canRetryTicketLockWait(context.Background(), tc.ticket, 1)
		if err != nil || allowed {
			t.Fatalf("%s: canRetryTicketLockWait() = %v, %v; want false, nil", tc.name, allowed, err)
		}
	}
}

// Without settings the platform must still apply the documented defaults rather than MySQL's one-year
// lock_wait_timeout, which is what let the 2026-10-28 incident block a hot table.
func TestDDLNativeLockWaitSettingsFallBackToDefaults(t *testing.T) {
	h := &TicketHandler{}
	if got := h.ddlNativeLockWaitTimeoutSeconds(context.Background()); got != model.DefaultDDLNativeLockWaitTimeoutSeconds {
		t.Fatalf("timeout = %d, want %d", got, model.DefaultDDLNativeLockWaitTimeoutSeconds)
	}
	if got := h.ddlNativeLockWaitMaxRetries(context.Background()); got != model.DefaultDDLNativeLockWaitMaxRetries {
		t.Fatalf("max retries = %d, want %d", got, model.DefaultDDLNativeLockWaitMaxRetries)
	}
}
