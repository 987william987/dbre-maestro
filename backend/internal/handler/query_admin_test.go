package handler

import (
	"context"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func TestLoadSQLEditorAdminAppTimeoutDefaultsWhenSettingsUnavailable(t *testing.T) {
	h := &QueryHandler{}
	if got := h.loadSQLEditorAdminAppTimeout(context.Background()); got != defaultAdminQueryTimeout {
		t.Fatalf("loadSQLEditorAdminAppTimeout() = %v, want %v", got, defaultAdminQueryTimeout)
	}
}

func TestAdminStatementReturnsRows(t *testing.T) {
	tests := []struct {
		name      string
		statement string
		want      bool
	}{
		{name: "select", statement: "SELECT * FROM users", want: true},
		{name: "show", statement: "SHOW GRANTS FOR app", want: true},
		{name: "cte", statement: "WITH active AS (SELECT 1) SELECT * FROM active", want: true},
		{name: "update", statement: "UPDATE users SET active = 1", want: false},
		{name: "update returning on new line", statement: "UPDATE users SET active = 1\nRETURNING id", want: true},
		{name: "ddl", statement: "ALTER TABLE users ADD COLUMN note text", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := adminStatementReturnsRows(tt.statement); got != tt.want {
				t.Fatalf("adminStatementReturnsRows(%q) = %v, want %v", tt.statement, got, tt.want)
			}
		})
	}
}

func TestAdminModeRequiresExactlyOneStatement(t *testing.T) {
	if got := len(splitSQLStatementsForLimit("SELECT 1; SELECT 2")); got != 2 {
		t.Fatalf("statement count = %d, want 2", got)
	}
	if got := len(splitSQLStatementsForLimit("SELECT ';' AS separator;")); got != 1 {
		t.Fatalf("quoted semicolon statement count = %d, want 1", got)
	}
}

func TestAdminAuditStatementRedactsCredentials(t *testing.T) {
	for _, statement := range []string{
		"CREATE USER app IDENTIFIED BY 'secret'",
		"ALTER ROLE app PASSWORD 'secret'",
	} {
		if got := adminAuditStatement(statement); got != "[REDACTED SENSITIVE ADMIN STATEMENT]" {
			t.Fatalf("adminAuditStatement(%q) = %q", statement, got)
		}
	}

	if got := adminAuditStatement("UPDATE users SET active = 1"); got != "UPDATE users SET active = 1" {
		t.Fatalf("non-sensitive statement = %q", got)
	}
}

func TestAdminPostgresStatementTranslatesSupportedMetaCommands(t *testing.T) {
	tests := map[string]string{
		`\l`:        "pg_catalog.pg_database",
		`\list`:     "pg_catalog.pg_database",
		`\dt`:       "pg_catalog.pg_tables",
		`\dn`:       "pg_catalog.pg_namespace",
		`\du`:       "pg_catalog.pg_roles",
		`\c app`:    "current_database()",
		`\conninfo`: "current_database()",
	}
	for command, expectedFragment := range tests {
		statement, err := adminPostgresStatement("postgres", command)
		if err != nil {
			t.Fatalf("adminPostgresStatement(%q) returned error: %v", command, err)
		}
		if !strings.Contains(statement, expectedFragment) {
			t.Fatalf("adminPostgresStatement(%q) = %q, want fragment %q", command, statement, expectedFragment)
		}
	}
}

func TestPostgresDatabaseFromConnect(t *testing.T) {
	for _, command := range []string{`\c app`, `\connect app`} {
		database, ok, err := postgresDatabaseFromConnect(command)
		if err != nil || !ok || database != "app" {
			t.Fatalf("postgresDatabaseFromConnect(%q) = %q, %v, %v", command, database, ok, err)
		}
	}
	if _, ok, err := postgresDatabaseFromConnect(`\c`); err == nil || !ok {
		t.Fatalf("expected missing database error, got ok=%v err=%v", ok, err)
	}
}

func TestAdminPostgresStatementRejectsUnsupportedMetaCommand(t *testing.T) {
	if _, err := adminPostgresStatement("postgres", `\copy users TO '/tmp/users.csv'`); err == nil || !strings.Contains(err.Error(), "unsupported psql meta-command") {
		t.Fatalf("expected unsupported psql meta-command error, got %v", err)
	}
	if got, err := adminPostgresStatement("mysql", `\l`); err != nil || got != `\l` {
		t.Fatalf("MySQL statement = %q, %v", got, err)
	}
}

// The admin app timeout only cancels the Go context; without a matching session timeout the
// database keeps running the statement after the request has already returned a timeout.
func TestSetAdminSessionTimeoutAppliesAdminTimeoutOnDatabase(t *testing.T) {
	tests := []struct {
		dbType string
		want   string
	}{
		{dbType: "mysql", want: "SET SESSION max_execution_time = 5000"},
		{dbType: "postgres", want: "SET statement_timeout = 5000"},
		{dbType: "postgresql", want: "SET statement_timeout = 5000"},
	}
	for _, tt := range tests {
		t.Run(tt.dbType, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()
			mock.ExpectExec(tt.want).WillReturnResult(sqlmock.NewResult(0, 0))
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := setAdminSessionTimeout(context.Background(), conn, tt.dbType, 5*time.Second); err != nil {
				t.Fatalf("setAdminSessionTimeout() error = %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Cancelling the Go context only drops the client side; MySQL keeps running DML/DDL (and SELECTs
// if max_execution_time was not applied), so an admin timeout must also kill the database thread.
func TestKillAdminStatementAfterTimeout(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancelCanceled := context.WithCancel(context.Background())
	cancelCanceled()
	query := activeSQLQuery{UserID: 1, ConnectionID: 12, DBType: "mysql", MySQLThreadID: 12557597}

	tests := []struct {
		name        string
		ctx         context.Context
		queryID     string
		register    bool
		userStopped bool
		wantKill    bool
	}{
		{name: "timeout without query execution id kills thread", ctx: expired, wantKill: true},
		{name: "timeout with registered query kills thread", ctx: expired, queryID: "q1", register: true, wantKill: true},
		{name: "timeout after user stop does not kill twice", ctx: expired, queryID: "q1", register: true, userStopped: true, wantKill: false},
		{name: "user cancel is not a timeout", ctx: canceled, wantKill: false},
		{name: "finished statement is not killed", ctx: context.Background(), wantKill: false},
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
			var killed []uint64
			killAdminStatementAfterTimeout(tt.ctx, registry, tt.queryID, query, func(_ context.Context, q activeSQLQuery) error {
				killed = append(killed, q.MySQLThreadID)
				return nil
			})
			if tt.wantKill && (len(killed) != 1 || killed[0] != query.MySQLThreadID) {
				t.Fatalf("killed=%v, want thread %d killed once", killed, query.MySQLThreadID)
			}
			if !tt.wantKill && len(killed) != 0 {
				t.Fatalf("killed=%v, want no kill", killed)
			}
			if tt.register {
				if _, stillActive := registry.cancelAny(tt.queryID); stillActive {
					t.Fatalf("query %q still registered after timeout handling", tt.queryID)
				}
			}
		})
	}
}
