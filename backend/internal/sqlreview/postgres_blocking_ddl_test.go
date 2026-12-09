package sqlreview

import (
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
	pg_query "github.com/pganalyze/pg_query_go/v6"
)

func blockingCodes(t *testing.T, sql string, created map[string]bool) []string {
	t.Helper()
	result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, sql)
	if err != nil || len(result.Statements) != 1 {
		t.Fatalf("%s: %v", sql, err)
	}
	var codes []string
	for _, issue := range PostgresBlockingDDLIssues(result.Statements[0].AST.(*pg_query.Node), created) {
		if issue.Text == "" {
			t.Errorf("%s: issue %s has no text", sql, issue.Code)
		}
		codes = append(codes, issue.Code)
	}
	return codes
}

// On a table in use these statements hold a strong lock for their whole run. The review must point them
// out together with the usual way around, and must stay quiet for the forms that already avoid the lock.
func TestPostgresBlockingDDLIssues(t *testing.T) {
	cases := []struct {
		sql  string
		want string
	}{
		{"CREATE INDEX idx ON orders (user_id)", "pg_blocking_ddl.create_index"},
		{"CREATE UNIQUE INDEX uk ON users (email)", "pg_blocking_ddl.create_index"},
		{"CREATE INDEX CONCURRENTLY idx ON orders (user_id)", ""},
		{"REINDEX INDEX idx", "pg_blocking_ddl.reindex"},
		{"REINDEX INDEX CONCURRENTLY idx", ""},
		{"REFRESH MATERIALIZED VIEW mv", "pg_blocking_ddl.refresh_matview"},
		{"REFRESH MATERIALIZED VIEW CONCURRENTLY mv", ""},
		{"ALTER TABLE orders ALTER COLUMN status TYPE varchar(32)", "pg_blocking_ddl.alter_column_type"},
		{"ALTER TABLE users ALTER COLUMN name SET NOT NULL", "pg_blocking_ddl.set_not_null"},
		{"ALTER TABLE orders ADD CONSTRAINT fk FOREIGN KEY (user_id) REFERENCES users(id)", "pg_blocking_ddl.add_constraint"},
		{"ALTER TABLE orders ADD CONSTRAINT ck CHECK (amount >= 0)", "pg_blocking_ddl.add_constraint"},
		{"ALTER TABLE orders ADD CONSTRAINT fk FOREIGN KEY (user_id) REFERENCES users(id) NOT VALID", ""},
		{"ALTER TABLE orders VALIDATE CONSTRAINT fk", ""},
		// Fast, metadata-only changes are not reported.
		{"ALTER TABLE orders ADD COLUMN note text", ""},
		{"ALTER TABLE orders ALTER COLUMN status SET DEFAULT 'open'", ""},
		{"ALTER TABLE orders RENAME COLUMN note TO memo", ""},
		{"ALTER INDEX idx RENAME TO idx2", ""},
		{"COMMENT ON TABLE orders IS 'x'", ""},
	}
	for _, tc := range cases {
		got := strings.Join(blockingCodes(t, tc.sql, nil), ",")
		if got != tc.want {
			t.Errorf("%s: issues = %q, want %q", tc.sql, got, tc.want)
		}
	}
}

// A table created earlier in the same ticket is empty and nobody uses it yet: indexing or altering it
// blocks no one, and asking for CONCURRENTLY there would only be noise.
func TestPostgresBlockingDDLIgnoresTablesCreatedInTheSameTicket(t *testing.T) {
	result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, "CREATE TABLE reporting.daily (d date, n bigint)")
	if err != nil {
		t.Fatal(err)
	}
	created := map[string]bool{PostgresCreatedTable(result.Statements[0].AST.(*pg_query.Node)): true}
	if !created["reporting.daily"] {
		t.Fatalf("created = %v", created)
	}
	if codes := blockingCodes(t, "CREATE INDEX idx_daily ON reporting.daily (d)", created); len(codes) != 0 {
		t.Errorf("an index on a table created in this ticket must not be reported: %v", codes)
	}
	if codes := blockingCodes(t, "ALTER TABLE reporting.daily ALTER COLUMN n SET NOT NULL", created); len(codes) != 0 {
		t.Errorf("altering a table created in this ticket must not be reported: %v", codes)
	}
	if codes := blockingCodes(t, "CREATE INDEX idx_orders ON orders (user_id)", created); len(codes) != 1 {
		t.Errorf("another table is still reported: %v", codes)
	}
}
