package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/masking"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jmoiron/sqlx"
)

func TestWriteQueryExecutionErrorTimeout(t *testing.T) {
	recorder := httptest.NewRecorder()

	writeQueryExecutionError(recorder, nil, "", context.DeadlineExceeded, "query", defaultQueryTimeout)

	if recorder.Code != http.StatusRequestTimeout {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestTimeout)
	}

	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["error"] != "query timed out after 30s" {
		t.Fatalf("error = %q, want %q", body["error"], "query timed out after 30s")
	}
}

func TestWriteQueryExecutionErrorCanceled(t *testing.T) {
	recorder := httptest.NewRecorder()

	writeQueryExecutionError(recorder, nil, "", context.Canceled, "query", defaultQueryTimeout)

	if recorder.Code != http.StatusRequestTimeout {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestTimeout)
	}

	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["error"] != "query was cancelled" {
		t.Fatalf("error = %q, want %q", body["error"], "query was cancelled")
	}
}

func TestInjectLimitStripsTrailingSemicolon(t *testing.T) {
	got := injectLimit("SELECT * FROM t_user;   ", 200, "mysql")
	want := "SELECT * FROM `t_user` LIMIT 200"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitPreservesExistingLimit(t *testing.T) {
	got := injectLimit("SELECT * FROM t_user LIMIT 10;", 200, "mysql")
	want := "SELECT * FROM `t_user` LIMIT 10"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitSkipsRedis(t *testing.T) {
	got := injectLimit("GET user:1", 200, "redis")
	want := "GET user:1"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestRedisCommandArgsChangedRecordsNormalization(t *testing.T) {
	if redisCommandArgsChanged("ZRANGE leaderboard 0 -1", "ZRANGE", []string{"leaderboard", "0", "199"}) != true {
		t.Fatal("bounded Redis execution must be distinguishable from the original command")
	}
	if redisCommandArgsChanged("GET user:1", "GET", []string{"user:1"}) {
		t.Fatal("unchanged Redis command unexpectedly marked as normalized")
	}
}

func TestRedisCommandForAuditPreservesArgumentBoundaries(t *testing.T) {
	if got := redisCommandForAudit("GET", []string{"user profile"}); got != `GET "user profile"` {
		t.Fatalf("redisCommandForAudit() = %q", got)
	}
}

func TestInjectLimitSkipsShowStatements(t *testing.T) {
	got := injectLimit("SHOW GRANTS FOR dev;", 200, "mysql")
	want := "SHOW GRANTS FOR dev"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitLeavesMultiStatementSQLUntouched(t *testing.T) {
	got := injectLimit("SELECT 1;\nSHOW GRANTS FOR dev;", 200, "mysql")
	want := "SELECT 1;\nSHOW GRANTS FOR dev;"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitSupportsCTESelect(t *testing.T) {
	got := injectLimit("WITH cte AS (SELECT id FROM users) SELECT * FROM cte;", 200, "mysql")
	want := "WITH `cte` AS (SELECT `id` FROM `users`) SELECT * FROM `cte` LIMIT 200"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitPreservesTopLevelLimitForCTESelect(t *testing.T) {
	got := injectLimit("WITH cte AS (SELECT id FROM users LIMIT 5) SELECT * FROM cte LIMIT 10;", 200, "mysql")
	want := "WITH `cte` AS (SELECT `id` FROM `users` LIMIT 5) SELECT * FROM `cte` LIMIT 10"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestInjectLimitLeavesCTEMultiStatementSQLUntouched(t *testing.T) {
	got := injectLimit("WITH cte AS (SELECT 1) SELECT * FROM cte;\nSHOW GRANTS FOR dev;", 200, "mysql")
	want := "WITH cte AS (SELECT 1) SELECT * FROM cte;\nSHOW GRANTS FOR dev;"
	if got != want {
		t.Fatalf("injectLimit() = %q, want %q", got, want)
	}
}

func TestExecuteSQLQueryUsesDatabaseOnPinnedConnection(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectExec("USE `analytics`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT \\* FROM t_user LIMIT 200").
		WillReturnRows(sqlmock.NewRows([]string{"t_user.id"}).AddRow(1))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SELECT * FROM t_user LIMIT 200",
		queryExecutionContext{DatabaseName: "analytics"},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if len(result.Rows) != 1 || len(result.Columns) != 1 {
		t.Fatalf("unexpected result = %#v", result)
	}
	if result.Columns[0] != "id" {
		t.Fatalf("display column = %q, want %q", result.Columns[0], "id")
	}
	if len(result.RawColumns) != 1 || result.RawColumns[0] != "t_user.id" {
		t.Fatalf("raw columns = %#v, want [t_user.id]", result.RawColumns)
	}
	if result.Origins[0].Database != "analytics" {
		t.Fatalf("origin database = %q, want %q", result.Origins[0].Database, "analytics")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestExecuteSQLQueryMetadataStatementsDoNotInferMaskingOrigins(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SHOW DATABASES").
		WillReturnRows(sqlmock.NewRows([]string{"Database"}).AddRow("analytics"))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SHOW DATABASES",
		queryExecutionContext{},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "Database" {
		t.Fatalf("columns = %#v, want [Database]", result.Columns)
	}
	if len(result.Dependencies) != 1 || len(result.Dependencies[0]) != 0 {
		t.Fatalf("dependencies = %#v, want no masking dependencies for metadata statement", result.Dependencies)
	}
	if len(result.Origins) != 1 || result.Origins[0] != (masking.ColumnOrigin{}) {
		t.Fatalf("origins = %#v, want empty origin for metadata statement", result.Origins)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestExecuteSQLQueryRunsMultiStatementsSequentially(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectExec("USE `analytics`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT 1 LIMIT 200").
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectQuery("SELECT \\* FROM t_user LIMIT 200").
		WillReturnRows(sqlmock.NewRows([]string{"t_user.id"}).AddRow(2))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SELECT 1 LIMIT 200; SELECT * FROM t_user LIMIT 200",
		queryExecutionContext{DatabaseName: "analytics"},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if len(result.Rows) != 1 || result.Rows[0][0] != "2" {
		t.Fatalf("unexpected result rows = %#v", result.Rows)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "id" {
		t.Fatalf("unexpected result columns = %#v", result.Columns)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestExecuteSQLQueryPreservesUnsafeIntegersAsStrings(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	const unsafeUserID int64 = 513787965927850241
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT user_id FROM t_account LIMIT 200").
		WillReturnRows(mock.NewRowsWithColumnDefinition(
			mock.NewColumn("user_id").OfType("BIGINT", int64(0)),
		).AddRow(unsafeUserID))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SELECT user_id FROM t_account LIMIT 200",
		queryExecutionContext{},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if got := result.Rows[0][0]; got != "513787965927850241" {
		t.Fatalf("unsafe integer row value = %#v, want exact string", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestExecuteSQLQueryReturnsDisplayCellsAsStringsOrNull(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	createdAt := time.Date(2026, 7, 16, 12, 34, 56, 789000000, time.UTC)
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT mixed_values").
		WillReturnRows(mock.NewRowsWithColumnDefinition(
			mock.NewColumn("id").OfType("BIGINT", int64(0)),
			mock.NewColumn("amount").OfType("DECIMAL", []byte{}),
			mock.NewColumn("active").OfType("BOOLEAN", false),
			mock.NewColumn("created_at").OfType("DATETIME", time.Time{}),
			mock.NewColumn("nullable").OfType("VARCHAR", ""),
		).AddRow(int64(42), []byte("12345678901234567890.123456789"), true, createdAt, nil))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SELECT mixed_values",
		queryExecutionContext{},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	want := []any{"42", "12345678901234567890.123456789", "true", "2026-07-16T12:34:56.789Z", nil}
	for i := range want {
		if result.Rows[0][i] != want[i] {
			t.Fatalf("row[%d] = %#v, want %#v", i, result.Rows[0][i], want[i])
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestExecuteSQLQueryFormatsMySQLBinaryColumnsAsHex(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT binary_values").
		WillReturnRows(mock.NewRowsWithColumnDefinition(
			mock.NewColumn("stark_key").OfType("BINARY", []byte{}),
			mock.NewColumn("verify_calldata").OfType("MEDIUMBLOB", []byte{}),
			mock.NewColumn("label").OfType("VARCHAR", ""),
		).AddRow([]byte{0x00, 0xff, 0x10}, []byte{0xab, 0xcd, 0xef}, []byte("plain text")))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		"SELECT binary_values",
		queryExecutionContext{},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	want := []any{"0x00ff10", "0xabcdef", "plain text"}
	for i := range want {
		if result.Rows[0][i] != want[i] {
			t.Fatalf("row[%d] = %#v, want %#v", i, result.Rows[0][i], want[i])
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestQueryResultCellValuePreservesPostgresNumericPrecision(t *testing.T) {
	numericInt, ok := big.NewInt(0).SetString("12345678901234567890123456789", 10)
	if !ok {
		t.Fatal("parse numeric test integer")
	}
	value := pgtype.Numeric{
		Int:   numericInt,
		Exp:   -9,
		Valid: true,
	}

	if got := queryResultCellValue(value); got != "12345678901234567890.123456789" {
		t.Fatalf("postgres numeric value = %#v, want exact decimal string", got)
	}
}

func TestExecuteSQLQueryResolvesMySQLLineageAfterRowsAreClosed(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectExec("USE `analytics`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT DATE_FORMAT").
		WillReturnRows(sqlmock.NewRows([]string{"time", "fee", "unlockEdge"}).
			AddRow("2026-06-15", "1.479688", "0.986758"))
	mock.ExpectQuery("FROM information_schema\\.COLUMNS").
		WithArgs("analytics", "act_earn_unlock_edge").
		WillReturnRows(sqlmock.NewRows([]string{"COLUMN_NAME"}).
			AddRow("addtime").
			AddRow("fee").
			AddRow("unlock_edge"))

	result, err := executeSQLQuery(
		context.Background(),
		&model.DBConnection{DBType: "mysql"},
		db,
		`SELECT DATE_FORMAT(FROM_UNIXTIME(addtime), '%Y-%m-%d') AS time,
  IFNULL(sum(fee), 0) AS fee,
  IFNULL(sum(unlock_edge), 0) AS unlockEdge
FROM act_earn_unlock_edge
WHERE userid = 759477505764622593
GROUP BY time
ORDER BY time ASC`,
		queryExecutionContext{DatabaseName: "analytics"},
		defaultSQLEditorTimeoutSettings(),
		sqlQueryExecutionOptions{},
	)
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if len(result.Rows) != 1 {
		t.Fatalf("len(result.Rows) = %d, want 1", len(result.Rows))
	}
	if result.RawColumns[1] != "fee" || result.Columns[1] != "fee" {
		t.Fatalf("unexpected result columns = raw:%#v display:%#v", result.RawColumns, result.Columns)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestKillMySQLQueryCallsRDSKillQuery(t *testing.T) {
	killDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer killDB.Close()

	mock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).
		WithArgs(uint64(12345)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	opener := func(context.Context) (*sql.DB, string, func(), error) {
		return killDB, model.DBCredentialRoleReadonly, func() {}, nil
	}
	if err := killMySQLQuery(context.Background(), &model.DBConnection{ID: 7, Name: "aurora-prod"}, 12345, "SELECT COUNT(1) FROM big_table", opener); err != nil {
		t.Fatalf("killMySQLQuery() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

// 客戶端放棄請求（例如 maestro CLI 35 秒逾時）時，DB 端查詢要跟著停；
// 否則 MySQL 會繼續跑到 max_execution_time（180 秒），觸發長事務告警並持續吃 CPU。
func TestExecuteSingleSQLStatementKillsStatementWhenRequestEnds(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT book_contract_id").WillDelayFor(5 * time.Second).
		WillReturnRows(sqlmock.NewRows([]string{"book_contract_id"}).AddRow(1))
	pinned, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	defer pinned.Close()

	killDB, killMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer killDB.Close()
	killMock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).WithArgs(uint64(2992978)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	opener := func(context.Context) (*sql.DB, string, func(), error) {
		return killDB, model.DBCredentialRoleReadonly, func() {}, nil
	}

	registry := newActiveSQLQueryRegistry()
	ctx, clientGaveUp := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, clientGaveUp)
	_, err = executeSingleSQLStatement(ctx, pinned, &model.DBConnection{ID: 12, DBType: "mysql"},
		"SELECT book_contract_id FROM t_order_fill_transaction", queryExecutionContext{}, 2992978,
		sqlQueryExecutionOptions{QueryExecutionID: "q1", UserID: 5, Registry: registry, CancelDBOpener: opener})
	if err == nil {
		t.Fatal("want an error after the client gave up")
	}
	if err := killMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("thread was not killed: %v", err)
	}
	if _, ok := registry.cancelAny("q1"); ok {
		t.Fatal("query is still registered after the request ended")
	}
}

// 只在請求已結束時補 kill：使用者按停止已經 kill 過的不重複 kill，正常完成的查詢不 kill。
func TestKillStatementAfterRequestEnded(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	query := activeSQLQuery{UserID: 5, ConnectionID: 12, DBType: "mysql", MySQLThreadID: 2992978}

	tests := []struct {
		name        string
		ctx         context.Context
		queryID     string
		register    bool
		userStopped bool
		wantKill    bool
	}{
		{name: "client gave up kills thread", ctx: canceled, queryID: "q1", register: true, wantKill: true},
		{name: "app timeout kills thread", ctx: expired, queryID: "q1", register: true, wantKill: true},
		{name: "without query execution id still kills thread", ctx: canceled, wantKill: true},
		{name: "user stop already killed it", ctx: canceled, queryID: "q1", register: true, userStopped: true, wantKill: false},
		{name: "request still alive is not killed", ctx: context.Background(), queryID: "q1", register: true, wantKill: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := newActiveSQLQueryRegistry()
			if tt.register {
				registry.register(tt.queryID, query)
			}
			if tt.userStopped {
				registry.cancel(tt.queryID, query.UserID)
			}
			var killed int
			killStatementAfterRequestEnded(tt.ctx, registry, tt.queryID, query, func(context.Context, activeSQLQuery) error {
				killed++
				return nil
			})
			if want := map[bool]int{true: 1, false: 0}[tt.wantKill]; killed != want {
				t.Fatalf("killed %d times, want %d", killed, want)
			}
		})
	}
}

func TestKillMySQLQueryFallsBackToRDSKill(t *testing.T) {
	killDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer killDB.Close()

	mock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).
		WithArgs(uint64(12345)).
		WillReturnError(fmt.Errorf("execute denied"))
	mock.ExpectExec(`CALL mysql\.rds_kill\(\?\)`).
		WithArgs(uint64(12345)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	opener := func(context.Context) (*sql.DB, string, func(), error) {
		return killDB, model.DBCredentialRoleReadonly, func() {}, nil
	}
	if err := killMySQLQuery(context.Background(), &model.DBConnection{ID: 7, Name: "aurora-prod"}, 12345, "SELECT COUNT(1) FROM big_table", opener); err != nil {
		t.Fatalf("killMySQLQuery() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestKillMySQLQueryFallsBackToKillQuery(t *testing.T) {
	killDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer killDB.Close()

	mock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).
		WithArgs(uint64(12345)).
		WillReturnError(fmt.Errorf("routine does not exist"))
	mock.ExpectExec(`CALL mysql\.rds_kill\(\?\)`).
		WithArgs(uint64(12345)).
		WillReturnError(fmt.Errorf("routine does not exist"))
	mock.ExpectExec(`KILL QUERY 12345`).
		WillReturnResult(sqlmock.NewResult(0, 0))

	opener := func(context.Context) (*sql.DB, string, func(), error) {
		return killDB, model.DBCredentialRoleReadonly, func() {}, nil
	}
	if err := killMySQLQuery(context.Background(), &model.DBConnection{ID: 7, Name: "mysql-prod"}, 12345, "SELECT COUNT(1) FROM big_table", opener); err != nil {
		t.Fatalf("killMySQLQuery() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

// A thread that already ended (e.g. max_execution_time fired before the admin timeout kill) is not a
// kill failure: stop retrying other kill methods and report success instead of logging failures.
func TestKillMySQLQueryTreatsUnknownThreadAsEnded(t *testing.T) {
	unknownThread := &mysqlDriver.MySQLError{Number: 1094, Message: "Unknown thread id: 12345"}
	missingRoutine := &mysqlDriver.MySQLError{Number: 1305, Message: "PROCEDURE mysql.rds_kill_query does not exist"}
	tests := []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{name: "rds", expect: func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).WithArgs(uint64(12345)).WillReturnError(unknownThread)
		}},
		{name: "self-managed mysql", expect: func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(`CALL mysql\.rds_kill_query\(\?\)`).WithArgs(uint64(12345)).WillReturnError(missingRoutine)
			mock.ExpectExec(`CALL mysql\.rds_kill\(\?\)`).WithArgs(uint64(12345)).WillReturnError(missingRoutine)
			mock.ExpectExec(`KILL QUERY 12345`).WillReturnError(unknownThread)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			killDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer killDB.Close()
			tt.expect(mock)
			opener := func(context.Context) (*sql.DB, string, func(), error) {
				return killDB, model.DBCredentialRoleReadwrite, func() {}, nil
			}
			if err := killMySQLQuery(context.Background(), &model.DBConnection{ID: 12, Name: "mysql-nonprod"}, 12345, "SELECT * FROM t_order", opener); err != nil {
				t.Fatalf("killMySQLQuery() error = %v, want nil for an already-ended thread", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sql expectations: %v", err)
			}
		})
	}
}

func TestCancelPostgresQueryCallsPgCancelBackend(t *testing.T) {
	cancelDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer cancelDB.Close()

	mock.ExpectQuery(`SELECT pg_cancel_backend\(\$1\)`).
		WithArgs(uint64(4567)).
		WillReturnRows(sqlmock.NewRows([]string{"pg_cancel_backend"}).AddRow(true))

	opener := func(context.Context) (*sql.DB, string, func(), error) {
		return cancelDB, model.DBCredentialRoleReadonly, func() {}, nil
	}
	if err := cancelPostgresQuery(context.Background(), &model.DBConnection{ID: 8, Name: "pg-prod"}, 4567, "SELECT pg_sleep(60)", opener); err != nil {
		t.Fatalf("cancelPostgresQuery() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestActiveSQLQueryRegistryMarksPendingCancel(t *testing.T) {
	registry := newActiveSQLQueryRegistry()

	if query, ok := registry.cancel("query-1", 42); ok {
		t.Fatalf("cancel before register returned active query: %#v", query)
	}

	canceled := registry.register("query-1", activeSQLQuery{
		UserID:        42,
		ConnectionID:  7,
		MySQLThreadID: 12345,
		Statement:     "SELECT COUNT(1) FROM big_table",
		Conn:          &model.DBConnection{ID: 7, Name: "aurora-prod"},
		RegisteredAt:  time.Now(),
	})
	if !canceled {
		t.Fatal("register should observe pending cancel")
	}
}

func TestActiveSQLQueryRegistryCancelReturnsActiveQuery(t *testing.T) {
	registry := newActiveSQLQueryRegistry()
	canceled := false
	queryID := "query-1"
	if wasPending := registry.register(queryID, activeSQLQuery{
		UserID:        42,
		ConnectionID:  7,
		MySQLThreadID: 12345,
		Statement:     "SELECT COUNT(1) FROM big_table",
		Conn:          &model.DBConnection{ID: 7, Name: "aurora-prod"},
		Cancel:        func() { canceled = true },
		RegisteredAt:  time.Now(),
	}); wasPending {
		t.Fatal("register should not report pending cancel")
	}

	query, ok := registry.cancel(queryID, 42)
	if !ok {
		t.Fatal("cancel should return active query")
	}
	if query.MySQLThreadID != 12345 {
		t.Fatalf("thread id = %d, want 12345", query.MySQLThreadID)
	}
	query.Cancel()
	if !canceled {
		t.Fatal("active query cancel func was not invoked")
	}
}

func TestActiveSQLQueryRegistryCancelAllReturnsAndRemovesActiveQueries(t *testing.T) {
	registry := newActiveSQLQueryRegistry()
	registry.register("query-1", activeSQLQuery{UserID: 42, Statement: "SELECT 1"})
	registry.register("query-2", activeSQLQuery{UserID: 43, Statement: "SELECT 2"})

	queries := registry.cancelAll()
	if len(queries) != 2 {
		t.Fatalf("cancelAll returned %d queries, want 2", len(queries))
	}
	if queries["query-1"].Statement != "SELECT 1" || queries["query-2"].Statement != "SELECT 2" {
		t.Fatalf("cancelAll returned unexpected queries: %#v", queries)
	}
	if query, ok := registry.cancelAny("query-1"); ok {
		t.Fatalf("query-1 should be removed after cancelAll, got %#v", query)
	}
	if query, ok := registry.cancelAny("query-2"); ok {
		t.Fatalf("query-2 should be removed after cancelAll, got %#v", query)
	}
}

func TestQueryHandlerExecuteAuditsQueryAccessPolicyBlock(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	sqlxDB := sqlx.NewDb(db, "sqlmock")
	handler := NewQueryHandler(
		repository.NewDBConnectionRepo(sqlxDB, []byte("0123456789abcdef0123456789abcdef")),
		repository.NewUserRepo(sqlxDB),
		repository.NewMaskingRuleRepo(sqlxDB),
		repository.NewAuditRepo(sqlxDB),
		nil,
		nil,
		nil,
		nil,
		repository.NewQueryAccessRepo(sqlxDB),
		nil,
		nil,
		nil,
		nil,
		nil,
		"",
		[]byte("test-secret"),
	)

	now := time.Date(2026, 6, 26, 0, 0, 0, 0, time.UTC)
	userID := uint64(42)
	connID := uint64(2)

	mock.ExpectQuery(`SELECT \* FROM db_connections WHERE id = \?`).
		WithArgs(connID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "db_type", "host", "port", "readonly_host", "readonly_port", "readwrite_host", "readwrite_port",
			"database_name", "username", "password_encrypted", "encryption_key_version", "ssl_mode", "extra_params",
			"created_by", "created_at", "updated_at",
		}).AddRow(connID, "analytics-db", "mysql", "db.internal", uint16(3306), "db.internal", uint16(3306), "db.internal", uint16(3306),
			nil, "readonly", []byte("encrypted"), uint(1), "prefer", nil, userID, now, now))
	mock.ExpectQuery(`SELECT \* FROM db_connection_credentials WHERE db_connection_id = \? ORDER BY credential_role`).
		WithArgs(connID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "db_connection_id", "credential_role", "username", "password_encrypted", "encryption_key_version", "created_at", "updated_at",
		}))

	expectNonAllPermissionsUser(mock, userID, now)
	mock.ExpectQuery(`SELECT DISTINCT db_connection_id FROM \(`).
		WithArgs(userID, userID, sqlmock.AnyArg(), userID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"db_connection_id"}).AddRow(connID))

	expectNonAllPermissionsUser(mock, userID, now)
	mock.ExpectQuery(`SELECT DISTINCT id FROM \(`).
		WithArgs(userID, sqlmock.AnyArg(), userID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT id, subject_type, subject_id, effect, connection_id, database_pattern, table_pattern,`).
		WithArgs(userID, connID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subject_type", "subject_id", "effect", "connection_id", "database_pattern", "table_pattern",
			"granted_via", "source_ticket_id", "expires_at", "revoked_at", "revoked_by", "created_by", "updated_by", "created_at", "updated_at",
		}))
	mock.ExpectExec(`INSERT INTO audit_logs \(actor_id, actor_name, action_type, resource_type, resource_id, details, ip_address, created_at\)`).
		WithArgs(sqlmock.AnyArg(), "pedro", "query_blocked", "db_connection", sqlmock.AnyArg(), auditDetailsReason("query_access_policy"), "10.0.0.9", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	req := httptest.NewRequest(http.MethodPost, "/api/query/execute", bytes.NewBufferString(`{
		"db_connection_id": 2,
		"database": "analytics",
		"sql": "SELECT email FROM users"
	}`))
	req.RemoteAddr = "10.0.0.9:12345"
	ctx := context.WithValue(req.Context(), middleware.CtxUserID, userID)
	ctx = context.WithValue(ctx, middleware.CtxUsername, "pedro")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.Execute(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestCollectPostgresQueryResultResolvesOriginsAfterRowsClosed(t *testing.T) {
	rows := &fakePGXRows{
		fields: []pgconn.FieldDescription{{
			Name:                 "id",
			TableOID:             10,
			TableAttributeNumber: 1,
		}},
		values: [][]any{{int32(1)}},
	}

	result, err := collectPostgresQueryResult(
		context.Background(),
		rows,
		&model.DBConnection{DBType: "postgres"},
		queryExecutionContext{DatabaseName: "postgres"},
		func(_ context.Context, fields []pgconn.FieldDescription) ([]masking.ColumnOrigin, error) {
			if !rows.closed {
				return nil, fmt.Errorf("origin resolver called before result rows were closed")
			}
			if len(fields) != 1 || fields[0].Name != "id" {
				return nil, fmt.Errorf("unexpected fields: %#v", fields)
			}
			return []masking.ColumnOrigin{{
				Database: "postgres",
				Schema:   "public",
				Table:    "watches",
				Column:   "id",
			}}, nil
		},
	)
	if err != nil {
		t.Fatalf("collectPostgresQueryResult() error = %v", err)
	}
	if !rows.closed {
		t.Fatal("rows were not closed")
	}
	if len(result.Rows) != 1 || result.Rows[0][0] != "1" {
		t.Fatalf("unexpected rows = %#v", result.Rows)
	}
	if len(result.Columns) != 1 || result.Columns[0] != "id" {
		t.Fatalf("unexpected columns = %#v", result.Columns)
	}
	if len(result.Origins) != 1 || result.Origins[0].Table != "watches" {
		t.Fatalf("unexpected origins = %#v", result.Origins)
	}
}

func TestCollectPostgresQueryResultPreservesUnsafeIntegersAsStrings(t *testing.T) {
	rows := &fakePGXRows{
		fields: []pgconn.FieldDescription{{Name: "account_id"}},
		values: [][]any{{int64(704428864692027651)}},
	}

	result, err := collectPostgresQueryResult(
		context.Background(),
		rows,
		&model.DBConnection{DBType: "postgres"},
		queryExecutionContext{DatabaseName: "postgres"},
		func(_ context.Context, fields []pgconn.FieldDescription) ([]masking.ColumnOrigin, error) {
			return make([]masking.ColumnOrigin, len(fields)), nil
		},
	)
	if err != nil {
		t.Fatalf("collectPostgresQueryResult() error = %v", err)
	}
	if got := result.Rows[0][0]; got != "704428864692027651" {
		t.Fatalf("unsafe integer row value = %#v, want exact string", got)
	}
}

func TestCollectPostgresQueryResultFormatsByteaAsHex(t *testing.T) {
	rows := &fakePGXRows{
		fields: []pgconn.FieldDescription{{
			Name:        "payload",
			DataTypeOID: 17,
		}},
		values: [][]any{{[]byte{0xde, 0xad, 0xbe, 0xef}}},
	}

	result, err := collectPostgresQueryResult(
		context.Background(),
		rows,
		&model.DBConnection{DBType: "postgres"},
		queryExecutionContext{DatabaseName: "postgres"},
		func(_ context.Context, fields []pgconn.FieldDescription) ([]masking.ColumnOrigin, error) {
			return make([]masking.ColumnOrigin, len(fields)), nil
		},
	)
	if err != nil {
		t.Fatalf("collectPostgresQueryResult() error = %v", err)
	}
	if got := result.Rows[0][0]; got != "0xdeadbeef" {
		t.Fatalf("bytea row value = %#v, want hex", got)
	}
}

func expectNonAllPermissionsUser(mock sqlmock.Sqlmock, userID uint64, now time.Time) {
	mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "username", "email", "lark_recipient", "password", "is_setup", "is_protected", "is_active", "mfa_enabled", "mfa_secret_encrypted", "mfa_enabled_at", "created_at", "updated_at",
		}).AddRow(userID, "pedro", "pedro@example.com", "", "hash", true, false, true, false, []byte{}, nil, now, now))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs(userID, sqlmock.AnyArg(), userID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"has_all_permissions"}).AddRow(false))
}

func TestBuildDisplayColumnsUsesClientVisibleLabels(t *testing.T) {
	rawColumns := []string{"UID", "積分數量", "t_deposit.account_id"}
	origins := []struct {
		database string
		table    string
		column   string
	}{
		{database: "analytics", table: "t_deposit", column: "id"},
		{database: "analytics", table: "t_deposit", column: "user_id"},
		{database: "analytics", table: "t_deposit", column: "account_id"},
	}

	display := buildDisplayColumns(rawColumns, []masking.ColumnOrigin{
		{Database: origins[0].database, Table: origins[0].table, Column: origins[0].column},
		{Database: origins[1].database, Table: origins[1].table, Column: origins[1].column},
		{Database: origins[2].database, Table: origins[2].table, Column: origins[2].column},
	})

	want := []string{"UID", "積分數量", "account_id"}
	for i := range want {
		if display[i] != want[i] {
			t.Fatalf("display[%d] = %q, want %q", i, display[i], want[i])
		}
	}
}

type fakePGXRows struct {
	fields []pgconn.FieldDescription
	values [][]any
	index  int
	closed bool
	err    error
	// raw, when set, is what RawValues returns for each row (the bytes PostgreSQL sent).
	raw [][][]byte
}

func (r *fakePGXRows) Close() {
	r.closed = true
}

func (r *fakePGXRows) Err() error {
	return r.err
}

func (r *fakePGXRows) CommandTag() pgconn.CommandTag {
	return pgconn.CommandTag{}
}

func (r *fakePGXRows) FieldDescriptions() []pgconn.FieldDescription {
	return r.fields
}

func (r *fakePGXRows) Next() bool {
	if r.index >= len(r.values) {
		r.Close()
		return false
	}
	r.index++
	return true
}

func (r *fakePGXRows) Scan(...any) error {
	return fmt.Errorf("Scan is not implemented")
}

func (r *fakePGXRows) Values() ([]any, error) {
	if r.index == 0 || r.index > len(r.values) {
		return nil, fmt.Errorf("Values called before Next")
	}
	return r.values[r.index-1], nil
}

func (r *fakePGXRows) RawValues() [][]byte {
	if r.index == 0 || r.index > len(r.raw) {
		return nil
	}
	return r.raw[r.index-1]
}

func (r *fakePGXRows) Conn() *pgx.Conn {
	return nil
}

func TestQueryHandlerTicketLinkUsesAppBaseURL(t *testing.T) {
	handler := &QueryHandler{appBaseURL: "https://maestro.example.com"}

	got := handler.ticketLink("TK-20260622-080000000-ABCDEF")
	want := "https://maestro.example.com/tickets/TK-20260622-080000000-ABCDEF"
	if got != want {
		t.Fatalf("ticketLink() = %q, want %q", got, want)
	}
}
