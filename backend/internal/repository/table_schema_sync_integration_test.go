//go:build integration

package repository

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jmoiron/sqlx"
)

// Requires TABLE_SCHEMA_SYNC_IT_DSN pointing at a MySQL 8 database with all
// migrations applied, e.g. user:pw@tcp(127.0.0.1:3306)/maestro?parseTime=true&foreign_key_checks=0
func tableSchemaSyncITRepo(t *testing.T) *TableSchemaSyncRepo {
	t.Helper()
	dsn := os.Getenv("TABLE_SCHEMA_SYNC_IT_DSN")
	if dsn == "" {
		t.Skip("TABLE_SCHEMA_SYNC_IT_DSN is not set")
	}
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, table := range []string{"table_schema_sync_job_items", "table_schema_sync_jobs"} {
		if _, err := db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	return NewTableSchemaSyncRepo(db)
}

func syncITInput() TableSchemaSyncCreateInput {
	return TableSchemaSyncCreateInput{RequestedBy: 7, SourceConnectionID: 1, SourceDatabase: "app", TargetConnectionID: 2, TargetDatabase: "target",
		Transformation: map[string]any{}, Items: []TableSchemaSyncItemInput{{TableName: "orders", SourceDDLSHA256: "x"}, {TableName: "users", DependencyOrder: 1, SourceDDLSHA256: "y"}}}
}

// Cancelling a queued job must release its target: the active target is
// unique, so a key left behind blocks every later sync to that database. Its
// tables never ran, so they must read as not started rather than pending.
func TestTableSchemaSyncITCancelQueuedReleasesTarget(t *testing.T) {
	repo := tableSchemaSyncITRepo(t)
	ctx := context.Background()
	job, err := repo.Create(ctx, syncITInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, syncITInput()); !errors.Is(err, ErrTableSchemaSyncTargetActive) {
		t.Fatalf("second job on an active target: err=%v", err)
	}
	if changed, err := repo.RequestCancel(ctx, job.ID, 9); err != nil || !changed {
		t.Fatalf("cancel changed=%v err=%v", changed, err)
	}
	got, err := repo.GetByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "cancelled" || got.ActiveTargetKey != nil || got.FinishedAt == nil || got.CancelRequestedBy == nil || *got.CancelRequestedBy != 9 {
		t.Fatalf("cancelled job status=%s target=%v finished=%v by=%v", got.Status, got.ActiveTargetKey, got.FinishedAt, got.CancelRequestedBy)
	}
	if got.NotStartedCount != 2 || got.CreatedCount != 0 {
		t.Fatalf("counts not_started=%d created=%d, want 2 and 0", got.NotStartedCount, got.CreatedCount)
	}
	items, err := repo.ListItems(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Status != "not_started" || item.FinishedAt == nil {
			t.Fatalf("item %s status=%s finished=%v", item.TableName, item.Status, item.FinishedAt)
		}
	}
	if changed, err := repo.RequestCancel(ctx, job.ID, 9); err != nil || changed {
		t.Fatalf("cancelling a finished job again changed=%v err=%v", changed, err)
	}
	if _, err := repo.Create(ctx, syncITInput()); err != nil {
		t.Fatalf("target still locked after cancelling the queued job: %v", err)
	}
}

// A running job only asks to stop: it keeps the target until the worker
// finishes the current table and marks it cancelled.
func TestTableSchemaSyncITCancelRunningKeepsTarget(t *testing.T) {
	repo := tableSchemaSyncITRepo(t)
	ctx := context.Background()
	job, err := repo.Create(ctx, syncITInput())
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := repo.Claim(ctx, job.ID); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	if changed, err := repo.RequestCancel(ctx, job.ID, 9); err != nil || !changed {
		t.Fatalf("cancel changed=%v err=%v", changed, err)
	}
	got, err := repo.GetByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "cancel_requested" || got.ActiveTargetKey == nil || got.FinishedAt != nil || got.CancelRequestedBy == nil || *got.CancelRequestedBy != 9 {
		t.Fatalf("running job status=%s target=%v finished=%v by=%v", got.Status, got.ActiveTargetKey, got.FinishedAt, got.CancelRequestedBy)
	}
	if _, err := repo.Create(ctx, syncITInput()); !errors.Is(err, ErrTableSchemaSyncTargetActive) {
		t.Fatalf("target released while the job is still running: err=%v", err)
	}
	if changed, err := repo.MarkCancelled(ctx, job.ID); err != nil || !changed {
		t.Fatalf("mark cancelled=%v err=%v", changed, err)
	}
	if _, err := repo.Create(ctx, syncITInput()); err != nil {
		t.Fatalf("target still locked after the worker cancelled: %v", err)
	}
}
