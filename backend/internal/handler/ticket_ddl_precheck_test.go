package handler

import (
	"context"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

var (
	precheckPSQuery         = regexp.QuoteMeta("SELECT @@performance_schema")
	precheckInstrumentQuery = regexp.QuoteMeta("SELECT ENABLED FROM performance_schema.setup_instruments")
	precheckHoldersQuery    = regexp.QuoteMeta("FROM performance_schema.metadata_locks ml")
	precheckLongTrxQuery    = regexp.QuoteMeta("FROM information_schema.innodb_trx trx")
)

func precheckHolderColumns() []string {
	return []string{"PROCESSLIST_ID", "user", "host", "command", "time", "info", "OBJECT_SCHEMA", "OBJECT_NAME", "LOCK_TYPE", "LOCK_STATUS"}
}

func precheckLongTrxColumns() []string {
	return []string{"trx_mysql_thread_id", "age", "state", "user", "host", "db", "command", "time", "info"}
}

// The incident case: an uncommitted transaction holds a shared MDL on the target table. The executor
// must be warned with who holds it, so they can wait or kill it instead of queueing the hot table.
func TestRunDDLPrecheckWarnsOnTargetTableLockHolderAndLongTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckPSQuery).WillReturnRows(sqlmock.NewRows([]string{"ps"}).AddRow(1))
	mock.ExpectQuery(precheckInstrumentQuery).WillReturnRows(sqlmock.NewRows([]string{"ENABLED"}).AddRow("YES"))
	mock.ExpectQuery(precheckHoldersQuery).
		WithArgs("app", "t_order", ddlPrecheckRowLimit).
		WillReturnRows(sqlmock.NewRows(precheckHolderColumns()).AddRow(uint64(42), "app_rw", "10.0.0.1:5555", "Sleep", int64(8), "", "app", "t_order", "SHARED_WRITE", "GRANTED"))
	mock.ExpectQuery(precheckLongTrxQuery).
		WithArgs(3, ddlPrecheckRowLimit).
		WillReturnRows(sqlmock.NewRows(precheckLongTrxColumns()).AddRow(uint64(42), int64(9), "RUNNING", "app_rw", "10.0.0.1:5555", "app", "Sleep", int64(8), ""))

	result := runDDLPrecheck(context.Background(), db, "mysql", []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, false, 3)

	if result.Status != ddlPrecheckStatusWarning {
		t.Fatalf("status = %q, want warning", result.Status)
	}
	if len(result.LockHolders) != 1 || result.LockHolders[0].ThreadID != 42 || result.LockHolders[0].LockStatus != "GRANTED" {
		t.Fatalf("lock holders = %+v", result.LockHolders)
	}
	if len(result.LongTransactions) != 1 || result.LongTransactions[0].AgeSeconds != 9 {
		t.Fatalf("long transactions = %+v", result.LongTransactions)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// With performance_schema off, metadata_locks is silently empty. Reporting that as "clear" would tell
// the executor the table is safe when nothing was checked, so it must surface as unavailable.
func TestRunDDLPrecheckDoesNotReportClearWhenPerformanceSchemaDisabled(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckPSQuery).WillReturnRows(sqlmock.NewRows([]string{"ps"}).AddRow(0))
	mock.ExpectQuery(precheckLongTrxQuery).WillReturnRows(sqlmock.NewRows(precheckLongTrxColumns()))

	result := runDDLPrecheck(context.Background(), db, "mysql", []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, false, 3)

	if result.Status != ddlPrecheckStatusUnavailable {
		t.Fatalf("status = %q, want unavailable", result.Status)
	}
	if len(result.Unavailable) != 1 || result.Unavailable[0].Reason != ddlPrecheckReasonPerformanceSchemaOff {
		t.Fatalf("unavailable = %+v", result.Unavailable)
	}
}

func TestRunDDLPrecheckReportsMDLInstrumentDisabled(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckPSQuery).WillReturnRows(sqlmock.NewRows([]string{"ps"}).AddRow(1))
	mock.ExpectQuery(precheckInstrumentQuery).WillReturnRows(sqlmock.NewRows([]string{"ENABLED"}).AddRow("NO"))
	mock.ExpectQuery(precheckLongTrxQuery).WillReturnRows(sqlmock.NewRows(precheckLongTrxColumns()))

	result := runDDLPrecheck(context.Background(), db, "mysql", []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, false, 3)

	if result.Status != ddlPrecheckStatusUnavailable || result.Unavailable[0].Reason != ddlPrecheckReasonMDLInstrumentOff {
		t.Fatalf("result = %+v, want mdl_instrument_disabled", result)
	}
}

// A missing PROCESS grant must be reported as a permission problem (so the DBA knows what to grant),
// while a lock holder found by the other check still produces a warning.
func TestRunDDLPrecheckMapsMissingPrivilegeAndKeepsWarning(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckPSQuery).WillReturnRows(sqlmock.NewRows([]string{"ps"}).AddRow(1))
	mock.ExpectQuery(precheckInstrumentQuery).WillReturnRows(sqlmock.NewRows([]string{"ENABLED"}).AddRow("YES"))
	mock.ExpectQuery(precheckHoldersQuery).
		WillReturnRows(sqlmock.NewRows(precheckHolderColumns()).AddRow(uint64(7), "app", "h", "Query", int64(30), "SELECT SLEEP(60) FROM t_order", "app", "t_order", "SHARED_READ", "GRANTED"))
	mock.ExpectQuery(precheckLongTrxQuery).WillReturnError(&mysql.MySQLError{Number: 1227, Message: "Access denied; you need (at least one of) the PROCESS privilege(s) for this operation"})

	result := runDDLPrecheck(context.Background(), db, "mysql", []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, false, 3)

	if result.Status != ddlPrecheckStatusWarning {
		t.Fatalf("status = %q, want warning", result.Status)
	}
	if len(result.Unavailable) != 1 || result.Unavailable[0].Check != ddlPrecheckCheckLongTransactions || result.Unavailable[0].Reason != ddlPrecheckReasonPermissionDenied {
		t.Fatalf("unavailable = %+v", result.Unavailable)
	}
}

func TestRunDDLPrecheckMariaDBSkipsMetadataLockCheck(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckLongTrxQuery).WillReturnRows(sqlmock.NewRows(precheckLongTrxColumns()))

	result := runDDLPrecheck(context.Background(), db, "mariadb", []ddlPrecheckTable{{Database: "app", Table: "t"}}, false, 3)

	if result.Status != ddlPrecheckStatusUnavailable || result.Unavailable[0].Reason != ddlPrecheckReasonUnsupportedDBType {
		t.Fatalf("result = %+v, want unsupported_db_type", result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestRunDDLPrecheckClearWhenNothingFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(precheckPSQuery).WillReturnRows(sqlmock.NewRows([]string{"ps"}).AddRow(1))
	mock.ExpectQuery(precheckInstrumentQuery).WillReturnRows(sqlmock.NewRows([]string{"ENABLED"}).AddRow("YES"))
	mock.ExpectQuery(precheckHoldersQuery).WillReturnRows(sqlmock.NewRows(precheckHolderColumns()))
	mock.ExpectQuery(precheckLongTrxQuery).WillReturnRows(sqlmock.NewRows(precheckLongTrxColumns()))

	result := runDDLPrecheck(context.Background(), db, "mysql", []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, false, 3)

	if result.Status != ddlPrecheckStatusClear || len(result.Unavailable) != 0 {
		t.Fatalf("result = %+v, want clear", result)
	}
}

// The lock check is only as good as its table list: index DDL, schema-qualified names and duplicates
// must resolve to the real target, and an unparseable statement must mark the check as incomplete.
func TestDDLPrecheckTargetTables(t *testing.T) {
	tables, unresolved := ddlPrecheckTargetTables([]string{
		"ALTER TABLE t_order ADD COLUMN c INT",
		"CREATE INDEX idx_a ON t_order (a)",
		"ALTER TABLE other_db.t_fill ADD COLUMN c INT",
		"DROP INDEX idx_b ON t_position",
	}, "app")
	if unresolved {
		t.Fatal("unresolved = true, want false")
	}
	want := []ddlPrecheckTable{{"app", "t_order"}, {"other_db", "t_fill"}, {"app", "t_position"}}
	if len(tables) != len(want) {
		t.Fatalf("tables = %+v, want %+v", tables, want)
	}
	for i := range want {
		if tables[i] != want[i] {
			t.Fatalf("tables[%d] = %+v, want %+v", i, tables[i], want[i])
		}
	}

	if _, unresolved := ddlPrecheckTargetTables([]string{"ALTER TABLE t_order ADD COLUMN c INT", "THIS IS NOT SQL"}, "app"); !unresolved {
		t.Fatal("unparseable statement must mark target tables as unresolved")
	}
}
