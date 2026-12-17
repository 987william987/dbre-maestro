package handler

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
)

func TestBuildDashboardOperationTrendFillsMissingUTCDays(t *testing.T) {
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 3)

	trend := buildDashboardOperationTrend(start, end, []repository.PlatformOperationDailyCount{
		{Date: "2026-09-01", Type: string(model.TicketTypeDDL), Count: 2},
		{Date: "2026-09-01", Type: "query", Count: 9},
		{Date: "2026-09-03", Type: string(model.TicketTypeSensitiveQueryAccess), Count: 1},
	})

	if trend.Timezone != "UTC" || trend.StartDate != "2026-09-01" || trend.EndDate != "2026-09-03" {
		t.Fatalf("unexpected trend metadata: %#v", trend)
	}
	if len(trend.Points) != 3 {
		t.Fatalf("len(points) = %d, want 3", len(trend.Points))
	}
	if trend.Points[0].DDL != 2 || trend.Points[0].Query != 9 {
		t.Fatalf("first point = %#v", trend.Points[0])
	}
	if trend.Points[1] != (dashboardOperationTrendPoint{Date: "2026-09-02"}) {
		t.Fatalf("missing day was not zero-filled: %#v", trend.Points[1])
	}
	if trend.Points[2].SensitiveQueryAccess != 1 {
		t.Fatalf("last point = %#v", trend.Points[2])
	}
}

func TestBuildDashboardTicketSummaryDoesNotCountApprovedAsActive(t *testing.T) {
	summary := buildDashboardTicketSummary(&repository.TicketDashboardSummary{
		Total: 6,
		ByStatus: []repository.WorkflowDashboardCount{
			{Key: "approved", Count: 4},
			{Key: "failed", Count: 2},
		},
	})

	if summary.Active != 0 {
		t.Fatalf("Active = %d, want 0 because approved tickets can be terminal for access/export flows", summary.Active)
	}
	if summary.Failed != 2 {
		t.Fatalf("Failed = %d, want 2", summary.Failed)
	}
}

func TestBuildDashboardTicketSummaryCountsOnlyOpenWorkflowStatusesAsActive(t *testing.T) {
	summary := buildDashboardTicketSummary(&repository.TicketDashboardSummary{
		Total: 5,
		ByStatus: []repository.WorkflowDashboardCount{
			{Key: "pending_review", Count: 1},
			{Key: "pending_execution", Count: 1},
			{Key: "executing", Count: 1},
			{Key: "needs_admin_attention", Count: 1},
			{Key: "completed", Count: 1},
		},
	})

	if summary.Active != 4 {
		t.Fatalf("Active = %d, want 4", summary.Active)
	}
	if summary.Completed != 1 {
		t.Fatalf("Completed = %d, want 1", summary.Completed)
	}
}

// The dashboard shows five ticket lists. Labelling each ticket with its own
// queries cost ~140 round trips per page load; a list must be labelled with
// one query for connections and one for users, however many tickets it has.
func TestBuildTicketResponsesLabelsAListInTwoQueries(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	sqlxDB := sqlx.NewDb(db, "sqlmock")
	h := &TicketHandler{dbConns: repository.NewDBConnectionRepo(sqlxDB, nil), users: repository.NewUserRepo(sqlxDB)}

	connA, connDeleted, connMissing := uint64(10), uint64(11), uint64(12)
	reviewer, executor, revoker := uint64(2), uint64(3), uint64(99)
	tickets := []model.Ticket{
		{ID: 1, SubmitterID: 1, DBConnectionID: &connA, ReviewerID: &reviewer},
		{ID: 2, SubmitterID: 1, DBConnectionID: &connDeleted, ExecutorID: &executor},
		{ID: 3, SubmitterID: 2, DBConnectionID: &connMissing, RevokedBy: &revoker},
		{ID: 4, SubmitterID: 3},
	}

	mock.ExpectQuery(`SELECT id, name, db_type FROM db_connections WHERE id IN \(\?, \?, \?\)`).
		WithArgs(connA, connDeleted, connMissing).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "db_type"}).
			AddRow(connA, "orders", "mysql").
			AddRow(connDeleted, "retired", "postgres"))
	mock.ExpectQuery(`SELECT \* FROM users WHERE id IN \(\?, \?, \?, \?\)`).
		WithArgs(uint64(1), uint64(2), uint64(3), uint64(99)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "username"}).
			AddRow(1, "alice").AddRow(2, "bob").AddRow(3, "carol"))

	got, err := h.buildTicketResponses(context.Background(), tickets)
	if err != nil {
		t.Fatalf("buildTicketResponses: %v", err)
	}
	if len(got) != len(tickets) {
		t.Fatalf("len = %d, want %d", len(got), len(tickets))
	}
	if got[0].DBConnectionName == nil || *got[0].DBConnectionName != "orders" || *got[0].DBConnectionType != "mysql" {
		t.Fatalf("ticket 1 connection = %v/%v", got[0].DBConnectionName, got[0].DBConnectionType)
	}
	if got[0].SubmitterName != "alice" || got[0].ReviewerName == nil || *got[0].ReviewerName != "bob" {
		t.Fatalf("ticket 1 people = %q/%v", got[0].SubmitterName, got[0].ReviewerName)
	}
	// A deleted connection still labels the old tickets that used it.
	if got[1].DBConnectionName == nil || *got[1].DBConnectionName != "retired" || got[1].ExecutorName == nil || *got[1].ExecutorName != "carol" {
		t.Fatalf("ticket 2 = %v/%v", got[1].DBConnectionName, got[1].ExecutorName)
	}
	// Unknown connection: no label. Unknown user: shown as its id, as lookupUsername does.
	if got[2].DBConnectionName != nil || got[2].RevokedByName == nil || *got[2].RevokedByName != "99" {
		t.Fatalf("ticket 3 = %v/%v", got[2].DBConnectionName, got[2].RevokedByName)
	}
	if got[3].DBConnectionName != nil || got[3].SubmitterName != "carol" || got[3].ReviewerName != nil {
		t.Fatalf("ticket 4 = %+v", got[3])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}
