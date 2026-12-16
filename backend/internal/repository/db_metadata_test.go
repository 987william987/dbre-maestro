package repository

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

func TestGetJobRunsLoadsRequestedJobsInOneQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	now := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT job_name, .* FROM db_metadata_job_runs WHERE job_name IN \(\?, \?\)`).
		WithArgs("db_metadata_inventory", "db_metadata_object").
		WillReturnRows(sqlmock.NewRows([]string{"job_name", "last_scheduled_at", "last_started_at", "last_finished_at", "last_success_at", "status", "error_message", "updated_at"}).
			AddRow("db_metadata_object", now, now, now, now, "success", nil, now))

	runs, err := repo.GetJobRuns(context.Background(), []string{"db_metadata_inventory", "db_metadata_object"})
	if err != nil {
		t.Fatalf("GetJobRuns() error = %v", err)
	}
	if runs["db_metadata_inventory"] != nil || runs["db_metadata_object"] == nil || runs["db_metadata_object"].Status != "success" {
		t.Fatalf("runs = %#v, want missing inventory and successful object job", runs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestListObjectSnapshotsWithoutLimitReturnsAllRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	rows := sqlmock.NewRows([]string{
		"id",
		"snapshot_at",
		"db_connection_id",
		"connection_name_snapshot",
		"engine",
		"cluster_name",
		"node_name",
		"database_name",
		"schema_name",
		"table_name",
		"row_count",
		"data_size_bytes",
		"index_size_bytes",
	}).AddRow(
		uint64(1),
		time.Date(2026, 6, 15, 5, 41, 16, 0, time.UTC),
		uint64(5),
		"aws-sg-bot-pg-nonprod",
		"postgres",
		"cluster-a",
		"node-a",
		"capy_indexer",
		"public",
		"watches",
		int64(42),
		int64(16384),
		int64(8192),
	)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT
		id,
		snapshot_at,
		db_connection_id,
		connection_name_snapshot,
		engine,
		cluster_name,
		node_name,
		database_name,
		schema_name,
		table_name,
		row_count,
		data_size_bytes,
		index_size_bytes,
		instant_row_versions,
		fragmentation_bytes,
		index_fragmentation_bytes
	FROM db_object_snapshots ORDER BY snapshot_at DESC, id DESC`)).
		WillReturnRows(rows)

	items, err := repo.ListObjectSnapshots(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("ListObjectSnapshots() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("len(ListObjectSnapshots()) = %d, want 1", len(items))
	}
	if items[0].ConnectionName != "aws-sg-bot-pg-nonprod" {
		t.Fatalf("items[0].ConnectionName = %q, want %q", items[0].ConnectionName, "aws-sg-bot-pg-nonprod")
	}
	if items[0].RowCount != 42 {
		t.Fatalf("items[0].RowCount = %d, want 42", items[0].RowCount)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestListObjectSnapshotsWithLimitKeepsLimitClause(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	rows := sqlmock.NewRows([]string{
		"id",
		"snapshot_at",
		"db_connection_id",
		"connection_name_snapshot",
		"engine",
		"cluster_name",
		"node_name",
		"database_name",
		"schema_name",
		"table_name",
		"row_count",
		"data_size_bytes",
		"index_size_bytes",
	})

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT
		id,
		snapshot_at,
		db_connection_id,
		connection_name_snapshot,
		engine,
		cluster_name,
		node_name,
		database_name,
		schema_name,
		table_name,
		row_count,
		data_size_bytes,
		index_size_bytes,
		instant_row_versions,
		fragmentation_bytes,
		index_fragmentation_bytes
	FROM db_object_snapshots WHERE db_connection_id = ? ORDER BY snapshot_at DESC, id DESC LIMIT ?`)).
		WithArgs(uint64(3), 100).
		WillReturnRows(rows)

	_, err = repo.ListObjectSnapshots(context.Background(), 3, 100)
	if err != nil {
		t.Fatalf("ListObjectSnapshots() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestDeleteObjectSnapshotsExceptConnectionIDsWithoutIDsDeletesAll(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_object_snapshots`)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_database_snapshots`)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	// Partition snapshots belong to the same object scan scope and must be cleared with it.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_partition_snapshots`)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := repo.DeleteObjectSnapshotsExceptConnectionIDs(context.Background(), nil); err != nil {
		t.Fatalf("DeleteObjectSnapshotsExceptConnectionIDs() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestDeleteObjectSnapshotsForConnection(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_object_snapshots WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 12))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_database_snapshots WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_partition_snapshots WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 2))

	if err := repo.DeleteObjectSnapshotsForConnection(context.Background(), 7); err != nil {
		t.Fatalf("DeleteObjectSnapshotsForConnection() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestDeleteAccountSnapshotsExceptConnectionIDsWithoutIDsRemovesDisabledScope(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectBegin()
	for _, table := range []string{"db_account_grant_snapshots", "db_account_snapshots", "db_account_snapshot_statuses"} {
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM ` + table)).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()

	if err := repo.DeleteAccountSnapshotsExceptConnectionIDs(context.Background(), nil); err != nil {
		t.Fatalf("DeleteAccountSnapshotsExceptConnectionIDs() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// 物件掃描在同一個交易裡重寫快照：逐列 INSERT 時 5,000 張表要來回 5,000 次，
// 交易開著 4～6 秒，每小時都觸發 prod 長事務告警（2026-11-27）。
// 改成每批 1,000 列（14 欄 × 1,000 = 14,000 個 placeholder，低於 MySQL 上限 65,535）。
func TestReplaceObjectAndDatabaseSnapshotsBatchesInserts(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewDBMetadataRepo(sqlx.NewDb(db, "sqlmock"))

	objects := make([]model.DBObjectSnapshot, 2500)
	for i := range objects {
		objects[i] = model.DBObjectSnapshot{DatabaseName: "db", TableName: fmt.Sprintf("t%d", i)}
	}
	databases := []model.DBDatabaseSnapshot{{DatabaseName: "db"}, {DatabaseName: "db2"}}
	rowsIn := func(n int) string {
		row := `\(\?(, \?){15}\)`
		return `INSERT INTO db_object_snapshots .* VALUES ` + row + strings.Repeat(`, `+row, n-1) + `$`
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM db_object_snapshots WHERE db_connection_id = ?")).WithArgs(7).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM db_database_snapshots WHERE db_connection_id = ?")).WithArgs(7).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(rowsIn(1000)).WillReturnResult(sqlmock.NewResult(0, 1000))
	mock.ExpectExec(rowsIn(1000)).WillReturnResult(sqlmock.NewResult(0, 1000))
	mock.ExpectExec(rowsIn(500)).WillReturnResult(sqlmock.NewResult(0, 500))
	mock.ExpectExec(`INSERT INTO db_database_snapshots .* VALUES \(\?(, \?){8}\), \(\?(, \?){8}\)$`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	if err := repo.ReplaceObjectAndDatabaseSnapshotsForConnection(context.Background(), time.Now(), 7, objects, databases); err != nil {
		t.Fatalf("replace snapshots: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
