package handler

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// Only ADD/DROP COLUMN rebuilds statistics while holding the exclusive MDL; index changes go through
// gh-ost / pt-osc and other ALTERs do not need the warm-up.
func TestDDLStatsRebuildTablesOnlyColumnChanges(t *testing.T) {
	statements := []string{
		"ALTER TABLE t_order ADD COLUMN is_directed BOOLEAN NOT NULL DEFAULT FALSE",
		"ALTER TABLE hist.t_fill DROP COLUMN legacy",
		"ALTER TABLE t_order ADD INDEX idx_a (a)",
		"ALTER TABLE t_user MODIFY name VARCHAR(64) NOT NULL",
		"ALTER TABLE t_order ADD COLUMN another INT NOT NULL DEFAULT 0",
	}
	got := ddlStatsRebuildTables(statements, "app")
	want := []ddlPrecheckTable{{Database: "app", Table: "t_order"}, {Database: "hist", Table: "t_fill"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tables = %+v, want %+v", got, want)
	}
}

// fakeAnalyzeClock advances the clock by the next scripted duration whenever ANALYZE runs, so the stop
// rules can be checked without real waits.
type fakeAnalyzeClock struct {
	now       time.Time
	durations []time.Duration
	db        *sql.DB
}

func (c *fakeAnalyzeClock) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if len(c.durations) > 0 {
		c.now = c.now.Add(c.durations[0])
		c.durations = c.durations[1:]
	}
	return c.db.QueryContext(ctx, query, args...)
}

func analyzeOK() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"Table", "Op", "Msg_type", "Msg_text"}).AddRow("app.t_order", "analyze", "status", "OK")
}

func TestWarmUpDDLStatsStopRules(t *testing.T) {
	ms := time.Millisecond
	cases := []struct {
		name       string
		durations  []time.Duration
		wantRounds []int64
		wantStop   string
	}{
		// Each warm-up reads more cached pages; stop once a round is less than 20% faster.
		{"stops when gain drops below 20%", []time.Duration{5000 * ms, 3000 * ms, 2900 * ms}, []int64{5000, 3000, 2900}, ddlStatsWarmupStopNoGain},
		{"stops after five rounds", []time.Duration{5000 * ms, 3000 * ms, 1500 * ms, 800 * ms, 400 * ms}, []int64{5000, 3000, 1500, 800, 400}, ddlStatsWarmupStopMaxRounds},
		{"no new round after the 30s budget", []time.Duration{20000 * ms, 12000 * ms}, []int64{20000, 12000}, ddlStatsWarmupStopBudget},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for range tc.durations {
				mock.ExpectQuery("ANALYZE TABLE `app`.`t_order`").WillReturnRows(analyzeOK())
			}
			clock := &fakeAnalyzeClock{now: time.Unix(0, 0), durations: tc.durations, db: db}
			result := warmUpDDLStats(context.Background(), clock, []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, func() time.Time { return clock.now })
			got := result.Tables[0]
			if !reflect.DeepEqual(got.RoundsMs, tc.wantRounds) || got.StopReason != tc.wantStop || got.EstimatedBlockMs != tc.wantRounds[len(tc.wantRounds)-1] {
				t.Fatalf("result = %+v, want rounds %v stop %s and the last round as the estimate", got, tc.wantRounds, tc.wantStop)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// MySQL reports ANALYZE failures (missing table, lock wait timeout) as a result row, not an error.
func TestWarmUpDDLStatsReportsAnalyzeErrorRow(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("ANALYZE TABLE").WillReturnRows(sqlmock.NewRows([]string{"Table", "Op", "Msg_type", "Msg_text"}).AddRow("app.t_order", "analyze", "Error", "Lock wait timeout exceeded"))
	result := warmUpDDLStats(context.Background(), db, []ddlPrecheckTable{{Database: "app", Table: "t_order"}}, time.Now)
	if got := result.Tables[0]; got.StopReason != ddlStatsWarmupStopError || got.Error == "" || len(got.RoundsMs) != 0 {
		t.Fatalf("result = %+v, want an error stop with the message", got)
	}
}
