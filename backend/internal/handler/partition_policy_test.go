package handler

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
)

type fakePartitionPolicyTarget struct {
	snapshot   *model.DBPartitionSnapshot
	readErr    error
	executeErr error
	executed   []string
	lockWait   int
	closed     bool
}

func (f *fakePartitionPolicyTarget) Read(context.Context, string, string) (*model.DBPartitionSnapshot, error) {
	return f.snapshot, f.readErr
}

func (f *fakePartitionPolicyTarget) Execute(_ context.Context, statement string, lockWaitSeconds int) error {
	f.executed, f.lockWait = append(f.executed, statement), lockWaitSeconds
	return f.executeErr
}

func (f *fakePartitionPolicyTarget) Close() { f.closed = true }

// partitionPolicyRunner returns a handler whose target is the fake, and the recorded run arguments.
func partitionPolicyRunner(t *testing.T, target *fakePartitionPolicyTarget) (*PartitionPolicyHandler, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := NewPartitionPolicyHandler(repository.NewPartitionPolicyRepo(sqlx.NewDb(db, "sqlmock")), nil, nil, nil, nil)
	h.now = func() time.Time { return policyNow }
	h.open = func(context.Context, uint64) (partitionPolicyTarget, error) {
		if target == nil {
			return nil, errors.New("dial tcp 10.0.0.1:3306: connect: connection refused")
		}
		return target, nil
	}
	return h, mock
}

func expectRun(mock sqlmock.Sqlmock, outcome string, reason, message, statement any) {
	mock.ExpectExec("INSERT INTO partition_policy_runs").
		WithArgs(uint64(7), model.PartitionPolicyTriggerSchedule, nil, outcome, reason, message, statement, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

var testPolicy = model.PartitionPolicy{ID: 7, DBConnectionID: 3, ConnectionName: "orders-prod", DatabaseName: "app", TableName: "events", Enabled: true, LeadValue: 30, CreateCount: 2}

// The platform runs the ALTER itself, so a run must leave exactly what it did: the statement and the
// partitions it created. It also has to use the short lock wait, or a busy table would stall behind it.
func TestPartitionPolicyRunExecutesTheStatementAndRecordsIt(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable()}
	h, mock := partitionPolicyRunner(t, target)
	statement := "ALTER TABLE `app`.`events` ADD PARTITION (\n  PARTITION `p202701` VALUES LESS THAN ('2027-02-01'),\n  PARTITION `p202702` VALUES LESS THAN ('2027-03-01')\n)"
	expectRun(mock, model.PartitionPolicyOutcomeExecuted, "add", "p202701, p202702", statement)

	run := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)

	if run.Outcome != model.PartitionPolicyOutcomeExecuted || len(target.executed) != 1 || target.executed[0] != statement {
		t.Fatalf("run=%+v executed=%v", run, target.executed)
	}
	if target.lockWait != model.DefaultDDLNativeLockWaitTimeoutSeconds || !target.closed {
		t.Fatalf("lock wait=%d closed=%v", target.lockWait, target.closed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPartitionPolicyRunLeavesTheTableAloneWhenNothingIsDue(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable()}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeNoAction, nil, nil, nil)
	policy := testPolicy
	policy.LeadValue = 5

	if run := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeNoAction || len(target.executed) != 0 {
		t.Fatalf("run=%+v executed=%v", run, target.executed)
	}
}

// Rows in MAXVALUE: splitting would move data. The run must stop and say so, never execute.
func TestPartitionPolicyRunStopsWhenMaxValueHoldsRows(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable(part("pmax", "MAXVALUE", 1))}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeBlocked, partitionPolicyBlockMaxValueHasRows, nil, nil)

	if run := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeBlocked || len(target.executed) != 0 {
		t.Fatalf("run=%+v executed=%v", run, target.executed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A busy table makes the ALTER give up after the lock wait. Nothing changed; the record must say it was the
// lock, so the DBA knows tomorrow's check will simply try again.
func TestPartitionPolicyRunRecordsALockWaitTimeoutAsSuch(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable(), executeErr: &mysql.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded; try restarting transaction"}}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeFailed, "lock_wait_timeout", "Lock wait timeout exceeded; try restarting transaction", sqlmock.AnyArg())

	run := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)
	if run.Outcome != model.PartitionPolicyOutcomeFailed || run.ReasonCode == nil || *run.ReasonCode != "lock_wait_timeout" || run.SQLText == nil {
		t.Fatalf("run=%+v", run)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPartitionPolicyRunExplainsAnUnreachableDatabase(t *testing.T) {
	h, mock := partitionPolicyRunner(t, nil)
	mock.ExpectExec("INSERT INTO partition_policy_runs").WillReturnResult(sqlmock.NewResult(1, 1))

	run := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)
	if run.Outcome != model.PartitionPolicyOutcomeFailed || run.Message == nil || !strings.Contains(*run.Message, `Cannot reach the database of connection "orders-prod"`) || strings.Contains(*run.Message, "10.0.0.1") {
		t.Fatalf("run=%+v message=%v", run, run.Message)
	}
}

// A policy whose connection was deleted must not try to connect anywhere.
func TestPartitionPolicyRunSkipsAPolicyWhoseConnectionWasDeleted(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable()}
	h, mock := partitionPolicyRunner(t, target)
	opened := false
	h.open = func(context.Context, uint64) (partitionPolicyTarget, error) { opened = true; return target, nil }
	expectRun(mock, model.PartitionPolicyOutcomeBlocked, partitionPolicyBlockConnectionGone, nil, nil)
	deletedAt := policyNow
	policy := testPolicy
	policy.ConnectionDeletedAt = &deletedAt

	if run := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeBlocked || opened {
		t.Fatalf("run=%+v opened=%v", run, opened)
	}
}

// With several app instances every one of them sees the same due policy. Only the instance that claims the
// day may run it; the ALTER must not be attempted twice.
func TestPartitionPolicyDailyCheckRunsOnlyWhatThisInstanceClaimed(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable()}
	h, mock := partitionPolicyRunner(t, target)
	columns := []string{"id", "db_connection_id", "connection_name", "connection_deleted_at", "database_name", "table_name", "enabled", "key_kind", "lead_value", "create_count", "run_hour", "last_checked_on", "created_by", "updated_by", "updated_by_name", "created_at", "updated_at"}
	row := func(id int) []driver.Value {
		return []driver.Value{id, 3, "orders-prod", nil, "app", "events", true, "time", 30, 2, 3, nil, 1, 1, "dba", policyNow, policyNow}
	}
	// policyNow is 08:00 in Asia/Taipei on 2026-12-20.
	mock.ExpectQuery("FROM partition_policies p").WithArgs(8, "2026-12-20").WillReturnRows(sqlmock.NewRows(columns).AddRow(row(7)...).AddRow(row(8)...))
	mock.ExpectExec("UPDATE partition_policies SET last_checked_on").WithArgs("2026-12-20", uint64(7), "2026-12-20").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE partition_policies SET last_checked_on").WithArgs("2026-12-20", uint64(8), "2026-12-20").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO partition_policy_runs").
		WithArgs(uint64(8), model.PartitionPolicyTriggerSchedule, nil, model.PartitionPolicyOutcomeExecuted, "add", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	h.runDue(context.Background())

	if len(target.executed) != 1 {
		t.Fatalf("executed %d statements, want only the claimed policy's", len(target.executed))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Saving a policy must never start a check. The run hour is how the DBA picks a quiet time; a policy saved at
// noon with a 03:00 run hour that ran its ALTER TABLE a minute later would defeat that.
func TestPartitionPolicySavedAfterItsRunHourWaitsForTheNextDay(t *testing.T) {
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, partitionPolicyZone)
	if day := partitionPolicySkipDay(noon, 3); day == nil || *day != "2026-12-28" {
		t.Fatalf("saved at 12:00 with a 03:00 run hour: skip day = %v, want today", day)
	}
	if day := partitionPolicySkipDay(noon, 12); day == nil || *day != "2026-12-28" {
		t.Fatalf("saved in the run hour itself: skip day = %v, want today", day)
	}
	// The run hour is still ahead today: that check is the next one and must stay.
	if day := partitionPolicySkipDay(noon, 23); day != nil {
		t.Fatalf("saved at 12:00 with a 23:00 run hour: skip day = %v, want none", *day)
	}
	// The day is the one in Asia/Taipei, not UTC: 01:00 on the 29th there is still the 28th in UTC.
	if day := partitionPolicySkipDay(time.Date(2026, 12, 28, 17, 0, 0, 0, time.UTC), 0); day == nil || *day != "2026-12-29" {
		t.Fatalf("skip day = %v, want 2026-12-29", day)
	}
}
