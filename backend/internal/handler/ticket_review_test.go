package handler

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/jmoiron/sqlx"
)

func TestSanitizeMySQLShadowValidationError(t *testing.T) {
	t.Run("sanitizes shadow database privilege failure", func(t *testing.T) {
		got := sanitizeMySQLShadowValidationError(assertErr("create shadow database failed: Error 1044 (42000): Access denied for user 'maestro_app'@'%' to database 'shadow_demo'"))
		want := "shadow validation is not available because the platform validation database privilege is not configured"
		if got != want {
			t.Fatalf("expected sanitized message %q, got %q", want, got)
		}
	})

	t.Run("keeps business validation errors readable", func(t *testing.T) {
		got := sanitizeMySQLShadowValidationError(assertErr("database \"foo\" already exists"))
		if got != "database \"foo\" already exists" {
			t.Fatalf("unexpected sanitized message: %q", got)
		}
	})
}

func TestRewriteMySQLDDLForShadowSupportsRenameTable(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "RENAME TABLE `tb_announcement` TO `tb_announcement_legacy_20260715`")
	if err != nil {
		t.Fatalf("parse rename table: %v", err)
	}
	if len(parsed.Statements) != 1 {
		t.Fatalf("statement count = %d, want 1", len(parsed.Statements))
	}

	rewritten, explicitDatabase, needsClone, err := rewriteMySQLDDLForShadow(parsed.Statements[0], "shadow_mainnet")
	if err != nil {
		t.Fatalf("rewriteMySQLDDLForShadow() error = %v", err)
	}
	if !needsClone {
		t.Fatal("needsClone = false, want true for RENAME TABLE")
	}
	if explicitDatabase != "" {
		t.Fatalf("explicitDatabase = %q, want empty", explicitDatabase)
	}
	want := "RENAME TABLE `shadow_mainnet`.`tb_announcement` TO `shadow_mainnet`.`tb_announcement_legacy_20260715`"
	if rewritten != want {
		t.Fatalf("rewritten = %q, want %q", rewritten, want)
	}
	if got := inferDDLObjectType(parsed.Statements[0]); got != "table" {
		t.Fatalf("object type = %q, want table", got)
	}
}

func TestReviewTableTargetForStatement(t *testing.T) {
	tests := []struct {
		name             string
		dialect          sqlparse.Dialect
		sql              string
		selectedDatabase string
		want             []reviewTableTarget
	}{
		{
			name:             "mysql dml uses selected database as schema",
			dialect:          sqlparse.DialectMySQL,
			sql:              "UPDATE orders SET status = 'closed' WHERE id = 1",
			selectedDatabase: "app",
			want:             []reviewTableTarget{{database: "app", schema: "app", table: "orders"}},
		},
		{
			name:             "mysql insert select uses insert target only",
			dialect:          sqlparse.DialectMySQL,
			sql:              "INSERT INTO a SELECT * FROM b",
			selectedDatabase: "app",
			want:             []reviewTableTarget{{database: "app", schema: "app", table: "a"}},
		},
		{
			name:             "mysql create table like uses create target only",
			dialect:          sqlparse.DialectMySQL,
			sql:              "CREATE TABLE a LIKE b",
			selectedDatabase: "app",
			want:             []reviewTableTarget{{database: "app", schema: "app", table: "a"}},
		},
		{
			name:             "mysql multi table delete returns explicit delete targets",
			dialect:          sqlparse.DialectMySQL,
			sql:              "DELETE a, b FROM a JOIN b ON a.id = b.a_id",
			selectedDatabase: "app",
			want: []reviewTableTarget{
				{database: "app", schema: "app", table: "a"},
				{database: "app", schema: "app", table: "b"},
			},
		},
		{
			name:             "mysql update alias resolves to base table",
			dialect:          sqlparse.DialectMySQL,
			sql:              "UPDATE orders AS o JOIN users AS u ON o.user_id = u.id SET o.status = 'closed'",
			selectedDatabase: "app",
			want:             []reviewTableTarget{{database: "app", schema: "app", table: "orders"}},
		},
		{
			name:             "mysql delete alias resolves to base table",
			dialect:          sqlparse.DialectMySQL,
			sql:              "DELETE o FROM orders AS o JOIN users AS u ON o.user_id = u.id",
			selectedDatabase: "app",
			want:             []reviewTableTarget{{database: "app", schema: "app", table: "orders"}},
		},
		{
			name:             "postgres ddl keeps explicit schema",
			dialect:          sqlparse.DialectPostgres,
			sql:              "ALTER TABLE audit.orders ADD COLUMN note text",
			selectedDatabase: "maestro",
			want:             []reviewTableTarget{{database: "maestro", schema: "audit", table: "orders"}},
		},
		{
			name:             "postgres drop returns all target tables",
			dialect:          sqlparse.DialectPostgres,
			sql:              "DROP TABLE audit.orders, public.events",
			selectedDatabase: "maestro",
			want: []reviewTableTarget{
				{database: "maestro", schema: "audit", table: "orders"},
				{database: "maestro", schema: "public", table: "events"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := sqlparse.ParseSQL(tt.dialect, tt.sql)
			if err != nil {
				t.Fatalf("parse SQL: %v", err)
			}
			got := reviewTableTargetsForStatement(tt.dialect, parsed.Statements[0], tt.selectedDatabase)
			if len(got) != len(tt.want) {
				t.Fatalf("len(targets) = %d, want %d; got = %#v", len(got), len(tt.want), got)
			}
			for index := range tt.want {
				if got[index] != tt.want[index] {
					t.Fatalf("target[%d] = %#v, want %#v", index, got[index], tt.want[index])
				}
			}
		})
	}
}

func TestLoadReviewTableMetadataUsesDataAndIndexSize(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`SELECT[\s\S]+FROM db_object_snapshots`).
		WithArgs(0, uint64(7), "app", "app", "orders").
		WillReturnRows(sqlmock.NewRows([]string{
			"request_index", "id", "snapshot_at", "db_connection_id", "connection_name_snapshot", "engine", "cluster_name", "node_name",
			"database_name", "schema_name", "table_name", "row_count", "data_size_bytes", "index_size_bytes",
		}).AddRow(0, 1, time.Now(), 7, "mysql", "mysql", nil, nil, "app", "app", "orders", 123, 200, 300))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "ALTER TABLE orders ADD COLUMN note text")
	if err != nil {
		t.Fatal(err)
	}
	handler := &TicketHandler{tickets: repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))}
	metadata := handler.loadReviewTableMetadata(context.Background(), 7, sqlparse.DialectMySQL, parsed.Statements, "app")
	if len(metadata[1]) != 1 || metadata[1][0].dataSizeBytes == nil || *metadata[1][0].dataSizeBytes != 500 {
		t.Fatalf("table size metadata = %+v, want data + index = 500", metadata[1])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Change plan DDL reviews call this per statement; a DROP TABLE must still report the real table size from the metadata snapshot.
func TestLoadMySQLStatementReviewTablesForDropTable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`SELECT[\s\S]+FROM db_object_snapshots`).
		WithArgs(0, uint64(7), "app", "app", "orders_bak").
		WillReturnRows(sqlmock.NewRows([]string{
			"request_index", "id", "snapshot_at", "db_connection_id", "connection_name_snapshot", "engine", "cluster_name", "node_name",
			"database_name", "schema_name", "table_name", "row_count", "data_size_bytes", "index_size_bytes",
		}).AddRow(0, 1, time.Now(), 7, "mysql", "mysql", nil, nil, "app", "app", "orders_bak", 123, 200, 300))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "DROP TABLE orders_bak")
	if err != nil {
		t.Fatal(err)
	}
	handler := &TicketHandler{tickets: repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))}
	tables := handler.loadMySQLStatementReviewTables(context.Background(), 7, "app", parsed.Statements[0])
	if len(tables) != 1 || tables[0].TableName != "orders_bak" || tables[0].RowCount == nil || *tables[0].RowCount != 123 || tables[0].DataSizeBytes == nil || *tables[0].DataSizeBytes != 500 {
		t.Fatalf("tables = %+v, want orders_bak with 123 rows and data + index = 500 bytes", tables)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTicketListUsesRepositoryTotalBeyondFirstHundred(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	userID := uint64(1)
	mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(userID).WillReturnRows(protectedUserRows())
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM tickets`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(137))
	mock.ExpectQuery(`SELECT t\.id,t\.ticket_no`).
		WithArgs(model.TicketStatusPendingReview, model.TicketStatusPendingExecution, model.TicketStatusNeedsAdminAttention, 20, 100).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	database := sqlx.NewDb(db, "sqlmock")
	handler := &TicketHandler{tickets: repository.NewTicketRepo(database), users: repository.NewUserRepo(database)}
	req := httptest.NewRequest(http.MethodGet, "/tickets?limit=20&offset=100", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, userID))
	rec := httptest.NewRecorder()

	handler.List(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":137`) || !strings.Contains(rec.Body.String(), `"offset":100`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMySQLDDLShadowCloneTablesUsesStatementScope(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want []mysqlShadowCloneTable
	}{
		{
			name: "drop table clones only target table",
			sql:  "DROP TABLE william",
			want: []mysqlShadowCloneTable{{database: "app", table: "william", required: true}},
		},
		{
			name: "drop table if exists allows missing target",
			sql:  "DROP TABLE IF EXISTS william",
			want: []mysqlShadowCloneTable{{database: "app", table: "william", required: false}},
		},
		{
			name: "alter table with foreign key clones target and referenced table",
			sql:  "ALTER TABLE orders ADD CONSTRAINT fk_orders_user FOREIGN KEY (user_id) REFERENCES users(id)",
			want: []mysqlShadowCloneTable{
				{database: "app", table: "orders", required: true},
				{database: "app", table: "users", required: true},
			},
		},
		{
			name: "create table like clones referenced table only",
			sql:  "CREATE TABLE new_orders LIKE orders",
			want: []mysqlShadowCloneTable{{database: "app", table: "orders", required: true}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tt.sql)
			if err != nil {
				t.Fatalf("parse SQL: %v", err)
			}
			got, err := mysqlDDLShadowCloneTables(parsed.Statements[0], "app")
			if err != nil {
				t.Fatalf("mysqlDDLShadowCloneTables() error = %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("len(got) = %d, want %d; got = %#v", len(got), len(tt.want), got)
			}
			for index := range tt.want {
				if got[index] != tt.want[index] {
					t.Fatalf("got[%d] = %#v, want %#v", index, got[index], tt.want[index])
				}
			}
		})
	}
}

func TestMySQLDDLShadowCloneTablesForStatementsUsesBatchScope(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "ALTER TABLE orders ADD COLUMN memo VARCHAR(255); DROP TABLE old_orders")
	if err != nil {
		t.Fatalf("parse SQL: %v", err)
	}

	got, err := mysqlDDLShadowCloneTablesForStatements(parsed.Statements, "app")
	if err != nil {
		t.Fatalf("mysqlDDLShadowCloneTablesForStatements() error = %v", err)
	}

	want := []mysqlShadowCloneTable{
		{database: "app", table: "orders", required: true},
		{database: "app", table: "old_orders", required: true},
	}
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d; got = %#v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("got[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
}

func TestMySQLDDLShadowCloneTablesForValidStatementsSkipsInvalidStatementDependencies(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "CREATE TABLE aaa LIKE config_infod; DROP TABLE config_info")
	if err != nil {
		t.Fatalf("parse SQL: %v", err)
	}

	mock.ExpectQuery(`(?s)SELECT .*information_schema\.SCHEMATA.*UNION ALL.*UNION ALL`).
		WithArgs(
			"app", "aaa", "app", "app", "app", "aaa", "app", "aaa",
			"app", "config_infod", "app", "app", "app", "config_infod", "app", "config_infod",
			"app", "config_info", "app", "app", "app", "config_info", "app", "config_info",
		).
		WillReturnRows(sqlmock.NewRows([]string{"requested_database", "requested_table", "charset_name", "collation_name", "table_exists", "object_exists"}).
			AddRow("app", "aaa", "utf8mb4", "utf8mb4_unicode_ci", false, false).
			AddRow("app", "config_infod", "utf8mb4", "utf8mb4_unicode_ci", false, false).
			AddRow("app", "config_info", "utf8mb4", "utf8mb4_unicode_ci", true, true))

	got, validationErrors, _, err := mysqlDDLShadowCloneTablesForValidStatements(context.Background(), db, parsed.Statements, "app")
	if err != nil {
		t.Fatalf("mysqlDDLShadowCloneTablesForValidStatements() error = %v", err)
	}
	if validationErrors[1] == nil || validationErrors[1].Error() != `table "config_infod" does not exist` {
		t.Fatalf("validationErrors[1] = %v, want missing dependency error", validationErrors[1])
	}
	if validationErrors[2] != nil {
		t.Fatalf("validationErrors[2] = %v, want nil", validationErrors[2])
	}
	want := []mysqlShadowCloneTable{{database: "app", table: "config_info", required: true}}
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d; got = %#v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("got[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestMySQLDDLTableExistenceChecks(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want []mysqlDDLTableExistenceCheck
	}{
		{
			name: "create table target must not exist",
			sql:  "CREATE TABLE william (id BIGINT PRIMARY KEY)",
			want: []mysqlDDLTableExistenceCheck{{database: "app", table: "william", expectation: mysqlTableMustNotExist}},
		},
		{
			name: "create table if not exists target is optional",
			sql:  "CREATE TABLE IF NOT EXISTS william (id BIGINT PRIMARY KEY)",
			want: []mysqlDDLTableExistenceCheck{{database: "app", table: "william", expectation: mysqlTableMustNotExist, optional: true}},
		},
		{
			name: "alter table target must exist",
			sql:  "ALTER TABLE william ADD COLUMN memo VARCHAR(255)",
			want: []mysqlDDLTableExistenceCheck{{database: "app", table: "william", expectation: mysqlTableMustExist}},
		},
		{
			name: "drop table target must exist",
			sql:  "DROP TABLE william",
			want: []mysqlDDLTableExistenceCheck{{database: "app", table: "william", expectation: mysqlTableMustExist}},
		},
		{
			name: "drop table if exists target is optional",
			sql:  "DROP TABLE IF EXISTS william",
			want: []mysqlDDLTableExistenceCheck{{database: "app", table: "william", expectation: mysqlTableMustExist, optional: true}},
		},
		{
			name: "create table like checks target and dependency",
			sql:  "CREATE TABLE new_orders LIKE orders",
			want: []mysqlDDLTableExistenceCheck{
				{database: "app", table: "new_orders", expectation: mysqlTableMustNotExist},
				{database: "app", table: "orders", expectation: mysqlTableMustExist},
			},
		},
		{
			name: "rename table checks old and new target",
			sql:  "RENAME TABLE orders TO archived_orders",
			want: []mysqlDDLTableExistenceCheck{
				{database: "app", table: "orders", expectation: mysqlTableMustExist},
				{database: "app", table: "archived_orders", expectation: mysqlTableMustNotExist},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tt.sql)
			if err != nil {
				t.Fatalf("parse SQL: %v", err)
			}
			got, err := mysqlDDLTableExistenceChecks(parsed.Statements[0], "app")
			if err != nil {
				t.Fatalf("mysqlDDLTableExistenceChecks() error = %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("len(got) = %d, want %d; got = %#v", len(got), len(tt.want), got)
			}
			for index := range tt.want {
				if got[index] != tt.want[index] {
					t.Fatalf("got[%d] = %#v, want %#v", index, got[index], tt.want[index])
				}
			}
		})
	}
}

func TestValidateMySQLDDLTableExistence(t *testing.T) {
	tests := []struct {
		name    string
		sql     string
		count   int
		wantErr string
	}{
		{
			name:    "create table rejects existing target",
			sql:     "CREATE TABLE william (id BIGINT PRIMARY KEY)",
			count:   1,
			wantErr: `table "william" already exists`,
		},
		{
			name:    "drop table rejects missing target",
			sql:     "DROP TABLE william",
			count:   0,
			wantErr: `table "william" does not exist`,
		},
		{
			name:  "drop table if exists allows missing target",
			sql:   "DROP TABLE IF EXISTS william",
			count: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tt.sql)
			if err != nil {
				t.Fatalf("parse SQL: %v", err)
			}
			checks, err := mysqlDDLTableExistenceChecks(parsed.Statements[0], "app")
			if err != nil {
				t.Fatalf("mysqlDDLTableExistenceChecks(): %v", err)
			}
			err = validateMySQLDDLTableExistenceFromMetadata(checks, map[string]bool{
				mysqlDDLMetadataKey("app", "william"): tt.count > 0,
			})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateMySQLDDLTableExistence() error = %v", err)
				}
			} else if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("validateMySQLDDLTableExistence() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestPrepareMySQLShadowValidationUsesStatementSchemaForExistenceCheck(t *testing.T) {
	// Regression test: ALTER TABLE explicitly qualifies the table with "other_db",
	// while the ticket-level selected database is "app". The existence check must
	// query information_schema against "other_db" (what the SQL actually says),
	// not silently fall back to the ticket's selected database.
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`(?s)SELECT .*information_schema\.SCHEMATA.*UNION ALL`).
		WithArgs(
			"other_db", "t", "other_db", "other_db", "other_db", "t", "other_db", "t",
			"app", "", "app", "app", "app", "", "app", "",
		).
		WillReturnRows(sqlmock.NewRows([]string{"requested_database", "requested_table", "charset_name", "collation_name", "table_exists", "object_exists"}).
			AddRow("other_db", "t", "utf8mb4", "utf8mb4_unicode_ci", false, false).
			AddRow("app", "", "utf8mb4", "utf8mb4_unicode_ci", false, false))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "ALTER TABLE other_db.t DROP INDEX idx_a")
	if err != nil {
		t.Fatalf("parse SQL: %v", err)
	}
	cloneTables, validationErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(context.Background(), db, parsed.Statements, "app")
	if err != nil {
		t.Fatalf("mysqlDDLShadowCloneTablesForValidStatements() error = %v", err)
	}

	handler := &TicketHandler{}
	tableShadow := &mysqlTableShadowState{}
	_, _, prepErr, execErr := handler.prepareMySQLShadowValidation(
		context.Background(), db, nil, parsed.Statements[0], "app",
		cloneTables, schemaInfo, nil, validationErrors[parsed.Statements[0].Seq], tableShadow, nil, nil, reviewRuleConfig{},
	)
	if prepErr != nil {
		t.Fatalf("unexpected prepErr: %v", prepErr)
	}
	wantErr := `table "t" does not exist`
	if execErr == nil || execErr.Error() != wantErr {
		t.Fatalf("execErr = %v, want %q", execErr, wantErr)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestPrepareMySQLShadowValidationSupportsRenameTable(t *testing.T) {
	// Regression test: RENAME TABLE ... TO ... previously fell through to the
	// switch's default case ("unsupported DDL object for shadow validation")
	// even though every other MySQL DDL helper in this file (existence checks,
	// shadow clone targets, rewriteMySQLDDLForShadow) already handles
	// *tidbast.RenameTableStmt.
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`(?s)SELECT .*information_schema\.SCHEMATA.*UNION ALL`).
		WithArgs(
			"app", "t_old", "app", "app", "app", "t_old", "app", "t_old",
			"app", "t_new", "app", "app", "app", "t_new", "app", "t_new",
		).
		WillReturnRows(sqlmock.NewRows([]string{"requested_database", "requested_table", "charset_name", "collation_name", "table_exists", "object_exists"}).
			AddRow("app", "t_old", "utf8mb4", "utf8mb4_unicode_ci", false, false).
			AddRow("app", "t_new", "utf8mb4", "utf8mb4_unicode_ci", false, false))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "RENAME TABLE t_old TO t_new")
	if err != nil {
		t.Fatalf("parse SQL: %v", err)
	}
	cloneTables, validationErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(context.Background(), db, parsed.Statements, "app")
	if err != nil {
		t.Fatalf("mysqlDDLShadowCloneTablesForValidStatements() error = %v", err)
	}

	handler := &TicketHandler{}
	tableShadow := &mysqlTableShadowState{}
	_, _, prepErr, execErr := handler.prepareMySQLShadowValidation(
		context.Background(), db, nil, parsed.Statements[0], "app",
		cloneTables, schemaInfo, nil, validationErrors[parsed.Statements[0].Seq], tableShadow, nil, nil, reviewRuleConfig{},
	)
	if prepErr != nil {
		t.Fatalf("unexpected prepErr: %v", prepErr)
	}
	wantErr := `table "t_old" does not exist`
	if execErr == nil || execErr.Error() != wantErr {
		t.Fatalf("execErr = %v, want %q", execErr, wantErr)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestInferReviewObjectTypeReturnsTableForDML(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "INSERT INTO sys_menu (id) SELECT id FROM sys_menu WHERE id = 1")
	if err != nil {
		t.Fatalf("parse insert select: %v", err)
	}
	if len(parsed.Statements) != 1 {
		t.Fatalf("statement count = %d, want 1", len(parsed.Statements))
	}
	if got := inferReviewObjectType(parsed.Statements[0]); got != "table" {
		t.Fatalf("object type = %q, want table", got)
	}
}

func TestBuildRedisTicketDatabaseOptions(t *testing.T) {
	items := buildRedisTicketDatabaseOptions()

	if len(items) != 16 {
		t.Fatalf("len(items) = %d, want 16", len(items))
	}
	if items[0].Name != "0" {
		t.Fatalf("items[0].Name = %q, want 0", items[0].Name)
	}
	if items[15].Name != "15" {
		t.Fatalf("items[15].Name = %q, want 15", items[15].Name)
	}
}

func TestRedisTicketExecutionRowsUseLineBasedCommands(t *testing.T) {
	rows := redisTicketExecutionRows(42, "\nSET market:anchor:30000145 162\n\nHSET index:market:contract:isopen 30000145 false\n")

	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	if rows[0].TicketID != 42 || rows[0].Seq != 1 || rows[0].SQLStmt != "SET market:anchor:30000145 162" {
		t.Fatalf("unexpected first redis execution row: %+v", rows[0])
	}
	if rows[1].TicketID != 42 || rows[1].Seq != 2 || rows[1].SQLStmt != "HSET index:market:contract:isopen 30000145 false" {
		t.Fatalf("unexpected second redis execution row: %+v", rows[1])
	}
}

func assertErr(message string) error {
	return testError(message)
}

type testError string

func (e testError) Error() string {
	return string(e)
}

func TestCanViewFullTicketQueueAllowsDBAGroup(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	userID := uint64(7)
	now := time.Date(2026, 6, 22, 8, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id",
			"username",
			"email",
			"lark_recipient",
			"password",
			"is_setup",
			"is_protected",
			"is_active",
			"created_at",
			"updated_at",
		}).AddRow(userID, "fly", "fly@example.com", "", "hash", false, false, true, now, now))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs(userID, sqlmock.AnyArg(), userID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT DISTINCT auth_group`).
		WithArgs(userID, sqlmock.AnyArg(), userID, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"auth_group"}).AddRow(model.AuthGroupDBA))

	handler := &TicketHandler{users: repository.NewUserRepo(sqlx.NewDb(db, "sqlmock"))}
	allowed, err := handler.canViewFullTicketQueue(context.Background(), userID)
	if err != nil {
		t.Fatalf("canViewFullTicketQueue() error = %v", err)
	}
	if !allowed {
		t.Fatal("DBA group should be allowed to view the full ticket queue")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestCanReviewTicketRejectsSubmitterEvenWithReviewPermission(t *testing.T) {
	userID := uint64(7)
	ctx := context.WithValue(context.Background(), middleware.CtxPermissions, []string{permissionTicketReview})
	handler := &TicketHandler{}
	ticket := &model.Ticket{
		ID:          1,
		TicketType:  model.TicketTypeDDL,
		Status:      model.TicketStatusPendingReview,
		SubmitterID: userID,
	}

	allowed, err := handler.canReviewTicket(ctx, ticket, userID)
	if err != nil {
		t.Fatalf("canReviewTicket() error = %v", err)
	}
	if allowed {
		t.Fatal("submitter must not be allowed to review their own ticket")
	}
}

func TestBuildTicketNotificationBodyIncludesSubmitterAndOmitsActionDetail(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 7, 16, 10, 0, 0, 0, time.UTC)
	submitterID := uint64(7)
	mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).
		WithArgs(submitterID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id",
			"username",
			"email",
			"lark_recipient",
			"password",
			"external_identity_source",
			"external_identity_id",
			"password_login_disabled",
			"lark_login_open_id",
			"lark_login_union_id",
			"lark_display_name",
			"lark_avatar_url",
			"lark_bound_at",
			"lark_binding_status",
			"is_setup",
			"is_protected",
			"is_active",
			"mfa_enabled",
			"mfa_secret_encrypted",
			"mfa_enabled_at",
			"created_at",
			"updated_at",
		}).AddRow(submitterID, "william", "william@example.com", "", "hash", "", "", false, "", "", "", "", nil, "", true, false, true, false, nil, nil, now, now))

	databaseName := "testnet_opt"
	ticket := &model.Ticket{
		TicketNo:     "TK-20260716-142959000-503E32",
		TicketType:   model.TicketTypeDDL,
		Status:       model.TicketStatusPendingReview,
		SubmitterID:  submitterID,
		DatabaseName: &databaseName,
	}
	handler := &TicketHandler{users: repository.NewUserRepo(sqlx.NewDb(db, "sqlmock"))}

	body := handler.buildTicketNotificationBody(context.Background(), ticket, model.TicketStatusPendingReview)
	for _, part := range []string{
		"工單類型：DDL",
		"目前狀態：待審核",
		"提交者：william",
		"數據庫：testnet_opt",
		"工單連結：/tickets/TK-20260716-142959000-503E32",
	} {
		if !strings.Contains(body, part) {
			t.Fatalf("body missing %q: %s", part, body)
		}
	}
	for _, removed := range []string{"待執行操作：", "說明："} {
		if strings.Contains(body, removed) {
			t.Fatalf("body should not include %q: %s", removed, body)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestCanExecuteTicketRejectsSubmitterEvenWithExecutePermission(t *testing.T) {
	userID := uint64(7)
	ctx := context.WithValue(context.Background(), middleware.CtxPermissions, []string{permissionTicketExecute})
	handler := &TicketHandler{}
	connID := uint64(3)
	ticket := &model.Ticket{
		ID:             1,
		TicketType:     model.TicketTypeDDL,
		Status:         model.TicketStatusPendingExecution,
		SubmitterID:    userID,
		DBConnectionID: &connID,
	}

	allowed, err := handler.canExecuteTicket(ctx, ticket, userID)
	if err != nil {
		t.Fatalf("canExecuteTicket() error = %v", err)
	}
	if allowed {
		t.Fatal("submitter must not be allowed to execute their own ticket")
	}
}

func TestCanExecuteTicketRejectsReviewerEvenWhenListedAsExecutor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	submitterID := uint64(5)
	reviewerID := uint64(7)
	executorID := uint64(8)
	connID := uint64(3)
	now := time.Date(2026, 6, 22, 8, 0, 0, 0, time.UTC)
	ticket := &model.Ticket{
		ID:             1,
		TicketType:     model.TicketTypeDDL,
		Status:         model.TicketStatusPendingExecution,
		SubmitterID:    submitterID,
		ReviewerID:     &reviewerID,
		DBConnectionID: &connID,
	}
	ctx := context.WithValue(context.Background(), middleware.CtxPermissions, []string{permissionTicketExecute})
	handler := &TicketHandler{tickets: repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))}

	allowed, err := handler.canExecuteTicket(ctx, ticket, reviewerID)
	if err != nil {
		t.Fatalf("canExecuteTicket() reviewer error = %v", err)
	}
	if allowed {
		t.Fatal("reviewer must not be allowed to execute the same ticket")
	}

	mock.ExpectQuery(`SELECT ticket_id, workflow_rule_id, workflow_rule_name, approval_enabled,`).
		WithArgs(ticket.ID).
		WillReturnRows(sqlmock.NewRows([]string{
			"ticket_id",
			"workflow_rule_id",
			"workflow_rule_name",
			"approval_enabled",
			"approval_user_ids",
			"executor_user_ids",
			"admin_user_ids",
			"error_code",
			"error_message",
			"resolution_trace",
			"resolved_at",
			"created_at",
			"updated_at",
		}).AddRow(ticket.ID, nil, "test", true, "[7]", "[7,8]", "[]", "", "", "{}", now, now, now))
	allowed, err = handler.canExecuteTicket(ctx, ticket, executorID)
	if err != nil {
		t.Fatalf("canExecuteTicket() executor error = %v", err)
	}
	if !allowed {
		t.Fatal("non-reviewer executor candidate should be allowed to execute")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestCanStopTicketAllowsCoExecutorEvenWhenAnotherExecutorStartedIt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	submitterID := uint64(5)
	executorAID := uint64(8)
	executorBID := uint64(9)
	connID := uint64(3)
	now := time.Date(2026, 6, 22, 8, 0, 0, 0, time.UTC)
	ticket := &model.Ticket{
		ID:             1,
		TicketType:     model.TicketTypeDDL,
		Status:         model.TicketStatusExecuting,
		SubmitterID:    submitterID,
		ExecutorID:     &executorAID,
		DBConnectionID: &connID,
	}
	ctx := context.WithValue(context.Background(), middleware.CtxPermissions, []string{permissionTicketExecute})
	handler := &TicketHandler{tickets: repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))}

	mock.ExpectQuery(`SELECT ticket_id, workflow_rule_id, workflow_rule_name, approval_enabled,`).
		WithArgs(ticket.ID).
		WillReturnRows(sqlmock.NewRows([]string{
			"ticket_id",
			"workflow_rule_id",
			"workflow_rule_name",
			"approval_enabled",
			"approval_user_ids",
			"executor_user_ids",
			"admin_user_ids",
			"error_code",
			"error_message",
			"resolution_trace",
			"resolved_at",
			"created_at",
			"updated_at",
		}).AddRow(ticket.ID, nil, "test", true, "[6]", "[8,9]", "[]", "", "", "{}", now, now, now))

	// executor A started the run (ticket.ExecutorID); executor B is a different
	// eligible executor for this workflow rule who never clicked "execute".
	allowed, err := handler.canStopTicket(ctx, ticket, executorBID)
	if err != nil {
		t.Fatalf("canStopTicket() error = %v", err)
	}
	if !allowed {
		t.Fatal("a co-executor must be able to stop a run started by another eligible executor, so they can intervene if that executor goes offline")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestWorkflowResolutionExcludesSubmitter(t *testing.T) {
	connID := uint64(3)
	ticket := &model.Ticket{
		ID:             1,
		TicketType:     model.TicketTypeDDL,
		Status:         model.TicketStatusPendingReview,
		SubmitterID:    7,
		DBConnectionID: &connID,
	}
	resolution := &model.WorkflowResolution{
		TicketType:        model.TicketTypeDDL,
		DBConnectionID:    &connID,
		ApprovalEnabled:   true,
		ApprovalUserIDs:   []uint64{7, 8},
		ExecutorUserIDs:   []uint64{7, 9},
		AdminUserIDs:      []uint64{},
		ErrorCode:         "",
		ErrorMessage:      "",
		RuleName:          "test",
		ExportSensitivity: nil,
	}

	excludeSubmitterFromWorkflowResolution(ticket, resolution)

	if uint64InSlice(7, resolution.ApprovalUserIDs) {
		t.Fatalf("submitter still appears in approval candidates: %#v", resolution.ApprovalUserIDs)
	}
	if uint64InSlice(7, resolution.ExecutorUserIDs) {
		t.Fatalf("submitter still appears in executor candidates: %#v", resolution.ExecutorUserIDs)
	}
	if !uint64InSlice(8, resolution.ApprovalUserIDs) || !uint64InSlice(9, resolution.ExecutorUserIDs) {
		t.Fatalf("non-submitter candidates were removed: approval=%#v executor=%#v", resolution.ApprovalUserIDs, resolution.ExecutorUserIDs)
	}
	if resolution.ErrorCode != "" {
		t.Fatalf("resolution should remain valid when other candidates exist, got %s", resolution.ErrorCode)
	}
}

func TestWorkflowResolutionBypassesRemainIndependent(t *testing.T) {
	ticket := &model.Ticket{TicketType: model.TicketTypeDDL, SubmitterID: 7}
	resolution := &model.WorkflowResolution{
		ApprovalEnabled: true,
		ExecutionMode:   workflowExecutionModeManual,
		ApprovalUserIDs: []uint64{7, 8},
		ExecutorUserIDs: []uint64{7, 9},
	}

	excludeSubmitterFromWorkflowResolutionWithBypass(ticket, resolution, true, false)

	if !uint64InSlice(7, resolution.ApprovalUserIDs) {
		t.Fatal("self-review bypass must keep an otherwise eligible submitter in approval candidates")
	}
	if uint64InSlice(7, resolution.ExecutorUserIDs) {
		t.Fatal("self-review bypass must not allow the submitter to execute their own ticket")
	}

	resolution = &model.WorkflowResolution{
		ApprovalEnabled: true,
		ExecutionMode:   workflowExecutionModeManual,
		ApprovalUserIDs: []uint64{7, 8},
		ExecutorUserIDs: []uint64{7, 9},
	}
	excludeSubmitterFromWorkflowResolutionWithBypass(ticket, resolution, false, true)
	if uint64InSlice(7, resolution.ApprovalUserIDs) {
		t.Fatal("self-execute bypass must not allow the submitter to review their own ticket")
	}
	if !uint64InSlice(7, resolution.ExecutorUserIDs) {
		t.Fatal("self-execute bypass must keep an otherwise eligible submitter in executor candidates")
	}
}

func TestWorkflowResolutionAutoExecutionDoesNotRequireExecutorAfterSubmitterExclusion(t *testing.T) {
	connID := uint64(3)
	for _, ticketType := range []model.TicketType{
		model.TicketTypeDDL,
		model.TicketTypeDML,
		model.TicketTypeRedisCommand,
	} {
		t.Run(string(ticketType), func(t *testing.T) {
			ticket := &model.Ticket{
				ID:             1,
				TicketType:     ticketType,
				Status:         model.TicketStatusPendingReview,
				SubmitterID:    7,
				DBConnectionID: &connID,
			}
			resolution := &model.WorkflowResolution{
				TicketType:        ticketType,
				DBConnectionID:    &connID,
				ApprovalEnabled:   false,
				ExecutionMode:     workflowExecutionModeAutoApproval,
				ApprovalUserIDs:   []uint64{7, 8},
				ExecutorUserIDs:   []uint64{},
				AdminUserIDs:      []uint64{},
				ErrorCode:         "",
				ErrorMessage:      "",
				RuleName:          "auto " + string(ticketType),
				ExportSensitivity: nil,
			}

			excludeSubmitterFromWorkflowResolution(ticket, resolution)

			if resolution.ErrorCode != "" {
				t.Fatalf("auto execution should not require executor candidates, got %s: %s", resolution.ErrorCode, resolution.ErrorMessage)
			}
			if uint64InSlice(7, resolution.ApprovalUserIDs) {
				t.Fatalf("submitter still appears in approval candidates: %#v", resolution.ApprovalUserIDs)
			}
		})
	}
}

// Large RENAME batches used to issue a failing SHOW CREATE TABLE on the source for every new name.
// The existence query already proves those names are free, so only the old tables are cloned;
// a missing target database or a view occupying the name must still be cloned so the review keeps failing.
func TestMySQLDDLShadowCloneTablesSkipsOnlyKnownAbsentOptionalTables(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "RENAME TABLE a TO a_bak; RENAME TABLE b TO missing_db.b_bak; RENAME TABLE c TO c_view")
	if err != nil {
		t.Fatalf("parse SQL: %v", err)
	}
	mock.ExpectQuery(`(?s)SELECT .*information_schema\.SCHEMATA.*object_exists`).
		WillReturnRows(sqlmock.NewRows([]string{"requested_database", "requested_table", "charset_name", "collation_name", "table_exists", "object_exists"}).
			AddRow("app", "a", "utf8mb4", "utf8mb4_unicode_ci", true, true).
			AddRow("app", "a_bak", "utf8mb4", "utf8mb4_unicode_ci", false, false).
			AddRow("app", "b", "utf8mb4", "utf8mb4_unicode_ci", true, true).
			AddRow("missing_db", "b_bak", nil, nil, false, false).
			AddRow("app", "c", "utf8mb4", "utf8mb4_unicode_ci", true, true).
			AddRow("app", "c_view", "utf8mb4", "utf8mb4_unicode_ci", false, true))

	got, validationErrors, _, err := mysqlDDLShadowCloneTablesForValidStatements(context.Background(), db, parsed.Statements, "app")
	if err != nil {
		t.Fatalf("mysqlDDLShadowCloneTablesForValidStatements() error = %v", err)
	}
	if len(validationErrors) != 0 {
		t.Fatalf("validationErrors = %v, want none", validationErrors)
	}
	want := []mysqlShadowCloneTable{
		{database: "app", table: "a", required: true},
		{database: "app", table: "b", required: true},
		{database: "missing_db", table: "b_bak", required: false},
		{database: "app", table: "c", required: true},
		{database: "app", table: "c_view", required: false},
	}
	if len(got) != len(want) {
		t.Fatalf("got = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("got[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
}

// Shadow validation used to pay USE / SET foreign_key_checks on a fresh connection for every table.
// The clone must reuse one connection (sqlmock fails on any repeated setup), then discard it before
// returning: holding it across the review deadlocked against the shadow pool's MaxOpenConns, and
// returning it to the (possibly platform) pool would leak foreign_key_checks = 0.
func TestCloneMySQLDatabaseTablesToShadowUsesOneConnectionAndReleasesIt(t *testing.T) {
	sourceDB, sourceMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer sourceDB.Close()
	rawMetaDB, metaMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer rawMetaDB.Close()

	metaMock.ExpectExec(`CREATE DATABASE .shadow_app_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`USE .shadow_app_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`SET foreign_key_checks = 0`).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, table := range []string{"a", "b"} {
		sourceMock.ExpectQuery("SHOW CREATE TABLE `app`.`" + table + "`").
			WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow(table, "CREATE TABLE `"+table+"` (id int)"))
		metaMock.ExpectExec("CREATE TABLE `" + table + "`").WillReturnResult(sqlmock.NewResult(0, 0))
	}

	tables := []mysqlShadowCloneTable{{database: "app", table: "a", required: true}, {database: "app", table: "b", required: true}}
	session, _, err := cloneMySQLDatabaseTablesToShadow(context.Background(), sourceDB, sqlx.NewDb(rawMetaDB, "sqlmock"), "app", tables, &mysqlSchemaInfo{charset: "utf8mb4", collation: "utf8mb4_unicode_ci"}, false, &mysqlShadowValidationTimings{})
	if err != nil {
		t.Fatalf("cloneMySQLDatabaseTablesToShadow() error = %v", err)
	}
	if session.conn != nil {
		t.Fatal("clone returned while still holding its connection")
	}
	if open := rawMetaDB.Stats().OpenConnections; open != 0 {
		t.Fatalf("open connections after clone = %d, want 0 (clone connection discarded)", open)
	}
	if err := sourceMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Snapshot lookups were one query per table; a 79-table batch must cost one round trip,
// and a table referenced by several statements must still annotate each of them.
func TestLoadReviewTableMetadataUsesOneQueryForAllTables(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`(?s)FROM db_object_snapshots.*UNION ALL.*FROM db_object_snapshots`).
		WithArgs(0, uint64(7), "app", "app", "orders", 1, uint64(7), "app", "app", "users").
		WillReturnRows(sqlmock.NewRows([]string{
			"request_index", "id", "snapshot_at", "db_connection_id", "connection_name_snapshot", "engine", "cluster_name", "node_name",
			"database_name", "schema_name", "table_name", "row_count", "data_size_bytes", "index_size_bytes",
		}).AddRow(1, 2, time.Now(), 7, "mysql", "mysql", nil, nil, "app", "app", "users", 9, 10, 20))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "ALTER TABLE orders ADD COLUMN a int; ALTER TABLE users ADD COLUMN b int; ALTER TABLE users ADD COLUMN c int")
	if err != nil {
		t.Fatal(err)
	}
	handler := &TicketHandler{tickets: repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))}
	metadata := handler.loadReviewTableMetadata(context.Background(), 7, sqlparse.DialectMySQL, parsed.Statements, "app")
	if len(metadata[1]) != 1 || metadata[1][0].rowCount != nil {
		t.Fatalf("orders metadata = %+v, want table without snapshot", metadata[1])
	}
	for _, seq := range []int{2, 3} {
		if len(metadata[seq]) != 1 || metadata[seq][0].rowCount == nil || *metadata[seq][0].rowCount != 9 || *metadata[seq][0].dataSizeBytes != 30 {
			t.Fatalf("statement %d metadata = %+v, want users with 9 rows and 30 bytes", seq, metadata[seq])
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func newShadowCloneMocks(t *testing.T) (*sql.DB, sqlmock.Sqlmock, *sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	sourceDB, sourceMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { _ = sourceDB.Close() })
	rawMetaDB, metaMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { _ = rawMetaDB.Close() })
	metaMock.ExpectExec(`CREATE DATABASE .shadow_app_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`USE .shadow_app_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`SET foreign_key_checks = 0`).WillReturnResult(sqlmock.NewResult(0, 0))
	return sourceDB, sourceMock, rawMetaDB, metaMock
}

// Large DDL batches timed out because each table waited for its source read and its shadow create in turn.
// Reads must overlap with creates while the source still sees one query at a time, in table order.
func TestCloneMySQLDatabaseTablesToShadowOverlapsSourceReadsWithShadowCreates(t *testing.T) {
	sourceDB, sourceMock, rawMetaDB, metaMock := newShadowCloneMocks(t)
	const step = 100 * time.Millisecond
	names := []string{"a", "b", "c", "d"}
	tables := make([]mysqlShadowCloneTable, 0, len(names))
	for _, name := range names {
		tables = append(tables, mysqlShadowCloneTable{database: "app", table: name, required: true})
		sourceMock.ExpectQuery("SHOW CREATE TABLE `app`.`" + name + "`").WillDelayFor(step).
			WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow(name, "CREATE TABLE `"+name+"` (id int)"))
		metaMock.ExpectExec("CREATE TABLE `" + name + "`").WillDelayFor(step).WillReturnResult(sqlmock.NewResult(0, 0))
	}

	startedAt := time.Now()
	_, _, err := cloneMySQLDatabaseTablesToShadow(context.Background(), sourceDB, sqlx.NewDb(rawMetaDB, "sqlmock"), "app", tables, &mysqlSchemaInfo{charset: "utf8mb4", collation: "utf8mb4_unicode_ci"}, false, &mysqlShadowValidationTimings{})
	elapsed := time.Since(startedAt)
	if err != nil {
		t.Fatalf("cloneMySQLDatabaseTablesToShadow() error = %v", err)
	}
	// Serial work is 8 steps (800ms); overlapped work is about 5 steps (500ms).
	if elapsed >= 7*step {
		t.Fatalf("clone took %v, want reads overlapped with creates (< %v)", elapsed, 7*step)
	}
	if err := sourceMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Overlapping must not change which failure the review reports: a create failure on an earlier table
// wins over a read failure already observed for a later table, and the shadow database is still dropped.
func TestCloneMySQLDatabaseTablesToShadowReportsFirstFailureInTableOrder(t *testing.T) {
	sourceDB, sourceMock, rawMetaDB, metaMock := newShadowCloneMocks(t)
	sourceMock.ExpectQuery("SHOW CREATE TABLE `app`.`missing`").WillReturnError(assertErr("Error 1146 (42S02): Table 'app.missing' doesn't exist"))
	sourceMock.ExpectQuery("SHOW CREATE TABLE `app`.`a`").
		WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("a", "CREATE TABLE `a` (id int)"))
	sourceMock.ExpectQuery("SHOW CREATE TABLE `app`.`b`").WillReturnError(assertErr("Error 1142: SELECT command denied"))
	metaMock.ExpectExec("CREATE TABLE `a`").WillDelayFor(50 * time.Millisecond).WillReturnError(assertErr("Error 1050: Table 'a' already exists"))
	metaMock.ExpectExec(`DROP DATABASE IF EXISTS .shadow_app_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))

	tables := []mysqlShadowCloneTable{
		{database: "app", table: "missing", required: false},
		{database: "app", table: "a", required: true},
		{database: "app", table: "b", required: true},
	}
	_, _, err := cloneMySQLDatabaseTablesToShadow(context.Background(), sourceDB, sqlx.NewDb(rawMetaDB, "sqlmock"), "app", tables, &mysqlSchemaInfo{charset: "utf8mb4", collation: "utf8mb4_unicode_ci"}, false, &mysqlShadowValidationTimings{})
	if err == nil || !strings.HasPrefix(err.Error(), "clone table a failed:") {
		t.Fatalf("err = %v, want the create failure of table a", err)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// When a clone fails, its shadow databases are dropped on the clone connection; failures are retried
// on the pool only after that connection is released. With the pool capped at one connection, retrying
// first would wait on itself forever. A drop that still fails must be logged: nothing reclaims it.
func TestShadowDropAllReleasesCloneConnectionBeforeRetrying(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	rawMetaDB, metaMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer rawMetaDB.Close()
	rawMetaDB.SetMaxOpenConns(1)
	metaMock.ExpectExec(`USE .shadow_app_1.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`SET foreign_key_checks = 0`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec("DROP DATABASE IF EXISTS `shadow_app_1`").WillReturnError(assertErr("Error 2013: Lost connection"))

	session, err := openMySQLShadowSession(context.Background(), sqlx.NewDb(rawMetaDB, "sqlmock"), "shadow_app_1")
	if err != nil {
		t.Fatal(err)
	}
	session.created = []string{"shadow_app_1"}
	done := make(chan struct{})
	go func() {
		session.dropAll()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dropAll waited on its own clone connection")
	}
	if session.conn != nil {
		t.Fatal("dropAll kept the clone connection")
	}
	logged := output.String()
	if !strings.Contains(logged, `"msg":"drop shadow database failed"`) || !strings.Contains(logged, `"shadow_database":"shadow_app_1"`) {
		t.Fatalf("log = %s, want a warning naming the undropped shadow database", logged)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A drop on the pool that succeeds must not raise a false alarm.
func TestDropShadowDatabaseWarnsOnlyOnFailure(t *testing.T) {
	for _, tt := range []struct {
		name     string
		dropErr  error
		wantWarn bool
	}{
		{name: "fails", dropErr: assertErr("Error 1044: Access denied"), wantWarn: true},
		{name: "succeeds", wantWarn: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			rawMetaDB, metaMock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer rawMetaDB.Close()
			drop := metaMock.ExpectExec("DROP DATABASE IF EXISTS `shadow_app_1`")
			if tt.dropErr != nil {
				drop.WillReturnError(tt.dropErr)
			} else {
				drop.WillReturnResult(sqlmock.NewResult(0, 0))
			}
			dropShadowDatabase(sqlx.NewDb(rawMetaDB, "sqlmock"), "shadow_app_1")
			if warned := strings.Contains(output.String(), `"msg":"drop shadow database failed"`); warned != tt.wantWarn {
				t.Fatalf("warned = %v, want %v; log = %s", warned, tt.wantWarn, output.String())
			}
			if err := metaMock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A ticket selects one database but may rename tables in several. Cloning every table into one shadow
// database made same-named tables (t_account in two databases) collide, failing all 101 statements.
func TestCloneMySQLDatabaseTablesToShadowKeepsSourceDatabasesApart(t *testing.T) {
	sourceDB, sourceMock, rawMetaDB, metaMock := newShadowCloneMocks(t)
	for _, database := range []string{"app", "other"} {
		sourceMock.ExpectQuery("SHOW CREATE TABLE `" + database + "`.`t_account`").
			WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("t_account", "CREATE TABLE `t_account` (id int)"))
	}
	metaMock.ExpectExec("CREATE TABLE `t_account`").WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`CREATE DATABASE .shadow_other_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec(`USE .shadow_other_\d+.`).WillReturnResult(sqlmock.NewResult(0, 0))
	metaMock.ExpectExec("CREATE TABLE `t_account`").WillReturnResult(sqlmock.NewResult(0, 0))

	tables := []mysqlShadowCloneTable{{database: "app", table: "t_account", required: true}, {database: "other", table: "t_account", required: true}}
	session, _, err := cloneMySQLDatabaseTablesToShadow(context.Background(), sourceDB, sqlx.NewDb(rawMetaDB, "sqlmock"), "app", tables, &mysqlSchemaInfo{charset: "utf8mb4", collation: "utf8mb4_unicode_ci"}, true, &mysqlShadowValidationTimings{})
	if err != nil {
		t.Fatalf("cloneMySQLDatabaseTablesToShadow() error = %v", err)
	}
	if len(session.created) != 2 || !strings.HasPrefix(session.created[0], "shadow_app_") || !strings.HasPrefix(session.created[1], "shadow_other_") {
		t.Fatalf("created shadow databases = %v, want one for app and one for other", session.created)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Each table must point at the shadow of its own source database, including both sides of a
// cross-database RENAME, while unqualified names still belong to the selected database.
func TestRewriteMySQLTableDDLForSessionMapsEachSourceDatabase(t *testing.T) {
	session := &mysqlShadowSession{
		database:       "shadow_app_1",
		current:        "shadow_app_1",
		separate:       true,
		sourceDatabase: "app",
		shadows:        map[string]string{"other": "shadow_other_1"},
		created:        []string{"shadow_app_1", "shadow_other_1"},
	}
	for _, tt := range []struct {
		sql  string
		want string
	}{
		{sql: "RENAME TABLE t_account TO t_account_bak", want: "RENAME TABLE `shadow_app_1`.`t_account` TO `shadow_app_1`.`t_account_bak`"},
		{sql: "RENAME TABLE other.t_account TO other.t_account_bak", want: "RENAME TABLE `shadow_other_1`.`t_account` TO `shadow_other_1`.`t_account_bak`"},
		{sql: "RENAME TABLE app.t_order TO other.t_order", want: "RENAME TABLE `shadow_app_1`.`t_order` TO `shadow_other_1`.`t_order`"},
		{sql: "DROP TABLE t_a, other.t_b", want: "DROP TABLE `shadow_app_1`.`t_a`, `shadow_other_1`.`t_b`"},
		// Referenced tables are cloned into their own database's shadow, so the reference must follow.
		{sql: "CREATE TABLE app.tb1 LIKE other.tb2", want: "CREATE TABLE `shadow_app_1`.`tb1` LIKE `shadow_other_1`.`tb2`"},
		{sql: "CREATE TABLE child (pid INT, FOREIGN KEY (pid) REFERENCES other.parent(id))", want: "CREATE TABLE `shadow_app_1`.`child` (`pid` INT,CONSTRAINT FOREIGN KEY (`pid`) REFERENCES `shadow_other_1`.`parent`(`id`))"},
		{sql: "ALTER TABLE other.child ADD CONSTRAINT fk_p FOREIGN KEY (pid) REFERENCES parent(id)", want: "ALTER TABLE `shadow_other_1`.`child` ADD CONSTRAINT `fk_p` FOREIGN KEY (`pid`) REFERENCES `shadow_app_1`.`parent`(`id`)"},
	} {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tt.sql)
		if err != nil {
			t.Fatalf("parse %q: %v", tt.sql, err)
		}
		got, err := rewriteMySQLTableDDLForSession(context.Background(), parsed.Statements[0], "app", session)
		if err != nil {
			t.Fatalf("rewrite %q: %v", tt.sql, err)
		}
		if got != tt.want {
			t.Fatalf("rewrite %q = %q, want %q", tt.sql, got, tt.want)
		}
	}
}

// A failed clone is retried, but only up to mysqlShadowCloneMaxAttempts per review; later statements
// reuse the last error instead of paying the full clone time again.
func TestPrepareMySQLShadowValidationLimitsCloneAttempts(t *testing.T) {
	sourceDB, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer sourceDB.Close()
	rawMetaDB, metaMock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer rawMetaDB.Close()
	metaMock.ExpectExec(`CREATE DATABASE`).WillReturnError(assertErr("first failure"))
	metaMock.ExpectExec(`CREATE DATABASE`).WillReturnError(assertErr("second failure"))

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "RENAME TABLE a TO a_bak; RENAME TABLE b TO b_bak; RENAME TABLE c TO c_bak")
	if err != nil {
		t.Fatal(err)
	}
	handler := &TicketHandler{}
	state := &mysqlTableShadowState{}
	schemaInfo := &mysqlSchemaInfo{charset: "utf8mb4", collation: "utf8mb4_unicode_ci"}
	var errs []string
	for _, stmt := range parsed.Statements {
		_, _, prepErr, _ := handler.prepareMySQLShadowValidation(context.Background(), sourceDB, sqlx.NewDb(rawMetaDB, "sqlmock"), stmt, "app", nil, schemaInfo, nil, nil, state, nil, nil, reviewRuleConfig{})
		if prepErr == nil {
			t.Fatalf("statement %d: prepErr = nil, want clone failure", stmt.Seq)
		}
		errs = append(errs, prepErr.Error())
	}
	want := []string{"create shadow database failed: first failure", "create shadow database failed: second failure", "create shadow database failed: second failure"}
	if fmt.Sprint(errs) != fmt.Sprint(want) {
		t.Fatalf("errors = %q, want %q", errs, want)
	}
	if state.attempts != mysqlShadowCloneMaxAttempts {
		t.Fatalf("attempts = %d, want %d", state.attempts, mysqlShadowCloneMaxAttempts)
	}
	if err := metaMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Change plan DML is validated with EXPLAIN in the shadow; every table (and db.table.column reference)
// must point at its own database's shadow, while unqualified names belong to the block's database.
func TestRewriteMySQLDMLForSessionMapsEachSourceDatabase(t *testing.T) {
	session := &mysqlShadowSession{
		database:       "shadow_app_1",
		current:        "shadow_app_1",
		separate:       true,
		sourceDatabase: "app",
		shadows:        map[string]string{"b": "shadow_b_1", "c": "shadow_c_1"},
		created:        []string{"shadow_app_1", "shadow_b_1", "shadow_c_1"},
	}
	for _, tt := range []struct {
		sql  string
		want string
	}{
		{sql: "INSERT INTO b.test SELECT id FROM c.tset", want: "INSERT INTO `shadow_b_1`.`test` SELECT `id` FROM `shadow_c_1`.`tset`"},
		{sql: "UPDATE accounts SET active = 1", want: "UPDATE `shadow_app_1`.`accounts` SET `active`=1"},
		{sql: "DELETE FROM b.test WHERE b.test.id = 1", want: "DELETE FROM `shadow_b_1`.`test` WHERE `shadow_b_1`.`test`.`id`=1"},
	} {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tt.sql)
		if err != nil {
			t.Fatalf("parse %q: %v", tt.sql, err)
		}
		got, err := rewriteMySQLDMLForSession(context.Background(), parsed.Statements[0], "app", session)
		if err != nil {
			t.Fatalf("rewrite %q: %v", tt.sql, err)
		}
		if got != tt.want {
			t.Fatalf("rewrite %q = %q, want %q", tt.sql, got, tt.want)
		}
	}
}

// Concurrent reviews of the same database used to get identical shadow names within one millisecond,
// so the second CREATE DATABASE failed with "database exists". Names must be unique per process and
// keep the shadow_<seed>_<13-digit millis> format operators match on.
func TestGenerateShadowDatabaseNameIsUniqueUnderConcurrency(t *testing.T) {
	const count = 500
	names := make(chan string, count)
	var wg sync.WaitGroup
	for index := 0; index < count; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			names <- generateShadowDatabaseName("xdb_one")
		}()
	}
	wg.Wait()
	close(names)
	seen := make(map[string]bool, count)
	format := regexp.MustCompile(`^shadow_xdb_one_[0-9]{13}$`)
	for name := range names {
		if seen[name] {
			t.Fatalf("duplicate shadow database name %q", name)
		}
		if !format.MatchString(name) {
			t.Fatalf("shadow database name %q does not match the documented format", name)
		}
		seen[name] = true
	}
}

// PostgreSQL cannot drop the database the ticket is connected to, so that is refused at review time instead of
// failing at execution; other sessions make DROP DATABASE fail unless WITH (FORCE), so that is a warning.
func TestBuildPostgresDropDatabaseItems(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, "DROP DATABASE app; DROP DATABASE app_bak; DROP DATABASE old WITH (FORCE); CREATE DATABASE app_copy")
	if err != nil {
		t.Fatal(err)
	}
	items := buildPostgresDropDatabaseItems(parsed.Statements, "app")
	got := map[int]string{}
	for _, item := range items {
		if len(item.Issues) != 1 {
			t.Fatalf("statement %d issues = %v", item.Seq, item.Issues)
		}
		got[item.Seq] = item.Status + " " + item.Issues[0].Code
	}
	want := map[int]string{
		1: "error pg_drop_database.connected_database",
		2: "warn pg_drop_database.active_sessions",
	}
	if len(got) != len(want) || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("items = %v, want %v (WITH (FORCE) and CREATE DATABASE need no remark)", got, want)
	}
}
