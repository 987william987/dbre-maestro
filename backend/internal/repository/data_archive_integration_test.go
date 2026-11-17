//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

// Requires DATA_ARCHIVE_IT_DSN pointing at a MySQL 8 database with all
// migrations applied, e.g. user:pw@tcp(127.0.0.1:3306)/maestro?parseTime=true&foreign_key_checks=0
func dataArchiveITRepo(t *testing.T) *DataArchiveRepo {
	t.Helper()
	dsn := os.Getenv("DATA_ARCHIVE_IT_DSN")
	if dsn == "" {
		t.Skip("DATA_ARCHIVE_IT_DSN is not set")
	}
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, table := range []string{"data_archive_run_events", "data_archive_runs", "data_archive_tasks"} {
		if _, err := db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	return NewDataArchiveRepo(db)
}

func ptr[T any](v T) *T { return &v }

func moveTaskInput(name, destTable string) DataArchiveTaskInput {
	return DataArchiveTaskInput{
		Name: name, Mode: "move_same_instance", SourceConnectionID: 1, SourceDatabase: "app", SourceTable: "orders",
		DestConnectionID: ptr(uint64(1)), DestDatabase: ptr("archive"), DestTable: ptr(destTable),
		WhereClause: "`status`=5", ToolOptions: json.RawMessage(`{"limit":5000}`), ScheduleType: "once", Timezone: "UTC",
		SourceSchemaSHA256: "src", DestSchemaSHA256: ptr("dst"), ActorID: 7,
	}
}

func runInput(task *model.DataArchiveTask) DataArchiveRunInput {
	return DataArchiveRunInput{TaskID: task.ID, TriggerType: "manual", TriggeredBy: ptr(uint64(7)), Snapshot: json.RawMessage(`{}`),
		SourceKey: DataArchiveTableKey(task.SourceConnectionID, task.SourceDatabase, task.SourceTable)}
}

// One destination table belongs to one task, so no other task can write rows
// the --bulk-insert duplicate skipping would then silently drop.
func TestDataArchiveITDestinationOwnership(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	first, err := repo.CreateTask(ctx, moveTaskInput("first", "orders"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateTask(ctx, moveTaskInput("second", "ORDERS")); !errors.Is(err, ErrDataArchiveDestOwned) {
		t.Fatalf("second owner err=%v, want ErrDataArchiveDestOwned", err)
	}
	owned, err := repo.DestOwnedByOtherTask(ctx, 1, "archive", "orders", 0)
	if err != nil || !owned {
		t.Fatalf("owned=%v err=%v", owned, err)
	}
	if owned, _ := repo.DestOwnedByOtherTask(ctx, 1, "archive", "orders", first.ID); owned {
		t.Fatal("task counted as owning against itself")
	}
	// Purge tasks have no destination and never collide.
	purge := moveTaskInput("purge", "")
	purge.Mode, purge.DestConnectionID, purge.DestDatabase, purge.DestTable, purge.DestSchemaSHA256 = "purge", nil, nil, nil, nil
	for i := 0; i < 2; i++ {
		if _, err := repo.CreateTask(ctx, purge); err != nil {
			t.Fatalf("purge task %d: %v", i, err)
		}
	}
	if err := repo.DeleteTask(ctx, first.ID, first.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateTask(ctx, moveTaskInput("second", "orders")); err != nil {
		t.Fatalf("destination not released after delete: %v", err)
	}
	if deleted, _ := repo.GetTask(ctx, first.ID); deleted != nil {
		t.Fatal("deleted task still visible")
	}
}

func TestDataArchiveITTaskOptimisticConcurrency(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	task, err := repo.CreateTask(ctx, moveTaskInput("a", "orders"))
	if err != nil {
		t.Fatal(err)
	}
	updated, err := repo.UpdateTask(ctx, task.ID, task.Version, moveTaskInput("renamed", "orders"))
	if err != nil || updated.Name != "renamed" || updated.Version != task.Version+1 {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	if _, err := repo.UpdateTask(ctx, task.ID, task.Version, moveTaskInput("stale", "orders")); !errors.Is(err, ErrDataArchiveVersionConflict) {
		t.Fatalf("stale update err=%v", err)
	}
	if _, err := repo.SetTaskActive(ctx, task.ID, task.Version, false, nil, 7); !errors.Is(err, ErrDataArchiveVersionConflict) {
		t.Fatalf("stale activate err=%v", err)
	}
	if err := repo.DeleteTask(ctx, task.ID, task.Version); !errors.Is(err, ErrDataArchiveVersionConflict) {
		t.Fatalf("stale delete err=%v", err)
	}
}

// A second trigger for the same source table is rejected, and finishing or
// stopping the run releases the table for the next one.
func TestDataArchiveITRunLifecycle(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	task, err := repo.CreateTask(ctx, moveTaskInput("a", "orders"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := repo.CreateRun(ctx, runInput(task))
	if err != nil || run.Status != model.DataArchiveRunQueued {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	if _, err := repo.CreateRun(ctx, runInput(task)); !errors.Is(err, ErrDataArchiveSourceBusy) {
		t.Fatalf("duplicate run err=%v", err)
	}
	if err := repo.DeleteTask(ctx, task.ID, task.Version); !errors.Is(err, ErrDataArchiveTaskBusy) {
		t.Fatalf("delete with active run err=%v", err)
	}
	if done, err := repo.FinishRun(ctx, run.ID, DataArchiveRunResult{Status: model.DataArchiveRunSucceeded}); done || err != nil {
		t.Fatalf("finished a queued run: done=%v err=%v", done, err)
	}
	if claimed, err := repo.ClaimRun(ctx, run.ID, "uuid-src", nil, "3.7.1"); !claimed || err != nil {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	if claimed, _ := repo.ClaimRun(ctx, run.ID, "uuid-src", nil, "3.7.1"); claimed {
		t.Fatal("run claimed twice")
	}
	if _, err := repo.FinishRun(ctx, run.ID, DataArchiveRunResult{Status: model.DataArchiveRunQueued}); err == nil {
		t.Fatal("non-terminal status accepted as finish")
	}
	rows := uint64(500000)
	if done, err := repo.FinishRun(ctx, run.ID, DataArchiveRunResult{Status: model.DataArchiveRunSucceeded, WhyQuit: ptr("Exiting because there are no more rows."), RowsDeleted: &rows}); !done || err != nil {
		t.Fatalf("finish=%v err=%v", done, err)
	}
	finished, _ := repo.GetRun(ctx, run.ID)
	if finished.Status != model.DataArchiveRunSucceeded || finished.ActiveSourceKey != nil || *finished.RowsDeleted != rows || finished.CompletedAt == nil {
		t.Fatalf("finished=%+v", finished)
	}

	next, err := repo.CreateRun(ctx, runInput(task))
	if err != nil {
		t.Fatalf("source not released: %v", err)
	}
	// Stopping a queued run ends it at once; stopping a running one only asks.
	if stopped, err := repo.RequestStop(ctx, next.ID, 9); !stopped || err != nil {
		t.Fatalf("stop queued=%v err=%v", stopped, err)
	}
	if got, _ := repo.GetRun(ctx, next.ID); got.Status != model.DataArchiveRunStopped || got.ActiveSourceKey != nil {
		t.Fatalf("stopped queued run=%+v", got)
	}
	third, _ := repo.CreateRun(ctx, runInput(task))
	_, _ = repo.ClaimRun(ctx, third.ID, "uuid-src", nil, "3.7.1")
	if stopped, _ := repo.RequestStop(ctx, third.ID, 9); !stopped {
		t.Fatal("stop running failed")
	}
	if got, _ := repo.GetRun(ctx, third.ID); got.Status != model.DataArchiveRunStopRequested || got.ActiveSourceKey == nil {
		t.Fatalf("stop-requested run=%+v", got)
	}
	if done, _ := repo.FinishRun(ctx, third.ID, DataArchiveRunResult{Status: model.DataArchiveRunStopped, ForcedKill: true}); !done {
		t.Fatal("finish stop-requested run failed")
	}

	skipped, err := repo.CreateSkippedRun(ctx, runInput(task), "permission_revoked", "")
	if err != nil || skipped.Status != model.DataArchiveRunSkipped || skipped.ActiveSourceKey != nil {
		t.Fatalf("skipped=%+v err=%v", skipped, err)
	}
	if runs, _ := repo.ListRunsForTask(ctx, task.ID, 20); len(runs) != 4 {
		t.Fatalf("runs=%d, want 4", len(runs))
	}
}

func TestDataArchiveITInterruptActiveRuns(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	var runs []*model.DataArchiveRun
	for i, status := range []string{"queued", "running", "stop_requested"} {
		input := moveTaskInput(fmt.Sprint(i), fmt.Sprintf("orders_%d", i))
		input.SourceTable = fmt.Sprintf("orders_%d", i)
		task, _ := repo.CreateTask(ctx, input)
		run, _ := repo.CreateRun(ctx, runInput(task))
		if status != "queued" {
			_, _ = repo.ClaimRun(ctx, run.ID, "u", nil, "3.7.1")
		}
		if status == "stop_requested" {
			_, _ = repo.RequestStop(ctx, run.ID, 1)
		}
		runs = append(runs, run)
	}
	count, err := repo.InterruptActiveRuns(ctx)
	if err != nil || count != 3 {
		t.Fatalf("interrupted=%d err=%v", count, err)
	}
	for _, run := range runs {
		got, _ := repo.GetRun(ctx, run.ID)
		if got.Status != model.DataArchiveRunInterrupted || got.ActiveSourceKey != nil || got.ErrorCode == nil || *got.ErrorCode != "server_restarted" {
			t.Fatalf("run=%+v", got)
		}
	}
}

// Long runs emit many progress lines; storage stays bounded while phase and
// stop events, which explain what happened, are kept.
func TestDataArchiveITEventPruning(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	task, _ := repo.CreateTask(ctx, moveTaskInput("a", "orders"))
	run, _ := repo.CreateRun(ctx, runInput(task))
	if err := repo.AddEvent(ctx, run.ID, "phase", nil, ptr("started")); err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 1005; i++ {
		if err := repo.AddEvent(ctx, run.ID, "progress", ptr(i*10000), nil); err != nil {
			t.Fatal(err)
		}
	}
	events, err := repo.ListEvents(ctx, run.ID, 0, 2000)
	if err != nil {
		t.Fatal(err)
	}
	progress := 0
	for _, event := range events {
		if event.EventType == "progress" {
			progress++
		}
	}
	if progress != 1000 || events[0].EventType != "phase" || *events[len(events)-1].RowsProcessed != 10050000 {
		t.Fatalf("progress=%d first=%s last=%v", progress, events[0].EventType, events[len(events)-1].RowsProcessed)
	}
}

func TestDataArchiveITScopedList(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	cross := moveTaskInput("cross", "orders")
	cross.Mode, cross.DestConnectionID = "move_cross_instance", ptr(uint64(2))
	if _, err := repo.CreateTask(ctx, cross); err != nil {
		t.Fatal(err)
	}
	purge := moveTaskInput("purge", "")
	purge.Mode, purge.DestConnectionID, purge.DestDatabase, purge.DestTable, purge.DestSchemaSHA256 = "purge", nil, nil, nil, nil
	if _, err := repo.CreateTask(ctx, purge); err != nil {
		t.Fatal(err)
	}
	// Seeing a cross-instance task requires scope on both connections.
	if tasks, total, _ := repo.ListTasksScoped(ctx, []uint64{1}, 50, 0); total != 1 || tasks[0].Name != "purge" {
		t.Fatalf("scope [1]: total=%d tasks=%v", total, tasks)
	}
	if _, total, _ := repo.ListTasksScoped(ctx, []uint64{1, 2}, 50, 0); total != 2 {
		t.Fatalf("scope [1,2]: total=%d", total)
	}
	if _, total, _ := repo.ListTasksScoped(ctx, nil, 50, 0); total != 0 {
		t.Fatalf("empty scope: total=%d", total)
	}
}

// Recording re-checked schema hashes must not look like an edit: the version
// stays, so a user holding the task open can still save it.
func TestDataArchiveITUpdateSchemaHashes(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	task, _ := repo.CreateTask(ctx, moveTaskInput("a", "orders"))
	if err := repo.UpdateSchemaHashes(ctx, task.ID, "src-2", ptr("dst-2")); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.GetTask(ctx, task.ID)
	if got.SourceSchemaSHA256 != "src-2" || *got.DestSchemaSHA256 != "dst-2" || got.Version != task.Version {
		t.Fatalf("task=%+v", got)
	}
}

// Each due time fires once: a second scheduler pass (or a second replica,
// later) reading the same next_run_at loses the claim.
func TestDataArchiveITDueTasksClaimOnce(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	due := time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC)
	input := moveTaskInput("cron", "orders")
	input.ScheduleType, input.CronExpression, input.NextRunAt = "cron", ptr("0 3 * * *"), &due
	task, err := repo.CreateTask(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	notDue := moveTaskInput("later", "orders_later")
	later := due.Add(time.Hour)
	notDue.ScheduleType, notDue.CronExpression, notDue.NextRunAt = "cron", ptr("0 4 * * *"), &later
	if _, err := repo.CreateTask(ctx, notDue); err != nil {
		t.Fatal(err)
	}
	tasks, err := repo.ListDueTasks(ctx, due.Add(time.Minute), 10)
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("due=%v err=%v", tasks, err)
	}
	next := due.Add(24 * time.Hour)
	if claimed, err := repo.ClaimDueTask(ctx, task.ID, *tasks[0].NextRunAt, &next); !claimed || err != nil {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	if claimed, _ := repo.ClaimDueTask(ctx, task.ID, *tasks[0].NextRunAt, &next); claimed {
		t.Fatal("same due time claimed twice")
	}
	got, _ := repo.GetTask(ctx, task.ID)
	if !got.NextRunAt.Equal(next) || got.Version != task.Version {
		t.Fatalf("task=%+v", got)
	}
	if tasks, _ := repo.ListDueTasks(ctx, due.Add(time.Minute), 10); len(tasks) != 0 {
		t.Fatalf("still due after claim: %v", tasks)
	}
	// Deactivated tasks are not due.
	_, _ = repo.SetTaskActive(ctx, task.ID, task.Version, false, nil, 7)
	tasks, _ = repo.ListDueTasks(ctx, next.Add(time.Minute), 10)
	for _, due := range tasks {
		if due.ID == task.ID {
			t.Fatalf("inactive task %d is due", task.ID)
		}
	}
}

// Run numbers are per task: showing the table-wide id made a task's first run read "#5" and revealed how
// many runs exist across all tasks.
func TestDataArchiveITRunNumbersArePerTask(t *testing.T) {
	repo, ctx := dataArchiveITRepo(t), context.Background()
	a, err := repo.CreateTask(ctx, moveTaskInput("a", "orders_a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := repo.CreateTask(ctx, moveTaskInput("b", "orders_b"))
	if err != nil {
		t.Fatal(err)
	}
	a1, _ := repo.CreateSkippedRun(ctx, runInput(a), "source_busy", "")
	b1, _ := repo.CreateSkippedRun(ctx, runInput(b), "source_busy", "")
	a2, _ := repo.CreateSkippedRun(ctx, runInput(a), "source_busy", "")
	if a1.RunNo != 1 || b1.RunNo != 1 || a2.RunNo != 2 {
		t.Fatalf("run numbers a1=%d b1=%d a2=%d, want 1 1 2", a1.RunNo, b1.RunNo, a2.RunNo)
	}
	runs, err := repo.ListRunsForTask(ctx, a.ID, 20)
	if err != nil || len(runs) != 2 || runs[0].RunNo != 2 || runs[1].RunNo != 1 {
		t.Fatalf("task a runs = %+v err=%v, want run_no 2 then 1", runs, err)
	}
}
