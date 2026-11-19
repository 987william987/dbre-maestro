//go:build integration

package handler

import (
	"context"
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// The admin console must show whatever the server returns, like the mysql / psql clients. It used to guess
// from the leading keyword, so CALL procedures (mysql.rds_show_configuration) printed "CALL OK, 0 rows"
// and dropped their rows. Run against real servers: ADMIN_IT_MYSQL_DSN, ADMIN_IT_PG_DSN.
func adminITConn(t *testing.T, driver, env string) *sql.Conn {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("%s is not set", env)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func adminITRun(t *testing.T, conn *sql.Conn, dbType, statement string) map[string]any {
	t.Helper()
	result, err := executeAdminStatement(context.Background(), conn, dbType, statement)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return result
}

func adminITExpectRows(t *testing.T, result map[string]any, statement string, wantColumns, wantRows int) {
	t.Helper()
	if columns := result["columns"].([]string); len(columns) != wantColumns || result["row_count"] != wantRows {
		t.Fatalf("%s: columns=%v rows=%v, want %d columns and %d rows", statement, columns, result["rows"], wantColumns, wantRows)
	}
}

func adminITExpectAffected(t *testing.T, result map[string]any, statement, command string, want int64) {
	t.Helper()
	if len(result["columns"].([]string)) != 0 || result["affected_rows"] != want || result["command"] != command {
		t.Fatalf("%s: result=%v, want %s OK with %d affected rows", statement, result, command, want)
	}
}

func TestAdminStatementIntegrationMySQL(t *testing.T) {
	conn := adminITConn(t, "mysql", "ADMIN_IT_MYSQL_DSN")
	for _, setup := range []string{
		"DROP TABLE IF EXISTS admin_it", "CREATE TABLE admin_it (id INT PRIMARY KEY, v INT)", "INSERT INTO admin_it VALUES (1, 0), (2, 0), (3, 0)",
		"DROP PROCEDURE IF EXISTS show_config", "CREATE PROCEDURE show_config() SELECT 'binlog retention hours' AS name, '72' AS value",
		"DROP PROCEDURE IF EXISTS two_sets", "CREATE PROCEDURE two_sets() BEGIN SELECT 1 AS a; SELECT 2 AS b, 3 AS c; END",
		"DROP PROCEDURE IF EXISTS no_rows", "CREATE PROCEDURE no_rows() UPDATE admin_it SET v = 9 WHERE id = 3",
	} {
		adminITRun(t, conn, "mysql", setup)
	}

	adminITExpectRows(t, adminITRun(t, conn, "mysql", "SELECT id, v FROM admin_it ORDER BY id"), "SELECT", 2, 3)
	adminITExpectRows(t, adminITRun(t, conn, "mysql", "SHOW TABLES"), "SHOW TABLES", 1, 1)
	adminITExpectRows(t, adminITRun(t, conn, "mysql", "CALL show_config()"), "CALL with a result set", 2, 1)
	adminITExpectAffected(t, adminITRun(t, conn, "mysql", "UPDATE admin_it SET v = 1 WHERE id <= 2"), "UPDATE", "UPDATE", 2)
	adminITExpectAffected(t, adminITRun(t, conn, "mysql", "ALTER TABLE admin_it ADD COLUMN note INT NOT NULL DEFAULT 0"), "ALTER", "ALTER", 0)
	adminITExpectAffected(t, adminITRun(t, conn, "mysql", "CALL no_rows()"), "CALL without a result set", "CALL", 1)

	multi := adminITRun(t, conn, "mysql", "CALL two_sets()")
	sets, ok := multi["result_sets"].([]adminResultSet)
	if !ok || len(sets) != 2 || len(sets[1].Columns) != 2 {
		t.Fatalf("CALL with two result sets: %v, want both sets", multi)
	}
}

func TestAdminStatementIntegrationPostgres(t *testing.T) {
	conn := adminITConn(t, "pgx", "ADMIN_IT_PG_DSN")
	for _, setup := range []string{
		"DROP TABLE IF EXISTS admin_it", "CREATE TABLE admin_it (id INT PRIMARY KEY, v INT)", "INSERT INTO admin_it VALUES (1, 0), (2, 0), (3, 0)",
		"CREATE OR REPLACE PROCEDURE touch_it() LANGUAGE SQL AS $$ UPDATE admin_it SET v = 9 WHERE id = 3 $$",
	} {
		adminITRun(t, conn, "postgres", setup)
	}

	adminITExpectRows(t, adminITRun(t, conn, "postgres", "SELECT id, v FROM admin_it ORDER BY id"), "SELECT", 2, 3)
	adminITExpectRows(t, adminITRun(t, conn, "postgres", "VALUES (1, 'a'), (2, 'b')"), "VALUES", 2, 2)
	adminITExpectRows(t, adminITRun(t, conn, "postgres", "UPDATE admin_it SET v = 1 WHERE id = 1 RETURNING id"), "UPDATE RETURNING", 1, 1)
	adminITExpectAffected(t, adminITRun(t, conn, "postgres", "UPDATE admin_it SET v = 2 WHERE id <= 2"), "UPDATE", "UPDATE", 2)
	adminITExpectAffected(t, adminITRun(t, conn, "postgres", "ALTER TABLE admin_it ADD COLUMN note INT"), "ALTER", "ALTER", 0)
	adminITExpectAffected(t, adminITRun(t, conn, "postgres", "CALL touch_it()"), "CALL", "CALL", 0)

	row := adminITRun(t, conn, "postgres", "SELECT NULL::text AS empty, 1.50::numeric AS amount")["rows"].([][]any)[0]
	if row[0] != nil || row[1] != "1.50" {
		t.Fatalf("values = %v, want NULL kept and numeric shown as the server prints it", row)
	}
}
