package sqlpolicy

import (
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

func TestCheckTicketStatementKinds(t *testing.T) {
	t.Run("ddl accepts ddl only", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDDL, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindCreate},
			{Seq: 2, Kind: sqlparse.StatementKindAlter},
		})
		if err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("ddl rejects dml", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDDL, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindCreate},
			{Seq: 2, Kind: sqlparse.StatementKindUpdate},
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("dml accepts dml only", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDML, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindSet},
			{Seq: 2, Kind: sqlparse.StatementKindUpdate},
			{Seq: 3, Kind: sqlparse.StatementKindDelete},
		})
		if err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("dml accepts set with insert", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDML, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindSet},
			{Seq: 2, Kind: sqlparse.StatementKindInsert},
		})
		if err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("dml rejects set without mutation", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDML, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindSet},
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ddl rejects set", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDDL, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindSet},
			{Seq: 2, Kind: sqlparse.StatementKindAlter},
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("dml rejects ddl", func(t *testing.T) {
		err := CheckTicketStatementKinds(model.TicketTypeDML, []sqlparse.ParsedStatement{
			{Seq: 1, Kind: sqlparse.StatementKindUpdate},
			{Seq: 2, Kind: sqlparse.StatementKindCreate},
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

// A refused statement must tell the submitter what it is and what to do instead; "statement 1 is unknown"
// alone left people guessing why a perfectly valid PostgreSQL statement was turned down.
func TestCheckTicketStatementKindsExplainsEveryRefusal(t *testing.T) {
	parse := func(sql string) []sqlparse.ParsedStatement {
		result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return result.Statements
	}
	cases := []struct {
		name       string
		ticketType model.TicketType
		sql        string
		want       string
	}{
		{"schema change in a DML ticket", model.TicketTypeDML, "TRUNCATE orders", "submit it in a DDL ticket"},
		{"index in a DML ticket", model.TicketTypeDML, "CREATE INDEX CONCURRENTLY i ON orders (user_id)", "submit it in a DDL ticket"},
		{"data change in a DDL ticket", model.TicketTypeDDL, "UPDATE orders SET status = 'x' WHERE id = 1", "submit it in a DML ticket"},
		{"MERGE in a DDL ticket", model.TicketTypeDDL, "MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE", "submit it in a DML ticket"},
		{"SELECT setval in a DML ticket", model.TicketTypeDML, "SELECT setval('s', 9000)", "ALTER SEQUENCE ... RESTART WITH n in a DDL ticket"},
		{"GRANT", model.TicketTypeDDL, "GRANT SELECT ON orders TO PUBLIC", "Ask a DBA to apply them"},
		{"VACUUM", model.TicketTypeDDL, "VACUUM orders", "SQL Editor admin mode"},
		{"DO block", model.TicketTypeDML, "DO $$ BEGIN NULL; END $$", "plain SQL statements"},
		{"transaction control", model.TicketTypeDML, "BEGIN; UPDATE orders SET status = 'x' WHERE id = 1; COMMIT", "Remove BEGIN / COMMIT / ROLLBACK"},
	}
	for _, tc := range cases {
		err := CheckTicketStatementKinds(tc.ticketType, parse(tc.sql))
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Statement 1 (") {
			t.Errorf("%s: error %v does not name the statement and contain %q", tc.name, err, tc.want)
		}
	}

	// What tickets are for keeps working: MERGE and a data-modifying CTE are DML; REINDEX is DDL.
	for sql, ticketType := range map[string]model.TicketType{
		"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE":             model.TicketTypeDML,
		"WITH gone AS (DELETE FROM t WHERE id = 7 RETURNING *) SELECT * FROM gone": model.TicketTypeDML,
		"REINDEX INDEX CONCURRENTLY idx":                                           model.TicketTypeDDL,
		"CREATE INDEX CONCURRENTLY idx ON t (v); COMMENT ON TABLE t IS 'x'":        model.TicketTypeDDL,
	} {
		if err := CheckTicketStatementKinds(ticketType, parse(sql)); err != nil {
			t.Errorf("%s must be accepted in a %s ticket: %v", sql, ticketType, err)
		}
	}
}

// The review marks every refused statement: stopping at the first one showed the next DROP DATABASE as passed
// although it would be refused too. The message names the statement by its keywords, not an internal kind.
func TestCheckTicketStatementKindsReportsEveryRefusedStatement(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, "GRANT SELECT ON orders TO PUBLIC;\nCREATE TABLE ok (id int);\n-- clean up\nVACUUM orders")
	if err != nil {
		t.Fatal(err)
	}
	checkErr := CheckTicketStatementKinds(model.TicketTypeDDL, parsed.Statements)
	kinds, ok := checkErr.(*ErrTicketStatementKinds)
	if !ok {
		t.Fatalf("error = %T %v, want *ErrTicketStatementKinds", checkErr, checkErr)
	}
	bySeq := kinds.BySeq()
	if len(bySeq) != 2 || bySeq[1] == nil || bySeq[3] == nil || bySeq[2] != nil {
		t.Fatalf("refused statements = %v, want 1 and 3", bySeq)
	}
	if got := bySeq[1].Error(); !strings.HasPrefix(got, "Statement 1 (GRANT) cannot be submitted in a DDL ticket.") {
		t.Errorf("statement 1 message = %q", got)
	}
	if got := bySeq[3].Error(); !strings.HasPrefix(got, "Statement 3 (VACUUM) cannot be submitted in a DDL ticket.") {
		t.Errorf("statement 3 message skips the leading comment and names VACUUM: %q", got)
	}
	if strings.Contains(checkErr.Error(), "unknown") {
		t.Errorf("message must not show the internal kind: %q", checkErr.Error())
	}
}

// CREATE DATABASE and DROP DATABASE are accepted in a PostgreSQL DDL ticket, as in a MySQL one.
func TestPostgresDatabaseStatementsAreDDL(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, "CREATE DATABASE app_copy; DROP DATABASE app_bak; DROP DATABASE IF EXISTS old WITH (FORCE)")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckTicketStatementKinds(model.TicketTypeDDL, parsed.Statements); err != nil {
		t.Fatalf("database statements must be accepted in a DDL ticket: %v", err)
	}
	if err := CheckTicketStatementKinds(model.TicketTypeDML, parsed.Statements); err == nil {
		t.Fatal("database statements must be refused in a DML ticket")
	}
}
