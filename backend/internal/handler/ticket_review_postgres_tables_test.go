package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	pg_query "github.com/pganalyze/pg_query_go/v6"
)

// The review shows the row count and size of the tables a statement works on. A statement whose object is
// an index, a view or a sequence names no table in its SQL: REINDEX INDEX once showed the index name in the
// table column with an empty size, and DROP INDEX / DROP VIEW / ALTER INDEX ... RENAME did the same. For
// indexes the table is looked up in the target database instead (see the tests below).
func TestPostgresReviewTableTargetsOnlyReturnsTables(t *testing.T) {
	cases := []struct {
		sql  string
		want string // schema.table, comma separated; "" when the statement names no table
	}{
		{"CREATE TABLE orders (id bigint)", "public.orders"},
		{"ALTER TABLE reporting.orders ADD COLUMN note text", "reporting.orders"},
		{"ALTER TABLE orders RENAME TO orders_old", "public.orders"},
		{"ALTER TABLE orders RENAME COLUMN note TO memo", "public.orders"},
		{"ALTER TABLE orders RENAME CONSTRAINT ck TO ck2", "public.orders"},
		{"DROP TABLE orders, reporting.daily", "public.orders,reporting.daily"},
		{"TRUNCATE orders", "public.orders"},
		{"CREATE INDEX CONCURRENTLY idx ON orders (user_id)", "public.orders"},
		{"REINDEX TABLE CONCURRENTLY orders", "public.orders"},
		{"CREATE TRIGGER trg BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION f()", "public.orders"},
		{"CREATE POLICY p ON orders USING (user_id = 1)", "public.orders"},
		{"INSERT INTO orders (id) VALUES (1)", "public.orders"},
		{"MERGE INTO orders o USING s ON o.id = s.id WHEN MATCHED THEN DELETE", "public.orders"},

		{"REINDEX INDEX CONCURRENTLY orders_pkey", ""},
		{"REINDEX SCHEMA public", ""},
		{"DROP INDEX CONCURRENTLY idx_orders_user", ""},
		{"DROP VIEW v_orders", ""},
		{"DROP SEQUENCE seq_order_no", ""},
		{"DROP MATERIALIZED VIEW mv_user_total", ""},
		{"DROP FUNCTION f()", ""},
		{"ALTER INDEX idx_orders_user RENAME TO idx_orders_user_id", ""},
		{"ALTER INDEX idx_orders_user SET (fillfactor = 90)", ""},
		{"ALTER VIEW v_orders RENAME TO v_orders2", ""},
		{"ALTER SEQUENCE seq_order_no RESTART WITH 5000", ""},
		{"REFRESH MATERIALIZED VIEW CONCURRENTLY mv_user_total", ""},
		{"CREATE VIEW v AS SELECT * FROM orders", ""},
		{"COMMENT ON TABLE orders IS 'x'", ""},
	}
	for _, tc := range cases {
		result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, tc.sql)
		if err != nil || len(result.Statements) != 1 {
			t.Errorf("%s: parse failed: %v", tc.sql, err)
			continue
		}
		var got []string
		for _, target := range postgresReviewTableTargets(result.Statements[0], "app") {
			if target.database != "app" {
				t.Errorf("%s: database = %q, want the selected database", tc.sql, target.database)
			}
			got = append(got, target.schema+"."+target.table)
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: tables = %q, want %q", tc.sql, strings.Join(got, ","), tc.want)
		}
	}
}

// PostgreSQL statements on an index do not mention its table (MySQL's DROP INDEX idx ON t does). The
// statements that need the lookup must be recognised, and only those.
func TestPostgresStatementIndexes(t *testing.T) {
	cases := map[string]string{
		"REINDEX INDEX CONCURRENTLY orders_pkey":                    "orders_pkey",
		"DROP INDEX CONCURRENTLY IF EXISTS reporting.idx_daily, i2": "reporting.idx_daily,i2",
		"ALTER INDEX idx_orders_user RENAME TO idx_orders_user_id":  "idx_orders_user",
		"ALTER INDEX idx_orders_user SET (fillfactor = 90)":         "idx_orders_user",
		"REINDEX TABLE orders":                                      "",
		"DROP TABLE orders":                                         "",
		"CREATE INDEX idx ON orders (user_id)":                      "",
		"ALTER TABLE orders RENAME TO orders_old":                   "",
		"DROP VIEW v_orders":                                        "",
	}
	for sql, want := range cases {
		result, err := sqlparse.ParseSQL(sqlparse.DialectPostgres, sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		var got []string
		for _, index := range postgresStatementIndexes(result.Statements[0].AST.(*pg_query.Node)) {
			name := index.GetRelname()
			if index.GetSchemaname() != "" {
				name = index.GetSchemaname() + "." + name
			}
			got = append(got, name)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("%s: indexes = %q, want %q", sql, strings.Join(got, ","), want)
		}
	}
}

// The table an index belongs to comes from the target's catalog. With the same index name in several
// schemas, the size of the wrong table would mislead, so an ambiguous name resolves to nothing.
func TestPostgresIndexOwnerLookup(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("FROM pg_index i").WithArgs("orders_pkey", "idx_daily").
		WillReturnRows(sqlmock.NewRows([]string{"index", "index_schema", "table_schema", "table"}).
			AddRow("orders_pkey", "public", "public", "orders").
			AddRow("idx_daily", "reporting", "reporting", "daily").
			AddRow("idx_daily", "archive", "archive", "daily_old"))
	owners, err := queryPostgresIndexOwners(context.Background(), db, []string{"orders_pkey", "idx_daily"})
	if err != nil {
		t.Fatal(err)
	}
	if owner, ok := pickPostgresIndexOwner(owners["orders_pkey"], ""); !ok || owner.table != "orders" || owner.tableSchema != "public" {
		t.Errorf("the only index of that name: %+v %v", owner, ok)
	}
	if owner, ok := pickPostgresIndexOwner(owners["idx_daily"], "reporting"); !ok || owner.table != "daily" {
		t.Errorf("the schema named in the SQL decides: %+v %v", owner, ok)
	}
	if _, ok := pickPostgresIndexOwner(owners["idx_daily"], ""); ok {
		t.Error("an unqualified name that exists in two schemas, neither of them public, must not be guessed")
	}
	if _, ok := pickPostgresIndexOwner(owners["missing"], ""); ok {
		t.Error("an index that does not exist yet has no table")
	}
}
