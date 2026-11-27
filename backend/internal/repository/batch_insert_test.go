package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

func newBatchTestTx(t *testing.T) (*sqlx.Tx, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mock.ExpectBegin()
	tx, err := sqlx.NewDb(db, "sqlmock").Beginx()
	if err != nil {
		t.Fatal(err)
	}
	return tx, mock
}

func rowsPattern(table, row string, n int) string {
	return `INSERT INTO ` + table + ` .*VALUES ` + row + strings.Repeat(`, `+row, n-1) + `$`
}

// 工單語句可能很長：一批累積超過 16 MB 就先送出，避免單一 INSERT 超過 max_allowed_packet；
// 單列本身超過上限時仍自成一批送出，不會卡住或漏寫。批次只影響怎麼切，不限制寫入列數。
func TestInsertRowsInBatchesSplitsByBytes(t *testing.T) {
	tx, mock := newBatchTestTx(t)
	big := strings.Repeat("x", 7<<20)
	huge := strings.Repeat("y", 20<<20)
	rows := []string{big, big, big, huge, "small"}
	row := `\(\?, \?\)`
	mock.ExpectExec(rowsPattern("t", row, 2)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(rowsPattern("t", row, 1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(rowsPattern("t", row, 1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(rowsPattern("t", row, 1)).WillReturnResult(sqlmock.NewResult(0, 1))

	err := insertRowsInBatches(context.Background(), tx, "INSERT INTO t (a, b) VALUES ", placeholderRow(2), len(rows), func(i int) []any {
		return []any{i, rows[i]}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 建立待執行語句：一張工單的所有語句一次寫入，status 固定 pending。
func TestEnsureExecutionsInsertsAllStatementsInOneBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM ticket_executions WHERE ticket_id = ? FOR UPDATE")).WithArgs(uint64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	mock.ExpectExec(rowsPattern("ticket_executions", `\(\?, \?, \?, 'pending', NULL\)`, 3)).
		WithArgs(uint64(9), 1, "a", uint64(9), 2, "b", uint64(9), 3, "c").WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	err = repo.EnsureExecutions(context.Background(), 9, []model.TicketExecution{{Seq: 1, SQLStmt: "a"}, {Seq: 2, SQLStmt: "b"}, {Seq: 3, SQLStmt: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 帳號掃描：權限快照超過 1,000 筆時分批寫入（prod 單一連線約 600 筆）。
func TestReplaceAccountSnapshotsBatchesGrants(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	grants := make([]model.DBAccountGrantSnapshot, 1200)
	accountRow := `\(\?(, \?){15}\)`
	grantRow := `\(\?(, \?){11}\)`

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM db_account_grant_snapshots WHERE db_connection_id = ?")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM db_account_snapshots WHERE db_connection_id = ?")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(rowsPattern("db_account_snapshots", accountRow, 2)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(rowsPattern("db_account_grant_snapshots", grantRow, 1000)).WillReturnResult(sqlmock.NewResult(0, 1000))
	mock.ExpectExec(rowsPattern("db_account_grant_snapshots", grantRow, 200)).WillReturnResult(sqlmock.NewResult(0, 200))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO db_account_snapshot_statuses")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = repo.ReplaceAccountSnapshots(context.Background(), 3, time.Now(), make([]model.DBAccountSnapshot, 2), grants)
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
