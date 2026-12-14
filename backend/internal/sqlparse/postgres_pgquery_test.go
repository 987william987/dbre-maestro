package sqlparse

import (
	"strings"
	"testing"
)

// PostgreSQL tickets once accepted only CREATE TABLE, ALTER TABLE, DROP and TRUNCATE: CREATE INDEX, views,
// sequences, renames and COMMENT ON were all refused as "unknown". Every common schema statement must be
// recognised as DDL, and every data change as DML, including the ones that do not start with their verb.
func TestClassifyPostgresStatementAcceptsCommonDDLAndDML(t *testing.T) {
	cases := []struct {
		sql  string
		want StatementKind
	}{
		// tables
		{"CREATE TABLE t (id bigint PRIMARY KEY, v text)", StatementKindCreate},
		{"CREATE TABLE IF NOT EXISTS t (id bigint)", StatementKindCreate},
		{"CREATE UNLOGGED TABLE t (id bigint)", StatementKindCreate},
		{"CREATE TABLE t (id bigint, d date) PARTITION BY RANGE (d)", StatementKindCreate},
		{"CREATE TABLE t_2026 PARTITION OF t FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')", StatementKindCreate},
		{"CREATE TABLE t_copy AS SELECT * FROM t", StatementKindCreate},
		{"ALTER TABLE t ADD COLUMN IF NOT EXISTS note text", StatementKindAlter},
		{"ALTER TABLE t ALTER COLUMN v TYPE varchar(32)", StatementKindAlter},
		{"ALTER TABLE t ADD CONSTRAINT fk FOREIGN KEY (u) REFERENCES users(id) NOT VALID", StatementKindAlter},
		{"ALTER TABLE t VALIDATE CONSTRAINT fk", StatementKindAlter},
		{"ALTER TABLE t ATTACH PARTITION t_2026 FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')", StatementKindAlter},
		{"ALTER TABLE t DETACH PARTITION t_2026 CONCURRENTLY", StatementKindAlter},
		{"ALTER TABLE t RENAME COLUMN v TO value", StatementKindAlter},
		{"ALTER TABLE t RENAME TO t2", StatementKindAlter},
		{"ALTER TABLE t SET SCHEMA archive", StatementKindAlter},
		{"ALTER TABLE t OWNER TO app", StatementKindAlter},
		{"ALTER TABLE t ENABLE ROW LEVEL SECURITY", StatementKindAlter},
		{"DROP TABLE IF EXISTS t", StatementKindDrop},
		{"TRUNCATE TABLE t", StatementKindTruncate},
		// indexes
		{"CREATE INDEX idx ON t (v)", StatementKindCreate},
		{"CREATE INDEX CONCURRENTLY idx ON t (v)", StatementKindCreate},
		{"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uk ON t (v)", StatementKindCreate},
		{"CREATE INDEX idx ON t (lower(v)) WHERE v <> 'x'", StatementKindCreate},
		{"CREATE INDEX idx ON t USING gin (to_tsvector('simple', v))", StatementKindCreate},
		{"ALTER INDEX idx RENAME TO idx2", StatementKindAlter},
		{"REINDEX INDEX CONCURRENTLY idx", StatementKindAlter},
		{"DROP INDEX CONCURRENTLY IF EXISTS idx", StatementKindDrop},
		// other schema objects
		{"CREATE SEQUENCE s START 1000", StatementKindCreate},
		{"ALTER SEQUENCE s RESTART WITH 5000", StatementKindAlter},
		{"DROP SEQUENCE s", StatementKindDrop},
		{"CREATE VIEW v AS SELECT * FROM t", StatementKindCreate},
		{"CREATE OR REPLACE VIEW v AS SELECT id FROM t", StatementKindCreate},
		{"CREATE MATERIALIZED VIEW mv AS SELECT count(*) FROM t", StatementKindCreate},
		{"REFRESH MATERIALIZED VIEW CONCURRENTLY mv", StatementKindAlter},
		{"DROP VIEW v", StatementKindDrop},
		{"CREATE TYPE st AS ENUM ('a', 'b')", StatementKindCreate},
		{"ALTER TYPE st ADD VALUE 'c'", StatementKindAlter},
		{"CREATE TYPE pair AS (a int, b int)", StatementKindCreate},
		{"CREATE DOMAIN positive AS int CHECK (VALUE > 0)", StatementKindCreate},
		{"CREATE EXTENSION IF NOT EXISTS pg_trgm", StatementKindCreate},
		{"CREATE SCHEMA reporting", StatementKindCreate},
		{"DROP SCHEMA reporting", StatementKindDrop},
		{"COMMENT ON TABLE t IS 'x'", StatementKindAlter},
		{"COMMENT ON COLUMN t.v IS 'x'", StatementKindAlter},
		{"CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$", StatementKindCreate},
		{"CREATE OR REPLACE PROCEDURE p() LANGUAGE sql AS $$ SELECT 1 $$", StatementKindCreate},
		{"DROP FUNCTION f()", StatementKindDrop},
		{"CREATE TRIGGER trg BEFORE UPDATE ON t FOR EACH ROW EXECUTE FUNCTION f()", StatementKindCreate},
		{"DROP TRIGGER trg ON t", StatementKindDrop},
		{"CREATE POLICY p ON t USING (id = 1)", StatementKindCreate},
		{"CREATE STATISTICS s1 ON a, b FROM t", StatementKindCreate},
		// Renames and owner changes of table-level objects stay accepted.
		{"ALTER VIEW v RENAME TO v2", StatementKindAlter},
		{"ALTER SEQUENCE s RENAME TO s2", StatementKindAlter},
		{"ALTER TYPE st RENAME TO st2", StatementKindAlter},
		{"ALTER FUNCTION f() RENAME TO g", StatementKindAlter},
		{"ALTER FUNCTION f() OWNER TO app", StatementKindAlter},
		{"ALTER TYPE st OWNER TO app", StatementKindAlter},
		{"ALTER TRIGGER trg ON t RENAME TO trg2", StatementKindAlter},
		{"CREATE SCHEMA reporting AUTHORIZATION app", StatementKindCreate},
		{"CREATE SCHEMA reporting CREATE TABLE daily (d date)", StatementKindCreate},
		// data changes
		{"INSERT INTO t (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET v = EXCLUDED.v", StatementKindInsert},
		{"INSERT INTO t SELECT * FROM t2 RETURNING id", StatementKindInsert},
		{"UPDATE t SET v = u.name FROM users u WHERE u.id = t.id", StatementKindUpdate},
		{"DELETE FROM t USING users u WHERE u.id = t.id", StatementKindDelete},
		{"WITH picked AS (SELECT id FROM t) UPDATE t SET v = 'x' WHERE id IN (SELECT id FROM picked)", StatementKindUpdate},
		// Reads as a SELECT, but deletes rows.
		{"WITH gone AS (DELETE FROM t WHERE id = 7 RETURNING *) SELECT count(*) FROM gone", StatementKindDelete},
		{"WITH added AS (INSERT INTO t (id) VALUES (1) RETURNING id) SELECT * FROM added", StatementKindInsert},
		{"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN UPDATE SET v = s.v WHEN NOT MATCHED THEN INSERT (id, v) VALUES (s.id, s.v)", StatementKindMerge},
		// A plain read stays a read.
		{"WITH x AS (SELECT 1) SELECT * FROM x", StatementKindSelect},
		{"SELECT setval('s', 9000)", StatementKindSelect},
	}
	for _, tc := range cases {
		result, err := ParseSQL(DialectPostgres, tc.sql)
		if err != nil || len(result.Statements) != 1 {
			t.Errorf("%s: parse failed: %v", tc.sql, err)
			continue
		}
		if got := result.Statements[0].Kind; got != tc.want {
			t.Errorf("%s: kind = %s, want %s", tc.sql, got, tc.want)
		}
	}
}

// Statements outside schema and data changes stay refused, and each refusal must say what the statement
// is and what to do instead. The list is explicit on purpose: privileges, databases, server settings,
// maintenance and procedural code must not become runnable because of how a statement is named.
func TestClassifyPostgresStatementRefusesTheRestWithAReason(t *testing.T) {
	cases := []struct {
		sql  string
		hint string
	}{
		{"GRANT SELECT ON t TO PUBLIC", "Ask a DBA to apply them"},
		{"REVOKE SELECT ON t FROM PUBLIC", "manage privileges"},
		{"CREATE ROLE app LOGIN", "manage privileges"},
		{"ALTER ROLE app SET statement_timeout = 0", "manage privileges"},
		{"DROP ROLE app", "manage privileges"},
		{"VACUUM (ANALYZE) t", "SQL Editor admin mode"},
		{"ANALYZE t", "SQL Editor admin mode"},
		{"CLUSTER t USING t_pkey", "REINDEX [CONCURRENTLY]"},
		{"DO $$ BEGIN UPDATE t SET v = 'x'; END $$", "plain SQL statements"},
		{"CALL cleanup()", "plain SQL statements"},
		{"COPY t (id) FROM STDIN", "Use INSERT statements"},
		{"SET search_path TO other", "Choose the database and schema on the ticket"},
		{"SET ROLE postgres", "SET is not run by tickets"},
		{"BEGIN", "Remove BEGIN / COMMIT / ROLLBACK"},
		{"COMMIT", "whole-ticket execution mode"},
		{"ALTER DATABASE other SET work_mem = '1GB'", "managed by DBAs outside tickets"},
		{"ALTER SYSTEM SET work_mem = '1GB'", "managed by DBAs outside tickets"},
		{"LOCK TABLE t IN ACCESS EXCLUSIVE MODE", "Remove it"},
		// Renames and owner changes are accepted for table-level objects only. Renaming a role clears its MD5
		// password and locks the application out; databases, schemas and tablespaces are DBA business too.
		{"ALTER ROLE app RENAME TO app2", "not roles, databases, schemas, tablespaces"},
		{"ALTER DATABASE app RENAME TO app2", "Ask a DBA to apply this"},
		{"ALTER DATABASE app OWNER TO someone", "Ask a DBA to apply this"},
		{"ALTER SCHEMA reporting OWNER TO someone", "Ask a DBA to apply this"},
		{"ALTER SCHEMA reporting RENAME TO reports", "Ask a DBA to apply this"},
		{"ALTER TABLESPACE ts RENAME TO ts2", "Ask a DBA to apply this"},
		{"ALTER PUBLICATION p RENAME TO p2", "Ask a DBA to apply this"},
		{"ALTER SERVER s OWNER TO someone", "Ask a DBA to apply this"},
		// A schema element can grant privileges on any table.
		{"CREATE SCHEMA s GRANT ALL ON TABLE public.accounts TO PUBLIC", "Create the schema without the GRANT"},
	}
	for _, tc := range cases {
		result, err := ParseSQL(DialectPostgres, tc.sql)
		if err != nil || len(result.Statements) != 1 {
			t.Errorf("%s: parse failed: %v", tc.sql, err)
			continue
		}
		stmt := result.Statements[0]
		if stmt.Kind != StatementKindUnknown {
			t.Errorf("%s: kind = %s, must stay unknown so tickets refuse it", tc.sql, stmt.Kind)
		}
		if hint := PostgresUnsupportedStatementHint(stmt.AST); !strings.Contains(hint, tc.hint) {
			t.Errorf("%s: hint %q does not contain %q", tc.sql, hint, tc.hint)
		}
	}
}

// Statements written with CONCURRENTLY wait for other transactions instead of blocking them. The platform
// must recognise every form, because it gives all other DDL a lock timeout and a timed-out CREATE INDEX
// CONCURRENTLY leaves an INVALID index behind.
func TestPostgresDDLTraitsOf(t *testing.T) {
	concurrent := []string{
		"CREATE INDEX CONCURRENTLY idx ON orders (user_id)",
		"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uk ON public.users (email)",
		"DROP INDEX CONCURRENTLY IF EXISTS idx",
		"REINDEX INDEX CONCURRENTLY idx",
		"REINDEX (CONCURRENTLY) TABLE orders",
		"REFRESH MATERIALIZED VIEW CONCURRENTLY mv",
		"ALTER TABLE t DETACH PARTITION t_2026 CONCURRENTLY",
	}
	for _, sql := range concurrent {
		if traits, ok := PostgresDDLTraitsOf(sql); !ok || !traits.Concurrently {
			t.Errorf("%s: must be recognised as CONCURRENTLY (ok=%v traits=%+v)", sql, ok, traits)
		}
	}
	blocking := []string{
		"CREATE INDEX idx ON orders (user_id)",
		"DROP INDEX idx",
		"REINDEX INDEX idx",
		"REFRESH MATERIALIZED VIEW mv",
		"ALTER TABLE t DETACH PARTITION t_2026",
		"ALTER TABLE orders ADD COLUMN note text",
	}
	for _, sql := range blocking {
		if traits, ok := PostgresDDLTraitsOf(sql); !ok || traits.Concurrently {
			t.Errorf("%s: takes its locks directly and must get a lock timeout (ok=%v traits=%+v)", sql, ok, traits)
		}
	}

	traits, _ := PostgresDDLTraitsOf("CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uk ON reporting.users (email)")
	if !traits.CreatesIndexConcurrently || traits.IndexName != "uk" || traits.TableSchema != "reporting" || traits.TableName != "users" {
		t.Errorf("index target = %+v", traits)
	}
	if unnamed, _ := PostgresDDLTraitsOf("CREATE INDEX CONCURRENTLY ON orders (user_id)"); !unnamed.CreatesIndexConcurrently || unnamed.IndexName != "" || unnamed.TableName != "orders" {
		t.Errorf("unnamed index target = %+v", unnamed)
	}
}

// CREATE / DROP DATABASE are DDL like on MySQL; the review needs the dropped name (to refuse the ticket's own
// database) and whether WITH (FORCE) ends the other sessions.
func TestPostgresDatabaseStatements(t *testing.T) {
	cases := []struct {
		sql         string
		kind        StatementKind
		dropped     string
		force, drop bool
	}{
		{"CREATE DATABASE app_copy", StatementKindCreate, "", false, false},
		{"DROP DATABASE app_bak", StatementKindDrop, "app_bak", false, true},
		{"DROP DATABASE IF EXISTS \"App_Old\" WITH (FORCE)", StatementKindDrop, "App_Old", true, true},
	}
	for _, tc := range cases {
		result, err := ParseSQL(DialectPostgres, tc.sql)
		if err != nil || len(result.Statements) != 1 {
			t.Fatalf("%s: parse failed: %v", tc.sql, err)
		}
		stmt := result.Statements[0]
		if stmt.Kind != tc.kind {
			t.Errorf("%s: kind = %s, want %s", tc.sql, stmt.Kind, tc.kind)
		}
		name, force, ok := PostgresDroppedDatabase(stmt.AST)
		if ok != tc.drop || name != tc.dropped || force != tc.force {
			t.Errorf("%s: dropped = (%q, force %v, %v), want (%q, %v, %v)", tc.sql, name, force, ok, tc.dropped, tc.force, tc.drop)
		}
	}
}
