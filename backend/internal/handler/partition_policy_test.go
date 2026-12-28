package handler

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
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
	// archive is what ArchiveState reports per partition; failOn makes the statement containing it fail.
	archive map[string]partitionArchiveState
	failOn  string
	instant bool
	// executeErrOn fails the statement containing the key with that error.
	executeErrOn map[string]error
}

func (f *fakePartitionPolicyTarget) Read(context.Context, string, string) (*model.DBPartitionSnapshot, error) {
	return f.snapshot, f.readErr
}

func (f *fakePartitionPolicyTarget) Execute(_ context.Context, statement string, lockWaitSeconds int) error {
	f.executed, f.lockWait = append(f.executed, statement), lockWaitSeconds
	if f.failOn != "" && strings.Contains(statement, f.failOn) {
		return &mysql.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded; try restarting transaction"}
	}
	for fragment, err := range f.executeErrOn {
		if strings.Contains(statement, fragment) {
			return err
		}
	}
	return f.executeErr
}

func (f *fakePartitionPolicyTarget) ArchiveState(_ context.Context, _, _, archiveDatabase string, _ []partitionRetentionItem) (partitionArchiveSurvey, error) {
	return partitionArchiveSurvey{DatabaseExists: archiveDatabase != "missing", States: f.archive, InstantColumns: f.instant}, nil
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
	expectRunOf(mock, model.PartitionPolicyActionCreate, model.PartitionPolicyTriggerSchedule, nil, outcome, reason, message, statement)
}

func expectRunOf(mock sqlmock.Sqlmock, action, trigger string, actor any, outcome string, reason, message, statement any) {
	mock.ExpectExec("INSERT INTO partition_policy_runs").
		WithArgs(uint64(7), action, trigger, actor, outcome, reason, message, statement, sqlmock.AnyArg(), sqlmock.AnyArg()).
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

	run, _ := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)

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

	if run, _ := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeNoAction || len(target.executed) != 0 {
		t.Fatalf("run=%+v executed=%v", run, target.executed)
	}
}

// Rows in MAXVALUE: splitting would move data. The run must stop and say so, never execute.
func TestPartitionPolicyRunStopsWhenMaxValueHoldsRows(t *testing.T) {
	target := &fakePartitionPolicyTarget{snapshot: monthlyTable(part("pmax", "MAXVALUE", 1))}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeBlocked, partitionPolicyBlockMaxValueHasRows, nil, nil)

	if run, _ := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeBlocked || len(target.executed) != 0 {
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

	run, _ := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)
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

	run, _ := h.runPolicy(context.Background(), testPolicy, model.PartitionPolicyTriggerSchedule, nil)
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

	if run, _ := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil); run.Outcome != model.PartitionPolicyOutcomeBlocked || opened {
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
		WithArgs(uint64(8), model.PartitionPolicyActionCreate, model.PartitionPolicyTriggerSchedule, nil, model.PartitionPolicyOutcomeExecuted, "add", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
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

// ---- retention

func retentionPolicy(value int, unit string, auto bool) model.PartitionPolicy {
	policy := testPolicy
	policy.KeyKind, policy.RetentionMode, policy.RetentionValue, policy.RetentionUnit, policy.RetentionAuto = "time", model.PartitionRetentionDrop, value, unit, auto
	return policy
}

// monthsTable has one partition per month from 2026-07 to 2027-01 (policyNow is 2026-12-20), so p202607 to
// p202611 are wholly in the past, p202612 is being written to and p202701 is ahead.
func monthsTable(withMaxValue bool) *model.DBPartitionSnapshot {
	keyType := "date"
	snapshot := &model.DBPartitionSnapshot{DatabaseName: "app", TableName: "events", PartitionMethod: "RANGE COLUMNS", PartitionExpression: "`d`", KeyColumnType: &keyType}
	for index, month := range []string{"07", "08", "09", "10", "11", "12"} {
		next := fmt.Sprintf("'2026-%02d-01'", index+8)
		if month == "12" {
			next = "'2027-01-01'"
		}
		snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "p2026" + month, Ordinal: index + 1, Description: next, Rows: int64(1000 * (index + 1))})
	}
	snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "p202701", Ordinal: 7, Description: "'2027-02-01'"})
	if withMaxValue {
		snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "pmax", Ordinal: 8, Description: "MAXVALUE"})
	}
	return snapshot
}

// What gets dropped is the whole point of retention, and a mistake here loses data. Only partitions that
// lie wholly in the past and beyond what the policy keeps may be named; the partition being written to,
// the ones ahead of it and MAXVALUE never.
func TestPartitionRetentionNamesOnlyPartitionsPastTheRetention(t *testing.T) {
	options := partitionAssessOptions{}
	names := func(snapshot *model.DBPartitionSnapshot, policy model.PartitionPolicy) string {
		decision := decidePartitionRetention(snapshot, policy, policyNow, options)
		return decision.Action + ":" + strings.Join(decision.names(), ",")
	}
	// 90 days before 2026-12-20 is 2026-09-21: July and August ended before that, September (ends 10-01) did not.
	if got := names(monthsTable(true), retentionPolicy(90, model.PartitionRetentionUnitDays, false)); got != "drop:p202607,p202608" {
		t.Fatalf("keep 90 days: %s", got)
	}
	// Five months are closed; keeping the latest two leaves three to drop.
	if got := names(monthsTable(false), retentionPolicy(2, model.PartitionRetentionUnitPartitions, false)); got != "drop:p202607,p202608,p202609" {
		t.Fatalf("keep 2 closed partitions: %s", got)
	}
	// Keeping zero days still leaves December (being written to), January and MAXVALUE.
	if got := names(monthsTable(true), retentionPolicy(1, model.PartitionRetentionUnitDays, false)); got != "drop:p202607,p202608,p202609,p202610,p202611" {
		t.Fatalf("keep 1 day: %s", got)
	}
	if got := names(monthsTable(true), retentionPolicy(365, model.PartitionRetentionUnitDays, false)); got != "none:" {
		t.Fatalf("nothing is that old: %s", got)
	}
	decision := decidePartitionRetention(monthsTable(false), retentionPolicy(90, model.PartitionRetentionUnitDays, false), policyNow, options)
	if decision.SQL != "ALTER TABLE `app`.`events` DROP PARTITION `p202607`, `p202608`" || decision.Partitions[1].Rows != 2000 || decision.Closed != 5 || decision.Kept != 3 {
		t.Fatalf("decision = %+v", decision)
	}
	// A table whose every partition is in the past (creation stopped): the newest one still stays.
	stale := monthsTable(false)
	stale.Partitions = stale.Partitions[:3]
	if got := names(stale, retentionPolicy(1, model.PartitionRetentionUnitDays, false)); got != "drop:p202607,p202608" {
		t.Fatalf("all partitions in the past: %s", got)
	}
	// Retention off, and tables the platform does not understand.
	if got := names(monthsTable(true), testPolicy); got != "off:" {
		t.Fatalf("retention off: %s", got)
	}
	if got := names(nil, retentionPolicy(90, model.PartitionRetentionUnitDays, false)); got != "blocked:" {
		t.Fatalf("missing table: %s", got)
	}
}

// An id says nothing about age: closed partitions are those whose ids are all handed out, and "days" is refused.
func TestPartitionRetentionOnAnAutoIncrementTableCountsPartitions(t *testing.T) {
	keyType, next := "bigint", uint64(3400)
	snapshot := &model.DBPartitionSnapshot{DatabaseName: "app", TableName: "events", PartitionMethod: "RANGE", PartitionExpression: "`id`", KeyColumnType: &keyType, KeyColumnAutoIncrement: true, AutoIncrementValue: &next,
		Partitions: []model.DBPartitionInfo{{Name: "p1000", Description: "1000"}, {Name: "p2000", Description: "2000"}, {Name: "p3000", Description: "3000"}, {Name: "p4000", Description: "4000"}}}
	decision := decidePartitionRetention(snapshot, retentionPolicy(1, model.PartitionRetentionUnitPartitions, false), policyNow, partitionAssessOptions{})
	if decision.Action != partitionRetentionActionDrop || strings.Join(decision.names(), ",") != "p1000,p2000" {
		t.Fatalf("keep 1 closed partition with next id 3400: %+v", decision)
	}
	decision = decidePartitionRetention(snapshot, retentionPolicy(30, model.PartitionRetentionUnitDays, false), policyNow, partitionAssessOptions{})
	if decision.Action != partitionRetentionActionBlocked || decision.ReasonCode != partitionRetentionBlockDaysNeedTime {
		t.Fatalf("days on an id table: %+v", decision)
	}
}

// By default the platform only reports what is past the retention; dropping data waits for a DBA. Only a
// policy that says so itself drops on the daily check.
func TestPartitionPolicyDailyCheckDropsOnlyWhenThePolicyAllowsIt(t *testing.T) {
	drop := "ALTER TABLE `app`.`events` DROP PARTITION `p202607`, `p202608`"

	target := &fakePartitionPolicyTarget{snapshot: monthsTable(true)}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeNoAction, nil, nil, nil)
	expectRunOf(mock, model.PartitionPolicyActionDrop, model.PartitionPolicyTriggerSchedule, nil, model.PartitionPolicyOutcomeAwaiting, nil, "p202607, p202608", drop)
	_, dropRun := h.runPolicy(context.Background(), retentionPolicy(90, model.PartitionRetentionUnitDays, false), model.PartitionPolicyTriggerSchedule, nil)
	if dropRun == nil || dropRun.Outcome != model.PartitionPolicyOutcomeAwaiting || len(target.executed) != 0 {
		t.Fatalf("without retention_auto nothing may run: run=%+v executed=%v", dropRun, target.executed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	target = &fakePartitionPolicyTarget{snapshot: monthsTable(true)}
	h, mock = partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeNoAction, nil, nil, nil)
	expectRunOf(mock, model.PartitionPolicyActionDrop, model.PartitionPolicyTriggerSchedule, nil, model.PartitionPolicyOutcomeExecuted, "drop", "p202607, p202608", drop)
	if _, dropRun := h.runPolicy(context.Background(), retentionPolicy(90, model.PartitionRetentionUnitDays, true), model.PartitionPolicyTriggerSchedule, nil); dropRun == nil || dropRun.Outcome != model.PartitionPolicyOutcomeExecuted || len(target.executed) != 1 || target.executed[0] != drop {
		t.Fatalf("with retention_auto the drop runs: run=%+v executed=%v", dropRun, target.executed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The DBA confirms a list of partitions. If the table would now lose anything else, nothing is dropped.
func TestPartitionPolicyConfirmedDropRunsOnlyTheListTheDBASaw(t *testing.T) {
	policy := retentionPolicy(90, model.PartitionRetentionUnitDays, false)
	target := &fakePartitionPolicyTarget{snapshot: monthsTable(true)}
	h, mock := partitionPolicyRunner(t, target)
	expectRunOf(mock, model.PartitionPolicyActionDrop, model.PartitionPolicyTriggerManual, uint64(1), model.PartitionPolicyOutcomeExecuted, "drop", "p202607, p202608", "ALTER TABLE `app`.`events` DROP PARTITION `p202607`, `p202608`")
	run, err := h.confirmDrop(context.Background(), policy, []string{"p202607", "p202608"}, 1)
	if err != nil || run.Outcome != model.PartitionPolicyOutcomeExecuted || len(target.executed) != 1 {
		t.Fatalf("confirmed drop: run=%+v err=%v executed=%v", run, err, target.executed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	// The DBA saw three partitions, the table would now lose two: refuse and run nothing.
	target = &fakePartitionPolicyTarget{snapshot: monthsTable(true)}
	h, _ = partitionPolicyRunner(t, target)
	if _, err := h.confirmDrop(context.Background(), policy, []string{"p202607", "p202608", "p202609"}, 1); !errors.Is(err, errPartitionPolicyExpiredSetChanged) || len(target.executed) != 0 {
		t.Fatalf("changed list: err=%v executed=%v", err, target.executed)
	}
}

// "Keep 30 days" on monthly partitions drops a month only once its newest row is 30 days old: the DBA is
// told which partition goes next and when, so the rule is not a surprise.
func TestPartitionRetentionSaysWhichPartitionGoesNextAndWhen(t *testing.T) {
	next := func(snapshot *model.DBPartitionSnapshot, policy model.PartitionPolicy) string {
		decision := decidePartitionRetention(snapshot, policy, policyNow, partitionAssessOptions{})
		if decision.Next == nil {
			return "none"
		}
		at := ""
		if decision.Next.At != nil {
			at = decision.Next.At.Format("2006-01-02")
		}
		return decision.Next.Name + "@" + at + decision.Next.AtID
	}
	// policyNow is 2026-12-20. November ended 12-01, so with 30 days it goes on 12-31; nothing is due yet.
	if got := next(monthsTable(true), retentionPolicy(30, model.PartitionRetentionUnitDays, false)); got != "p202611@2026-12-31" {
		t.Fatalf("keep 30 days: %s", got)
	}
	// December is being written to: it ends 2027-01-01 and goes 30 days later.
	table := monthsTable(true)
	table.Partitions = table.Partitions[5:]
	if got := next(table, retentionPolicy(30, model.PartitionRetentionUnitDays, false)); got != "p202612@2027-01-31" {
		t.Fatalf("the partition being written to: %s", got)
	}
	// Keeping the latest 2 closed partitions: October goes when a second newer month has closed (December, on 01-01).
	if got := next(monthsTable(true), retentionPolicy(2, model.PartitionRetentionUnitPartitions, false)); got != "p202610@2027-01-01" {
		t.Fatalf("keep 2 partitions: %s", got)
	}
	// The table's newest partition is never dropped, so it is never "next".
	table = monthsTable(false)
	table.Partitions = table.Partitions[6:]
	if got := next(table, retentionPolicy(30, model.PartitionRetentionUnitDays, false)); got != "none" {
		t.Fatalf("only the newest partition left: %s", got)
	}
	// By id: p3000 goes once one newer partition is full, when the next id reaches 4000.
	keyType, nextID := "bigint", uint64(3400)
	byID := &model.DBPartitionSnapshot{PartitionMethod: "RANGE", PartitionExpression: "`id`", KeyColumnType: &keyType, KeyColumnAutoIncrement: true, AutoIncrementValue: &nextID,
		Partitions: []model.DBPartitionInfo{{Name: "p1000", Description: "1000"}, {Name: "p2000", Description: "2000"}, {Name: "p3000", Description: "3000"}, {Name: "p4000", Description: "4000"}, {Name: "p5000", Description: "5000"}}}
	if got := next(byID, retentionPolicy(1, model.PartitionRetentionUnitPartitions, false)); got != "p3000@4000" {
		t.Fatalf("by id: %s", got)
	}
}

// ---- exchange

func exchangePolicy(archiveDatabase string, auto bool) model.PartitionPolicy {
	policy := retentionPolicy(90, model.PartitionRetentionUnitDays, auto)
	policy.RetentionMode, policy.ArchiveDatabase = model.PartitionRetentionExchange, archiveDatabase
	return policy
}

func exchangeDecision(policy model.PartitionPolicy, databaseExists bool, states map[string]partitionArchiveState) partitionRetentionDecision {
	return planPartitionExchange(decidePartitionRetention(monthsTable(true), policy, policyNow, partitionAssessOptions{}), policy, partitionArchiveSurvey{DatabaseExists: databaseExists, States: states})
}

// Exchanging a partition out keeps its rows in a table of its own. The order matters: the archive table is
// created first, the rows move with EXCHANGE, and only then is the (now empty) partition removed.
func TestPartitionExchangeMovesEachPartitionIntoItsOwnTableBeforeRemovingIt(t *testing.T) {
	decision := exchangeDecision(exchangePolicy("", false), true, nil)
	want := strings.Join([]string{
		"CREATE TABLE `app`.`events_p202607` LIKE `app`.`events`",
		"ALTER TABLE `app`.`events_p202607` REMOVE PARTITIONING",
		"ALTER TABLE `app`.`events` EXCHANGE PARTITION `p202607` WITH TABLE `app`.`events_p202607`",
		"ALTER TABLE `app`.`events` DROP PARTITION `p202607`",
		"CREATE TABLE `app`.`events_p202608` LIKE `app`.`events`",
		"ALTER TABLE `app`.`events_p202608` REMOVE PARTITIONING",
		"ALTER TABLE `app`.`events` EXCHANGE PARTITION `p202608` WITH TABLE `app`.`events_p202608`",
		"ALTER TABLE `app`.`events` DROP PARTITION `p202608`",
	}, ";\n")
	if decision.Action != partitionRetentionActionDrop || decision.SQL != want || decision.Partitions[0].ArchiveTable != "events_p202607" {
		t.Fatalf("decision = %+v", decision)
	}
	// A database chosen for the archive tables.
	if decision := exchangeDecision(exchangePolicy("archive", false), true, nil); !strings.Contains(decision.SQL, "CREATE TABLE `archive`.`events_p202607` LIKE `app`.`events`") || decision.ArchiveDatabase != "archive" {
		t.Fatalf("archive database: %+v", decision)
	}
	// The platform does not create databases.
	if decision := exchangeDecision(exchangePolicy("missing", false), false, nil); decision.Action != partitionRetentionActionBlocked || decision.ReasonCode != partitionRetentionBlockArchiveDatabaseMissing || decision.SQL != "" {
		t.Fatalf("missing archive database: %+v", decision)
	}
}

// A table that already has the archive table's name is someone's data. While the partition still has rows
// the platform must stop and name the table. With the partition empty an earlier exchange got that far, and
// all that is left is removing the empty partition: it must not create or exchange again.
func TestPartitionExchangeNeverReusesATableThatIsAlreadyThere(t *testing.T) {
	decision := exchangeDecision(exchangePolicy("", false), true, map[string]partitionArchiveState{"p202607": {TableExists: true}})
	if decision.Action != partitionRetentionActionBlocked || decision.ReasonCode != partitionRetentionBlockArchiveTableExists || decision.Detail != "app.events_p202607" || decision.SQL != "" || decision.steps != nil {
		t.Fatalf("name taken, partition has rows: %+v", decision)
	}
	decision = exchangeDecision(exchangePolicy("", false), true, map[string]partitionArchiveState{"p202607": {TableExists: true, PartitionEmpty: true}})
	if decision.Action != partitionRetentionActionDrop || !decision.Partitions[0].Resumes || !strings.HasPrefix(decision.SQL, "ALTER TABLE `app`.`events` DROP PARTITION `p202607`;\nCREATE TABLE `app`.`events_p202608`") {
		t.Fatalf("interrupted exchange: %+v", decision)
	}
	long := exchangePolicy("", false)
	long.TableName = strings.Repeat("t", 60)
	if decision := decidePartitionRetention(monthsTable(true), long, policyNow, partitionAssessOptions{}); decision.Action != partitionRetentionActionBlocked || decision.ReasonCode != partitionRetentionBlockArchiveNameTooLong {
		t.Fatalf("archive name over 64 characters: %+v", decision)
	}
}

// A failure half way must leave nothing that loses data or blocks the next try. Before the exchange the
// archive table is empty and is removed again. After the exchange it holds the partition's rows and must
// stay, whatever fails next.
func TestPartitionExchangeFailureCleansUpOnlyAnEmptyArchiveTable(t *testing.T) {
	run := func(failOn string) (model.PartitionPolicyRun, []string) {
		target := &fakePartitionPolicyTarget{snapshot: monthsTable(true), failOn: failOn}
		h, mock := partitionPolicyRunner(t, target)
		mock.ExpectExec("INSERT INTO partition_policy_runs").WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec("INSERT INTO partition_policy_runs").WillReturnResult(sqlmock.NewResult(2, 1))
		_, dropRun := h.runPolicy(context.Background(), exchangePolicy("", true), model.PartitionPolicyTriggerSchedule, nil)
		return *dropRun, target.executed
	}
	// The second partition cannot be exchanged (table busy): its empty archive table goes, the first partition is done.
	failed, executed := run("EXCHANGE PARTITION `p202608`")
	if failed.Outcome != model.PartitionPolicyOutcomeFailed || *failed.ReasonCode != "lock_wait_timeout" || executed[len(executed)-1] != "DROP TABLE IF EXISTS `app`.`events_p202608`" ||
		!strings.Contains(*failed.Message, "p202608") || !strings.Contains(*failed.Message, "finished before the failure: p202607") {
		t.Fatalf("failure at the exchange: run=%+v message=%s executed=%v", failed, *failed.Message, executed)
	}
	// The exchange happened, removing the empty partition did not: the archive table now holds the rows.
	failed, executed = run("DROP PARTITION `p202607`")
	for _, statement := range executed {
		if strings.HasPrefix(statement, "DROP TABLE") {
			t.Fatalf("an archive table holding rows was dropped: %v", executed)
		}
	}
	if failed.Outcome != model.PartitionPolicyOutcomeFailed || len(executed) != 4 {
		t.Fatalf("failure after the exchange: run=%+v executed=%v", failed, executed)
	}
	// All goes well: eight statements, and the run says it was an exchange.
	done, executed := run("")
	if done.Outcome != model.PartitionPolicyOutcomeExecuted || *done.ReasonCode != model.PartitionRetentionExchange || *done.Message != "p202607, p202608" || len(executed) != 8 {
		t.Fatalf("exchange: run=%+v executed=%v", done, executed)
	}
}

// MySQL 8.0 refuses EXCHANGE PARTITION on a table that has had an INSTANT column change until the table is
// rebuilt. The platform says so before trying, and if it could not see it beforehand (no PROCESS privilege)
// it names the refusal for what it is instead of a bare error number.
func TestPartitionExchangeStopsOnATableWithInstantColumnChanges(t *testing.T) {
	policy := exchangePolicy("", true)
	base := decidePartitionRetention(monthsTable(true), policy, policyNow, partitionAssessOptions{})
	decision := planPartitionExchange(base, policy, partitionArchiveSurvey{DatabaseExists: true, InstantColumns: true})
	if decision.Action != partitionRetentionActionBlocked || decision.ReasonCode != partitionRetentionBlockInstantColumns || decision.SQL != "" {
		t.Fatalf("known beforehand: %+v", decision)
	}
	// Both partitions were already exchanged by an earlier run: only empty partitions are removed, which works.
	emptied := map[string]partitionArchiveState{"p202607": {TableExists: true, PartitionEmpty: true}, "p202608": {TableExists: true, PartitionEmpty: true}}
	if decision := planPartitionExchange(base, policy, partitionArchiveSurvey{DatabaseExists: true, States: emptied, InstantColumns: true}); decision.Action != partitionRetentionActionDrop {
		t.Fatalf("nothing left to exchange: %+v", decision)
	}

	target := &fakePartitionPolicyTarget{snapshot: monthsTable(true), instant: true}
	h, mock := partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeNoAction, nil, nil, nil)
	expectRunOf(mock, model.PartitionPolicyActionDrop, model.PartitionPolicyTriggerSchedule, nil, model.PartitionPolicyOutcomeBlocked, partitionRetentionBlockInstantColumns, nil, nil)
	if _, dropRun := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil); dropRun.Outcome != model.PartitionPolicyOutcomeBlocked || len(target.executed) != 0 {
		t.Fatalf("daily check: run=%+v executed=%v", dropRun, target.executed)
	}

	// Not visible beforehand: MySQL refuses the exchange. The empty archive table goes and the reason is named.
	target = &fakePartitionPolicyTarget{snapshot: monthsTable(true), executeErrOn: map[string]error{"EXCHANGE PARTITION": &mysql.MySQLError{Number: 1731, Message: "Non matching attribute 'INSTANT COLUMN(s)' between partition and table"}}}
	h, mock = partitionPolicyRunner(t, target)
	expectRun(mock, model.PartitionPolicyOutcomeNoAction, nil, nil, nil)
	mock.ExpectExec("INSERT INTO partition_policy_runs").WillReturnResult(sqlmock.NewResult(2, 1))
	_, dropRun := h.runPolicy(context.Background(), policy, model.PartitionPolicyTriggerSchedule, nil)
	if dropRun.Outcome != model.PartitionPolicyOutcomeFailed || *dropRun.ReasonCode != partitionRetentionBlockInstantColumns || target.executed[len(target.executed)-1] != "DROP TABLE IF EXISTS `app`.`events_p202607`" {
		t.Fatalf("refused by MySQL: run=%+v reason=%s executed=%v", dropRun, *dropRun.ReasonCode, target.executed)
	}
}
