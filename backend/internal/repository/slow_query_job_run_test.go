package repository

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// 執行中的紀錄 result_json 還是 NULL：列表必須照常回傳（result 為 null），
// 否則只要有工作在跑，Settings 頁的執行紀錄就整個載入失敗（testnet 2026-11-26 發生過）。
func TestListRecentJobRunsAllowsNullResult(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewSlowQueryJobRunRepo(sqlx.NewDb(db, "mysql"))
	started := time.Date(2026, 11, 26, 12, 20, 58, 0, time.UTC)
	mock.ExpectQuery(regexp.QuoteMeta("FROM slow_query_job_runs")).WithArgs(20).WillReturnRows(
		sqlmock.NewRows([]string{"id", "job", "period_key", "status", "triggered_by", "started_at", "finished_at", "result_json", "error_message"}).
			AddRow(14, "daily_digest", "manual:1", "running", "william", started, nil, nil, nil).
			AddRow(13, "weekly_digest", "2026-W48", "success", "william", started, started, []byte(`{"new":13}`), nil),
	)

	runs, err := repo.ListRecent(context.Background(), nil, 20)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	raw, _ := json.Marshal(runs)
	var got []map[string]any
	_ = json.Unmarshal(raw, &got)
	if len(got) != 2 || got[0]["result"] != nil || got[1]["result"].(map[string]any)["new"] != float64(13) {
		t.Fatalf("runs = %s", raw)
	}
}

// Settings 頁把摘要和彙總分開列，篩選一定要下到 SQL，否則每 10 分鐘的彙總紀錄會把摘要擠出 LIMIT。
func TestListRecentJobRunsFiltersByJob(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewSlowQueryJobRunRepo(sqlx.NewDb(db, "mysql"))
	mock.ExpectQuery(regexp.QuoteMeta("FROM slow_query_job_runs WHERE job IN (?, ?) ORDER BY started_at DESC, id DESC LIMIT ?")).
		WithArgs("daily_digest", "weekly_digest", 10).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if _, err := repo.ListRecent(context.Background(), []string{"daily_digest", "weekly_digest"}, 10); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteJobRunsBefore(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewSlowQueryJobRunRepo(sqlx.NewDb(db, "mysql"))
	before := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM slow_query_job_runs WHERE job = ? AND started_at < ?")).
		WithArgs("rollup", before).WillReturnResult(sqlmock.NewResult(0, 3))
	n, err := repo.DeleteBefore(context.Background(), "rollup", before)
	if err != nil || n != 3 {
		t.Fatalf("DeleteBefore = %d, %v", n, err)
	}
}
