package handler

import (
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

func partitionTable(method, expression, keyType string, partitions ...model.DBPartitionInfo) *model.DBPartitionSnapshot {
	snapshot := &model.DBPartitionSnapshot{DatabaseName: "app", TableName: "events", PartitionMethod: method, PartitionExpression: expression, Partitions: partitions, PartitionCount: len(partitions)}
	if keyType != "" {
		snapshot.KeyColumnType = &keyType
	}
	return snapshot
}

func part(name, bound string, rows int64) model.DBPartitionInfo {
	return model.DBPartitionInfo{Name: name, Description: bound, Rows: rows}
}

func monthlyTable(extra ...model.DBPartitionInfo) *model.DBPartitionSnapshot {
	partitions := []model.DBPartitionInfo{part("p202610", "'2026-11-01'", 10), part("p202611", "'2026-12-01'", 10), part("p202612", "'2027-01-01'", 10)}
	return partitionTable("RANGE COLUMNS", "`created_at`", "date", append(partitions, extra...)...)
}

var policyNow = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

func names(decision partitionPolicyDecision) string {
	out := make([]string, 0, len(decision.Partitions))
	for _, partition := range decision.Partitions {
		out = append(out, partition.Name+"<"+partition.Bound)
	}
	return strings.Join(out, " ")
}

// The whole point of a policy: when the last bound is closer than the lead, create the next partitions,
// continuing the table's own interval and naming, so writes never reach the end of the table.
func TestPartitionPolicyCreatesTheNextPartitionsWhenTheLastBoundIsWithinTheLead(t *testing.T) {
	policy := model.PartitionPolicy{LeadValue: 30, CreateCount: 3}
	decision := decidePartitionPolicy(monthlyTable(), policy, policyNow, partitionAssessOptions{})
	if decision.Action != partitionPolicyActionCreate || decision.Statement != partitionPolicyStatementAdd || !decision.NameInferred {
		t.Fatalf("decision = %+v", decision)
	}
	if got, want := names(decision), "p202701<'2027-02-01' p202702<'2027-03-01' p202703<'2027-04-01'"; got != want {
		t.Fatalf("partitions = %s, want %s", got, want)
	}
	want := "ALTER TABLE `app`.`events` ADD PARTITION (\n  PARTITION `p202701` VALUES LESS THAN ('2027-02-01'),\n  PARTITION `p202702` VALUES LESS THAN ('2027-03-01'),\n  PARTITION `p202703` VALUES LESS THAN ('2027-04-01')\n)"
	if decision.SQL != want {
		t.Fatalf("SQL =\n%s\nwant\n%s", decision.SQL, want)
	}
}

func TestPartitionPolicyDoesNothingWhileEnoughPartitionsLieAhead(t *testing.T) {
	decision := decidePartitionPolicy(monthlyTable(), model.PartitionPolicy{LeadValue: 10, CreateCount: 3}, policyNow, partitionAssessOptions{})
	if decision.Action != partitionPolicyActionNone || decision.SQL != "" {
		t.Fatalf("12 days remain and the lead is 10: decision = %+v", decision)
	}
	if decision.RemainingDays == nil || *decision.RemainingDays != 12 {
		t.Fatalf("remaining days = %v, want 12", decision.RemainingDays)
	}
}

// A table that was left alone past its last bound gets enough partitions to cover today, not just the count.
func TestPartitionPolicyCatchesUpWhenTheLastBoundHasAlreadyPassed(t *testing.T) {
	now := time.Date(2027, 3, 10, 0, 0, 0, 0, time.UTC)
	decision := decidePartitionPolicy(monthlyTable(), model.PartitionPolicy{LeadValue: 30, CreateCount: 1}, now, partitionAssessOptions{})
	if got, want := names(decision), "p202701<'2027-02-01' p202702<'2027-03-01' p202703<'2027-04-01'"; got != want {
		t.Fatalf("partitions = %s, want %s", got, want)
	}
}

// With a MAXVALUE partition ADD PARTITION is not possible; the empty catch-all is split instead and kept last.
func TestPartitionPolicySplitsAnEmptyMaxValuePartition(t *testing.T) {
	decision := decidePartitionPolicy(monthlyTable(part("pmax", "MAXVALUE", 0)), model.PartitionPolicy{LeadValue: 30, CreateCount: 2}, policyNow, partitionAssessOptions{})
	if decision.Action != partitionPolicyActionCreate || decision.Statement != partitionPolicyStatementReorganize {
		t.Fatalf("decision = %+v", decision)
	}
	want := "ALTER TABLE `app`.`events` REORGANIZE PARTITION `pmax` INTO (\n  PARTITION `p202701` VALUES LESS THAN ('2027-02-01'),\n  PARTITION `p202702` VALUES LESS THAN ('2027-03-01'),\n  PARTITION `pmax` VALUES LESS THAN (MAXVALUE)\n)"
	if decision.SQL != want {
		t.Fatalf("SQL =\n%s\nwant\n%s", decision.SQL, want)
	}
}

// Each of these is a case where acting automatically could move data or guess wrong, so the platform stops
// and says why instead of running an ALTER TABLE.
func TestPartitionPolicyRefusesToActWhereItWouldBeGuessingOrMovingData(t *testing.T) {
	subpartition := "HASH"
	subpartitioned := monthlyTable()
	subpartitioned.SubpartitionMethod = &subpartition
	for name, test := range map[string]struct {
		snapshot *model.DBPartitionSnapshot
		want     string
	}{
		"rows already in MAXVALUE":       {monthlyTable(part("pmax", "MAXVALUE", 42)), partitionPolicyBlockMaxValueHasRows},
		"table gone or not partitioned":  {nil, partitionPolicyBlockTableMissing},
		"LIST partitioning":              {partitionTable("LIST", "`region`", "int", part("p1", "1,2", 1)), partitionPolicyBlockNotRange},
		"subpartitioned":                 {subpartitioned, partitionPolicyBlockSubpartitioned},
		"only one bound, no interval":    {partitionTable("RANGE COLUMNS", "`created_at`", "date", part("p202612", "'2027-01-01'", 1)), partitionPolicyBlockIntervalUnknown},
		"numeric key that is not an id":  {partitionTable("RANGE", "`amount`", "int", part("p100", "100", 1), part("p200", "200", 1)), partitionPolicyBlockUnsupportedKey},
		"expression the platform cannot": {partitionTable("RANGE", "abs(`x`) + 1", "int", part("p1", "10", 1), part("p2", "20", 1)), partitionPolicyBlockUnsupportedKey},
	} {
		decision := decidePartitionPolicy(test.snapshot, model.PartitionPolicy{LeadValue: 30, CreateCount: 3}, policyNow, partitionAssessOptions{})
		if decision.Action != partitionPolicyActionBlocked || decision.ReasonCode != test.want || decision.SQL != "" {
			t.Errorf("%s: action=%s reason=%s sql=%q, want blocked/%s", name, decision.Action, decision.ReasonCode, decision.SQL, test.want)
		}
	}
}

// An id-partitioned table has no dates: it is due when the ids left before the last bound fall under the
// lead, counted in partitions.
func TestPartitionPolicyOnAutoIncrementKeyActsOnRemainingIDs(t *testing.T) {
	table := func(autoIncrement uint64) *model.DBPartitionSnapshot {
		snapshot := partitionTable("RANGE", "`id`", "bigint", part("p1000000", "1000000", 5), part("p2000000", "2000000", 5), part("p3000000", "3000000", 5))
		snapshot.KeyColumnAutoIncrement, snapshot.AutoIncrementValue = true, &autoIncrement
		return snapshot
	}
	policy := model.PartitionPolicy{LeadValue: 2, CreateCount: 2}
	if decision := decidePartitionPolicy(table(500_000), policy, policyNow, partitionAssessOptions{}); decision.Action != partitionPolicyActionNone {
		t.Fatalf("2.5 partitions of ids remain and the lead is 2: decision = %+v", decision)
	}
	decision := decidePartitionPolicy(table(1_500_000), policy, policyNow, partitionAssessOptions{})
	if decision.Action != partitionPolicyActionCreate || decision.Kind != partitionKindAutoIncrement {
		t.Fatalf("1.5 partitions of ids remain and the lead is 2: decision = %+v", decision)
	}
	if got, want := names(decision), "p4000000<4000000 p5000000<5000000"; got != want {
		t.Fatalf("partitions = %s, want %s", got, want)
	}
}

// New partitions must look like the table's own. A name the table would never use (the platform default on a
// table that names by upper bound, say) makes later maintenance scripts and people miss partitions.
func TestPartitionPolicyContinuesTheTablesOwnNaming(t *testing.T) {
	policy := model.PartitionPolicy{LeadValue: 400, CreateCount: 2}
	for name, test := range map[string]struct {
		snapshot *model.DBPartitionSnapshot
		want     string
		inferred bool
	}{
		"named by the month they hold": {monthlyTable(), "p202701 p202702", true},
		"named by their upper bound": {partitionTable("RANGE COLUMNS", "`d`", "date", part("part_2026_11", "'2026-11-01'", 1), part("part_2026_12", "'2026-12-01'", 1), part("part_2027_01", "'2027-01-01'", 1)),
			"part_2027_02 part_2027_03", true},
		"daily, TO_DAYS": {partitionTable("RANGE", "to_days(`d`)", "date", part("d20261218", "740334", 1), part("d20261219", "740335", 1), part("d20261220", "740336", 1)),
			"d20261221 d20261222", true},
		"a running number": {partitionTable("RANGE COLUMNS", "`d`", "date", part("p07", "'2026-11-01'", 1), part("p08", "'2026-12-01'", 1), part("p09", "'2027-01-01'", 1)),
			"p202701 p202702", false},
		"no pattern at all": {partitionTable("RANGE COLUMNS", "`d`", "date", part("alpha", "'2026-11-01'", 1), part("beta", "'2026-12-01'", 1), part("gamma", "'2027-01-01'", 1)),
			"p202701 p202702", false},
	} {
		decision := decidePartitionPolicy(test.snapshot, policy, policyNow, partitionAssessOptions{})
		got := make([]string, 0)
		for _, partition := range decision.Partitions {
			got = append(got, partition.Name)
		}
		if strings.Join(got, " ") != test.want || decision.NameInferred != test.inferred {
			t.Errorf("%s: names=%v inferred=%v, want %q inferred=%v (decision %+v)", name, got, decision.NameInferred, test.want, test.inferred, decision)
		}
	}

	// Numeric keys: by upper bound, and a running number that keeps its zero padding.
	autoIncrement := uint64(2_900_000)
	byNumber := partitionTable("RANGE", "`id`", "bigint", part("p007", "1000000", 1), part("p008", "2000000", 1), part("p009", "3000000", 1))
	byNumber.KeyColumnAutoIncrement, byNumber.AutoIncrementValue = true, &autoIncrement
	decision := decidePartitionPolicy(byNumber, model.PartitionPolicy{LeadValue: 1, CreateCount: 2}, policyNow, partitionAssessOptions{})
	if got := names(decision); got != "p010<4000000 p011<5000000" || !decision.NameInferred {
		t.Fatalf("running number: %s inferred=%v", got, decision.NameInferred)
	}
}
