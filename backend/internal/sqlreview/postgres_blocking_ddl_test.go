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
		// PRIMARY KEY / UNIQUE build their index under ACCESS EXCLUSIVE unless an index built CONCURRENTLY is attached.
		{"ALTER TABLE orders ADD PRIMARY KEY (id)", "pg_blocking_ddl.add_unique_index"},
		{"ALTER TABLE users ADD CONSTRAINT uk_email UNIQUE (email)", "pg_blocking_ddl.add_unique_index"},
		{"ALTER TABLE users ADD CONSTRAINT uk_email UNIQUE USING INDEX uk_users_email", ""},
		{"ALTER TABLE orders ADD CONSTRAINT orders_pkey PRIMARY KEY USING INDEX orders_id_idx", ""},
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

	// CREATE TABLE IF NOT EXISTS may leave an existing (large) table in place, so it is not a new table.
	for _, sql := range []string{"CREATE TABLE IF NOT EXISTS orders (id bigint)", "CREATE TABLE IF NOT EXISTS orders_copy AS SELECT * FROM orders"} {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, sql)
		if err != nil {
			t.Fatal(err)
		}
		if key := PostgresCreatedTable(parsed.Statements[0].AST.(*pg_query.Node)); key != "" {
			t.Errorf("%s: counted as a table created in this ticket (%q)", sql, key)
		}
	}
}

// "UPDATE/DELETE without WHERE" must also catch a modification inside a WITH clause: WITH gone AS (DELETE
// FROM users RETURNING 1) SELECT ... reads as a SELECT but deletes every row. PostgreSQL DML has no EXPLAIN
// row check and no rollback statements, so this rule is the main guard. MERGE always carries an ON condition.
func TestPostgresDMLNoWhereCoversWithClauses(t *testing.T) {
	cases := []struct {
		sql  string
		flag bool
	}{
		{"DELETE FROM users", true},
		{"UPDATE users SET name = 'x'", true},
		{"DELETE FROM users WHERE id = 1", false},
		{"WITH gone AS (DELETE FROM users RETURNING 1) SELECT count(*) FROM gone", true},
		{"WITH gone AS (DELETE FROM users WHERE id = 1 RETURNING 1) SELECT count(*) FROM gone", false},
		{"WITH changed AS (UPDATE users SET name = 'x' RETURNING id) SELECT * FROM changed", true},
		{"WITH x AS (UPDATE users SET name = 'x' RETURNING id) INSERT INTO audit (id) SELECT id FROM x", true},
		// A WHERE on the outer statement does not bound the CTE.
		{"WITH gone AS (DELETE FROM users RETURNING id) UPDATE orders SET status = 'x' WHERE user_id IN (SELECT id FROM gone)", true},
		// Nested WITH clauses.
		{"WITH a AS (WITH b AS (DELETE FROM users RETURNING id) SELECT id FROM b) SELECT * FROM a", true},
		{"WITH picked AS (SELECT id FROM users WHERE id < 5) UPDATE users SET name = 'x' WHERE id IN (SELECT id FROM picked)", false},
		{"MERGE INTO users u USING s ON u.id = s.id WHEN MATCHED THEN DELETE", false},
		{"INSERT INTO users (id) VALUES (1)", false},
	}
	for _, tc := range cases {
		result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, tc.sql)
		if err != nil || len(result.Statements) != 1 {
			t.Fatalf("%s: %v", tc.sql, err)
		}
		issues := RunStaticChecksParsed(result.Statements[0], map[string]bool{"dml_no_where": true})
		if flagged := len(issues) > 0 && issues[0].Code == "dml_no_where"; flagged != tc.flag {
			t.Errorf("%s: flagged = %v, want %v (%v)", tc.sql, flagged, tc.flag, issues)
		}
	}
}
