package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// 彙總要先更新 pattern 表再更新每小時表，兩句都用同一個 [from, to) 且排除沒有 hash 的列。
func TestSlowQueryRollupUpsertsPatternsThenHourly(t *testing.T) {
	repo, mock := newSlowQueryTestRepo(t)
	from := time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	to := from.Add(4 * time.Hour)
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO slow_query_patterns")).
		WithArgs(from, to).WillReturnResult(sqlmock.NewResult(0, 5))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO slow_query_hourly")).
		WithArgs(from, to).WillReturnResult(sqlmock.NewResult(0, 9))

	patterns, hourly, err := repo.Rollup(context.Background(), from, to)
	if err != nil || patterns != 5 || hourly != 9 {
		t.Fatalf("Rollup = %d, %d, %v", patterns, hourly, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 只有「已修復且最後出現晚於修復時間」的 pattern 轉為復發；沒有符合的就不發 UPDATE。
func TestSlowQueryMarkRegressed(t *testing.T) {
	repo, mock := newSlowQueryTestRepo(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT pattern_hash FROM slow_query_patterns WHERE status = ? AND last_seen > resolved_at")).
		WithArgs("resolved").WillReturnRows(sqlmock.NewRows([]string{"pattern_hash"}).AddRow("aaa").AddRow("bbb"))
	mock.ExpectExec(regexp.QuoteMeta("SET status = ?, status_updated_at = UTC_TIMESTAMP(), status_updated_by = 'auto'")).
		WithArgs("regressed", "resolved", "aaa", "bbb").WillReturnResult(sqlmock.NewResult(0, 2))
	hashes, err := repo.MarkRegressed(context.Background())
	if err != nil || len(hashes) != 2 {
		t.Fatalf("MarkRegressed = %v, %v", hashes, err)
	}

	mock.ExpectQuery(regexp.QuoteMeta("SELECT pattern_hash FROM slow_query_patterns")).
		WillReturnRows(sqlmock.NewRows([]string{"pattern_hash"}))
	if hashes, err := repo.MarkRegressed(context.Background()); err != nil || len(hashes) != 0 {
		t.Fatalf("MarkRegressed (none) = %v, %v", hashes, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 同一個 (job, period_key) 已存在時不能再開一次：這是排程每小時只跑一次的依據。
func TestSlowQueryJobRunStartSkipsExistingPeriod(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewSlowQueryJobRunRepo(sqlx.NewDb(db, "sqlmock"))
	started := time.Date(2026, 11, 26, 9, 10, 0, 0, time.UTC)
	mock.ExpectExec(regexp.QuoteMeta("INSERT IGNORE INTO slow_query_job_runs")).
		WithArgs("rollup", "2026-11-26T09", "running", "scheduler", started).WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT IGNORE INTO slow_query_job_runs")).
		WillReturnResult(sqlmock.NewResult(0, 0))

	if id, ok, err := repo.Start(context.Background(), "rollup", "2026-11-26T09", "scheduler", started); err != nil || !ok || id != 42 {
		t.Fatalf("first Start = %d, %v, %v", id, ok, err)
	}
	if _, ok, err := repo.Start(context.Background(), "rollup", "2026-11-26T09", "scheduler", started); err != nil || ok {
		t.Fatalf("second Start started = %v, %v; want false", ok, err)
	}
}
