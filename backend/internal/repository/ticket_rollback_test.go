package repository

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// Production went down twice (out of memory) because listing a ticket's rollback records read every
// statement's rollback SQL: megabytes each, hundreds per ticket, on every refresh of the ticket page. The
// list must never ask the database for that column; only the call for chosen records may.
func TestTicketRollbackListDoesNotReadTheRollbackSQL(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if !regexp.MustCompile(expected).MatchString(actual) {
			t.Fatalf("unexpected query: %s", actual)
		}
		return nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewTicketRollbackRepo(sqlx.NewDb(db, "sqlmock"), make([]byte, 32))

	// No "SELECT *", no rollback_sql_encrypted: the size and hash columns are fine.
	mock.ExpectQuery(`^SELECT id, ticket_id,(?:[^*])*rollback_sql_sha256, rollback_sql_bytes,(?:[^*])*FROM ticket_execution_rollbacks WHERE ticket_id = \?`).WithArgs(uint64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_id", "execution_id", "seq", "status", "rollback_sql_bytes"}).AddRow(1, 9, 5, 1, "generated", 6600000))
	items, err := repo.ListByTicket(context.Background(), 9)
	if err != nil || len(items) != 1 || items[0].RollbackSQLEncrypted != nil || items[0].RollbackSQLBytes == nil || *items[0].RollbackSQLBytes != 6600000 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	if regexp.MustCompile(`rollback_sql_encrypted`).MatchString(ticketRollbackSummaryColumns) {
		t.Fatal("the summary columns must not include rollback_sql_encrypted")
	}

	// The SQL is read only for the records named, and only within the ticket.
	mock.ExpectQuery(`^SELECT \* FROM ticket_execution_rollbacks WHERE ticket_id = \? AND id IN \(\?, \?\)`).WithArgs(uint64(9), uint64(1), uint64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_id", "rollback_sql_encrypted"}).AddRow(1, 9, []byte("x")))
	chosen, err := repo.ListWithSQLByIDs(context.Background(), 9, []uint64{1, 2})
	if err != nil || len(chosen) != 1 || string(chosen[0].RollbackSQLEncrypted) != "x" {
		t.Fatalf("chosen=%+v err=%v", chosen, err)
	}
	if none, err := repo.ListWithSQLByIDs(context.Background(), 9, nil); err != nil || len(none) != 0 {
		t.Fatalf("no ids: %+v %v", none, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
