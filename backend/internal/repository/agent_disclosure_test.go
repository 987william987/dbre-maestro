package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// An overdue recall is reported once. With several app replicas running the check, the row is claimed by
// whichever replica's UPDATE lands first; the others must not report it again.
func TestAgentDisclosureClaimOverdueReturnsEachOnce(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewAgentDisclosureRepo(sqlx.NewDb(db, "mysql"))
	now := time.Now().UTC()

	columns := []string{"id", "agent_id", "requester_id", "kind", "sensitive_columns", "chat_id", "message_id", "recall_due_at", "created_at"}
	mock.ExpectQuery(regexp.QuoteMeta("recalled_at IS NULL AND overdue_logged_at IS NULL AND recall_due_at < ?")).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(1, 50, 7, "query", 1, "oc_1", "om_1", now.Add(-time.Hour), now.Add(-2*time.Hour)).
			AddRow(2, 50, 8, "export", 0, "oc_2", "om_2", now.Add(-time.Minute), now.Add(-time.Hour)))
	mock.ExpectExec("UPDATE agent_disclosures SET overdue_logged_at").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE agent_disclosures SET overdue_logged_at").WillReturnResult(sqlmock.NewResult(0, 0)) // another replica got it

	claimed, err := repo.ClaimOverdue(context.Background(), now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != 1 {
		t.Fatalf("claimed = %+v, want only the row this call marked", claimed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Reporting a recall twice records it once: the second report must not move the time it was recalled.
func TestAgentDisclosureMarkRecalledOnlyOnce(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewAgentDisclosureRepo(sqlx.NewDb(db, "mysql"))
	mock.ExpectExec(regexp.QuoteMeta("WHERE id = ? AND agent_id = ? AND recalled_at IS NULL")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("WHERE id = ? AND agent_id = ? AND recalled_at IS NULL")).WillReturnResult(sqlmock.NewResult(0, 0))

	first, _ := repo.MarkRecalled(context.Background(), 1, 50, time.Now())
	second, _ := repo.MarkRecalled(context.Background(), 1, 50, time.Now())
	if !first || second {
		t.Fatalf("recorded = %v then %v, want true then false", first, second)
	}
}
