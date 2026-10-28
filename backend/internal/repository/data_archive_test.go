package repository

import (
	"context"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
)

func newDataArchiveRepoTest(t *testing.T) (*DataArchiveRepo, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewDataArchiveRepo(sqlx.NewDb(db, "sqlmock")), mock
}

// The unique keys are the only guard against two tasks sharing a destination
// and two runs sharing a source; their violations must surface as these errors
// so the API can answer 409 instead of 500. Real-database behaviour is covered
// by data_archive_integration_test.go.
func TestDataArchiveDuplicateKeysMapToDomainErrors(t *testing.T) {
	repo, mock := newDataArchiveRepoTest(t)
	duplicate := &mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry"}
	mock.ExpectExec("INSERT INTO data_archive_tasks").WillReturnError(duplicate)
	if _, err := repo.CreateTask(context.Background(), moveTaskInputForUnit()); !errors.Is(err, ErrDataArchiveDestOwned) {
		t.Fatalf("create task err=%v", err)
	}
	mock.ExpectExec("INSERT INTO data_archive_runs").WillReturnError(duplicate)
	if _, err := repo.CreateRun(context.Background(), DataArchiveRunInput{TaskID: 1, TriggerType: "manual", Snapshot: []byte(`{}`), SourceKey: "1:app.orders"}); !errors.Is(err, ErrDataArchiveSourceBusy) {
		t.Fatalf("create run err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDataArchiveFinishRunRejectsNonTerminalStatus(t *testing.T) {
	repo, _ := newDataArchiveRepoTest(t)
	for _, status := range []string{"queued", "running", "stop_requested", "interrupted", "skipped", ""} {
		if _, err := repo.FinishRun(context.Background(), 1, DataArchiveRunResult{Status: status}); err == nil {
			t.Fatalf("status %q accepted", status)
		}
	}
}

func TestDataArchiveTableKeyIsCaseInsensitive(t *testing.T) {
	if DataArchiveTableKey(3, "Archive", "Orders") != DataArchiveTableKey(3, "archive", "orders") {
		t.Fatal("table key differs by case; MySQL table names are case-insensitive on Aurora")
	}
}

func moveTaskInputForUnit() DataArchiveTaskInput {
	connection, database, table := uint64(1), "archive", "orders"
	return DataArchiveTaskInput{Name: "a", Mode: "move_same_instance", SourceConnectionID: 1, SourceDatabase: "app", SourceTable: "orders",
		DestConnectionID: &connection, DestDatabase: &database, DestTable: &table, WhereClause: "`status`=5", ToolOptions: []byte(`{}`),
		ScheduleType: "once", Timezone: "UTC", SourceSchemaSHA256: "s", ActorID: 7}
}
