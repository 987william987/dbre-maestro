//go:build integration

package job

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// Runs the bloat estimate against a real PostgreSQL (MAESTRO_TEST_PG_DSN) where the true answer is known:
// a table with 60% of its rows deleted must come out near 60%, an untouched copy near 0%, partitions are
// added up under their root, and a table that was never analyzed is left out instead of reported as 0.
func TestPostgresBloatEstimateAgainstRealDatabase(t *testing.T) {
	dsn := os.Getenv("MAESTRO_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MAESTRO_TEST_PG_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, statement := range []string{
		`DROP SCHEMA IF EXISTS bloat_it CASCADE`,
		`CREATE SCHEMA bloat_it`,
		`CREATE TABLE bloat_it.fresh (id bigserial PRIMARY KEY, user_id bigint NOT NULL, status varchar(16), note text)`,
		`INSERT INTO bloat_it.fresh (user_id, status, note) SELECT g % 5000, 'open', repeat('x', 40) FROM generate_series(1, 200000) g`,
		`CREATE TABLE bloat_it.bloated (LIKE bloat_it.fresh INCLUDING ALL)`,
		`INSERT INTO bloat_it.bloated (id, user_id, status, note) SELECT g, g % 5000, 'open', repeat('x', 40) FROM generate_series(1, 200000) g`,
		`DELETE FROM bloat_it.bloated WHERE id % 10 < 6`,
		`CREATE TABLE bloat_it.parted (id bigint NOT NULL, d date NOT NULL, v text, PRIMARY KEY (id, d)) PARTITION BY RANGE (d)`,
		`CREATE TABLE bloat_it.parted_a PARTITION OF bloat_it.parted FOR VALUES FROM ('2026-01-01') TO ('2026-07-01')`,
		`CREATE TABLE bloat_it.parted_b PARTITION OF bloat_it.parted FOR VALUES FROM ('2026-07-01') TO ('2027-01-01')`,
		`INSERT INTO bloat_it.parted SELECT g, DATE '2026-01-01' + (g % 360), repeat('y', 60) FROM generate_series(1, 100000) g`,
		`DELETE FROM bloat_it.parted WHERE id % 2 = 0`,
		`CREATE TABLE bloat_it.never_analyzed (id int)`,
		`INSERT INTO bloat_it.never_analyzed SELECT generate_series(1, 1000)`,
		`VACUUM bloat_it.bloated`, `VACUUM bloat_it.parted`,
		`ANALYZE bloat_it.fresh`, `ANALYZE bloat_it.bloated`, `ANALYZE bloat_it.parted`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	defer db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS bloat_it CASCADE`)

	bloat, err := collectPostgresBloat(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	size := func(table string) (data, index float64) {
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(SUM(pg_relation_size(c.oid)), 0), COALESCE(SUM(pg_indexes_size(c.oid)), 0)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'bloat_it' AND c.relkind = 'r' AND (c.relname = $1 OR c.relname LIKE $1 || '\_%')`, table).Scan(&data, &index); err != nil {
			t.Fatal(err)
		}
		return data, index
	}
	ratio := func(table string) (float64, float64) {
		estimate, ok := bloat["bloat_it."+table]
		if !ok {
			t.Fatalf("no estimate for %s", table)
		}
		data, index := size(table)
		return float64(estimate.tableBytes.Int64) / data, float64(estimate.indexBytes.Int64) / index
	}
	if table, _ := ratio("bloated"); table < 0.5 || table > 0.7 {
		t.Errorf("bloated table estimate = %.2f, want about 0.60", table)
	}
	if table, index := ratio("fresh"); table > 0.1 || index > 0.1 {
		t.Errorf("fresh table estimate = %.2f / %.2f, want below 0.10", table, index)
	}
	if table, _ := ratio("parted"); table < 0.35 || table > 0.65 {
		t.Errorf("partitioned table estimate (summed under the root) = %.2f, want about 0.50", table)
	}
	if _, ok := bloat["bloat_it.parted_a"]; ok {
		t.Error("a partition must be reported under its root, not on its own")
	}
	if _, ok := bloat["bloat_it.never_analyzed"]; ok {
		t.Error("a table without statistics must be left out")
	}
}
