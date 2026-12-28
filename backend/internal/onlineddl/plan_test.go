package onlineddl

import (
	"errors"
	"testing"
)

func rows(n int64) *int64 { return &n }

func inplace(lock, detail string, extra ...string) PlanIssue {
	params := map[string]any{"lock": lock, "detail": detail}
	if len(extra) > 0 {
		params["advice"] = extra[0]
	}
	return PlanIssue{Code: IssueCodeRebuildInplace, Params: params}
}

var (
	instantNote = PlanIssue{Code: IssueCodeInstant}
	copyIssue   = PlanIssue{Code: IssueCodeRebuildCopy}
	safeNote    = PlanIssue{Code: IssueCodeColumnChangeSafe}
	unsafeNote  = PlanIssue{Code: IssueCodeColumnChangeUnsafe}
)

// The suggestion decides whether a DDL runs unattended, with an external tool, or waits for a person.
// A wrong answer either blocks writes on a hot table (native where a tool was needed) or silently loses
// rows (a tool where only native is safe), so every category of the spec is pinned here.
func TestSuggestPlan(t *testing.T) {
	const threshold = 5_000_000
	small, large := rows(1000), rows(threshold+1)
	cases := []struct {
		name      string
		sql       string
		issues    []PlanIssue
		rows      *int64
		noGhost   bool
		noPTOSC   bool
		category  int
		mode      string
		status    string
		reason    string
		detail    string
		fallbacks []string
	}{
		{name: "CREATE TABLE is not an alter", sql: "CREATE TABLE t (id BIGINT PRIMARY KEY)",
			category: PlanCategoryNotAlter, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonNotAlter},
		{name: "DROP TABLE is not an alter", sql: "DROP TABLE t",
			category: PlanCategoryNotAlter, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonNotAlter},

		// Partition maintenance has no probe result (the probe's ALGORITHM clause is a syntax error after
		// DROP PARTITION) and no tool that can run it, so there is nothing for a person to choose. Testnet
		// TK-20261222-125821000-46BB01: two DROP PARTITION statements kept an auto-executed ticket waiting.
		{name: "DROP PARTITION runs natively without a probe", sql: "ALTER TABLE t DROP PARTITION p202407, p202408", rows: large,
			category: PlanCategoryPartition, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonPartition},
		{name: "ADD PARTITION runs natively", sql: "ALTER TABLE t ADD PARTITION (PARTITION p202701 VALUES LESS THAN (202702))", rows: large,
			category: PlanCategoryPartition, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonPartition},
		{name: "TRUNCATE PARTITION runs natively", sql: "ALTER TABLE t TRUNCATE PARTITION p202407",
			category: PlanCategoryPartition, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonPartition},
		{name: "EXCHANGE PARTITION runs natively", sql: "ALTER TABLE t EXCHANGE PARTITION p202407 WITH TABLE t_archive", rows: large,
			category: PlanCategoryPartition, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonPartition},
		// Re-partitioning copies every row and blocks writes meanwhile, on any table size. gh-ost and pt-osc
		// give the same rows and partitions as the native ALTER (measured) without blocking, so it always goes
		// to a tool, like every other ALTER that blocks writes.
		{name: "REORGANIZE PARTITION on a small table goes to gh-ost too", sql: "ALTER TABLE t REORGANIZE PARTITION pmax INTO (PARTITION p202701 VALUES LESS THAN (202702), PARTITION pmax VALUES LESS THAN MAXVALUE)", rows: small,
			category: PlanCategoryPartition, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "REORGANIZE PARTITION on a large table goes to gh-ost", sql: "ALTER TABLE t REORGANIZE PARTITION pmax INTO (PARTITION p202701 VALUES LESS THAN (202702), PARTITION pmax VALUES LESS THAN MAXVALUE)", rows: large,
			category: PlanCategoryPartition, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "REMOVE PARTITIONING on a large table goes to gh-ost", sql: "ALTER TABLE t REMOVE PARTITIONING", rows: large,
			category: PlanCategoryPartition, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "PARTITION BY on a large table goes to pt-osc without gh-ost", sql: "ALTER TABLE t PARTITION BY HASH (id) PARTITIONS 8", rows: large, noGhost: true,
			category: PlanCategoryPartition, mode: ModePTOSC, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "COALESCE PARTITION on a large table goes to gh-ost", sql: "ALTER TABLE t COALESCE PARTITION 2", rows: large,
			category: PlanCategoryPartition, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "re-partitioning a large table without any tool waits for a person", sql: "ALTER TABLE t REBUILD PARTITION p1", rows: large, noGhost: true, noPTOSC: true,
			category: PlanCategoryPartition, status: PlanStatusNeedsManual, reason: PlanReasonPartitionRebuild, detail: PlanDetailToolsUnavailable},
		{name: "re-partitioning does not need the table size", sql: "ALTER TABLE t REMOVE PARTITIONING",
			category: PlanCategoryPartition, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonPartitionRebuild},
		{name: "a column change next to a partition clause is not partition-only", sql: "ALTER TABLE t ADD COLUMN c INT, DROP PARTITION p1", rows: small,
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailNoProbeResult},

		{name: "alter without a probe result waits for a person", sql: "ALTER TABLE t ADD COLUMN c INT", rows: small,
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailNoProbeResult},
		{name: "rebuild unknown counts as not probed", sql: "ALTER TABLE t ADD INDEX i (c)", rows: small,
			issues:   []PlanIssue{inplace("NONE", "rebuild_unknown")},
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailRebuildUnknown},
		{name: "rows unknown counts as not probed", sql: "ALTER TABLE t ADD INDEX i (c)",
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "rows_unknown")},
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailRowsUnknown},

		{name: "unique key on a small table runs natively but waits for a person", sql: "ALTER TABLE t ADD UNIQUE KEY uk (c)", rows: small,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryUniqueKey, mode: ModeNative, status: PlanStatusNeedsConfirm, reason: PlanReasonUniqueKeyChange},
		{name: "unique key on a large table is never given to a tool", sql: "ALTER TABLE t ADD UNIQUE KEY uk (c)", rows: large,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "over_threshold")},
			category: PlanCategoryUniqueKey, status: PlanStatusNeedsManual, reason: PlanReasonUniqueKeyChange, detail: PlanDetailOverThreshold},
		{name: "primary key change on a large COPY table still waits for a person", sql: "ALTER TABLE t DROP PRIMARY KEY, ADD PRIMARY KEY (a, b)", rows: large,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryUniqueKey, status: PlanStatusNeedsManual, reason: PlanReasonUniqueKeyChange, detail: PlanDetailOverThreshold},
		{name: "column level UNIQUE counts as a unique key", sql: "ALTER TABLE t ADD COLUMN c INT UNIQUE", rows: large,
			issues:   []PlanIssue{inplace("NONE", "rebuild", "over_threshold")},
			category: PlanCategoryUniqueKey, status: PlanStatusNeedsManual, reason: PlanReasonUniqueKeyChange, detail: PlanDetailOverThreshold},
		{name: "CREATE UNIQUE INDEX is classified as a unique key", sql: "CREATE UNIQUE INDEX uk ON t (c)", rows: large,
			category: PlanCategoryUniqueKey, status: PlanStatusNeedsManual, reason: PlanReasonUniqueKeyChange, detail: PlanDetailOverThreshold},

		{name: "narrowing on a small table runs natively after confirmation", sql: "ALTER TABLE t MODIFY c VARCHAR(10) NOT NULL", rows: small,
			issues:   []PlanIssue{copyIssue, unsafeNote},
			category: PlanCategoryColumnChange, mode: ModeNative, status: PlanStatusNeedsConfirm, reason: PlanReasonNarrowingChange},
		{name: "narrowing on a large table is never given to a tool", sql: "ALTER TABLE t MODIFY c VARCHAR(10) NOT NULL", rows: large,
			issues:   []PlanIssue{copyIssue, unsafeNote},
			category: PlanCategoryColumnChange, status: PlanStatusNeedsManual, reason: PlanReasonNarrowingChange, detail: PlanDetailOverThreshold},
		{name: "CONVERT TO CHARACTER SET follows the column change check", sql: "ALTER TABLE t CONVERT TO CHARACTER SET utf8mb4", rows: large,
			issues:   []PlanIssue{copyIssue, unsafeNote},
			category: PlanCategoryColumnChange, status: PlanStatusNeedsManual, reason: PlanReasonNarrowingChange, detail: PlanDetailOverThreshold},
		{name: "column change without a safety verdict waits for a person", sql: "ALTER TABLE t MODIFY c VARCHAR(200)", rows: large,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailColumnChangeUnknown},
		{name: "INSTANT column change skips the narrowing check", sql: "ALTER TABLE t MODIFY c ENUM('a','b','c')", rows: large,
			issues:   []PlanIssue{instantNote, unsafeNote},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonInstant},

		{name: "INSTANT add column", sql: "ALTER TABLE t ADD COLUMN c INT", rows: large,
			issues:   []PlanIssue{instantNote},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonInstant},
		{name: "drop index only changes metadata", sql: "ALTER TABLE t DROP INDEX i", rows: large,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "over_threshold")},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonMetadataOnly},
		{name: "safe varchar extension without rebuild only changes metadata", sql: "ALTER TABLE t MODIFY c VARCHAR(100)", rows: large,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "over_threshold"), safeNote},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonMetadataOnly},
		{name: "DROP INDEX statement only changes metadata", sql: "DROP INDEX i ON t", rows: large,
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonMetadataOnly},

		{name: "add index on a small table runs natively", sql: "ALTER TABLE t ADD INDEX i (c)", rows: small,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryAddIndex, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonAddIndex},
		{name: "add index on a large table uses gh-ost", sql: "ALTER TABLE t ADD INDEX i (c)", rows: large,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "over_threshold")},
			category: PlanCategoryAddIndex, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonAddIndex},
		{name: "add index mixed with a metadata change stays an add index", sql: "ALTER TABLE t ADD INDEX i (c), DROP INDEX old", rows: small,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryAddIndex, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonAddIndex},
		{name: "CREATE INDEX on a large table uses a tool", sql: "CREATE INDEX i ON t (c)", rows: large, noGhost: true,
			category: PlanCategoryAddIndex, mode: ModePTOSC, status: PlanStatusConfirmed, reason: PlanReasonAddIndex},
		{name: "CREATE INDEX with unknown rows waits for a person", sql: "CREATE INDEX i ON t (c)",
			category: PlanCategoryNotProbed, status: PlanStatusNeedsManual, reason: PlanReasonNotProbed, detail: PlanDetailRowsUnknown},
		{name: "add index on a large table without tools waits for a person", sql: "ALTER TABLE t ADD INDEX i (c)", rows: large, noGhost: true, noPTOSC: true,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild", "over_threshold")},
			category: PlanCategoryAddIndex, status: PlanStatusNeedsManual, reason: PlanReasonAddIndex, detail: PlanDetailToolsUnavailable},

		{name: "inplace rebuild at the threshold still runs natively", sql: "ALTER TABLE t ADD COLUMN c INT AFTER a", rows: rows(threshold),
			issues:   []PlanIssue{inplace("NONE", "rebuild")},
			category: PlanCategoryInplaceRebuild, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonInplaceRebuild},
		{name: "inplace rebuild above the threshold uses a tool", sql: "ALTER TABLE t ADD COLUMN c INT AFTER a", rows: large,
			issues:   []PlanIssue{inplace("NONE", "rebuild", "over_threshold")},
			category: PlanCategoryInplaceRebuild, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonInplaceRebuild},
		{name: "instant limit reached uses a tool even on a small table", sql: "ALTER TABLE t ADD COLUMN c INT", rows: small,
			issues:   []PlanIssue{inplace("DEFAULT", "instant_limit")},
			category: PlanCategoryInplaceRebuild, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonInstantLimit},

		{name: "COPY uses a tool even on a small table", sql: "ALTER TABLE t ENGINE=InnoDB, ALGORITHM=COPY", rows: small,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryBlocksWrites, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonBlocksWrites},
		{name: "LOCK=SHARED blocks writes and uses a tool", sql: "ALTER TABLE t ADD FULLTEXT INDEX ft (c)", rows: small,
			issues:   []PlanIssue{inplace("SHARED", "no_rebuild")},
			category: PlanCategoryBlocksWrites, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonBlocksWrites},
		{name: "COPY without tools waits for a person instead of blocking writes natively", sql: "ALTER TABLE t ENGINE=InnoDB", rows: small, noGhost: true, noPTOSC: true,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryBlocksWrites, status: PlanStatusNeedsManual, reason: PlanReasonBlocksWrites, detail: PlanDetailToolsUnavailable},
		{name: "dropping a partition runs natively even when a probe says COPY", sql: "ALTER TABLE t DROP PARTITION p0", rows: large,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryPartition, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonPartition},
		// Other changes may be combined with PARTITION BY / REMOVE PARTITIONING only. The probe now reaches these
		// statements (its ALGORITHM clause goes first), MySQL answers COPY, and the usual rule sends them to a tool.
		{name: "a column added while removing partitioning follows the probe", sql: "ALTER TABLE t ADD COLUMN c INT REMOVE PARTITIONING", rows: small,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryBlocksWrites, mode: ModeGhost, status: PlanStatusConfirmed, reason: PlanReasonBlocksWrites},
		{name: "a column and an index added while re-partitioning follow the probe", sql: "ALTER TABLE t ADD COLUMN c INT, ADD INDEX i (c) PARTITION BY HASH (id) PARTITIONS 4", rows: large, noGhost: true,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryBlocksWrites, mode: ModePTOSC, status: PlanStatusConfirmed, reason: PlanReasonBlocksWrites},
		{name: "RENAME TO cannot go to a tool", sql: "ALTER TABLE t RENAME TO t2, ADD INDEX i (c)", rows: large,
			issues:   []PlanIssue{copyIssue},
			category: PlanCategoryBlocksWrites, status: PlanStatusNeedsManual, reason: PlanReasonBlocksWrites, detail: PlanDetailToolUnsupported},

		// A table comment only changes the data dictionary: the testnet ticket TK-20261214-010324000-1EAB06 stopped
		// automatic execution because COMMENT = was not recognised.
		{name: "table comment is metadata only", sql: "ALTER TABLE t COMMENT = 'x'", rows: small,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonMetadataOnly},
		{name: "AUTO_INCREMENT and a comment together are metadata only", sql: "ALTER TABLE t AUTO_INCREMENT = 1000, COMMENT = 'x'", rows: large,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryInstant, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonMetadataOnly},
		{name: "a comment that also rebuilds the table is not metadata only", sql: "ALTER TABLE t COMMENT = 'x', ROW_FORMAT = DYNAMIC", rows: small,
			issues:   []PlanIssue{inplace("NONE", "rebuild")},
			category: PlanCategoryInplaceRebuild, mode: ModeNative, status: PlanStatusConfirmed, reason: PlanReasonInplaceRebuild},
		{name: "inplace change that is neither metadata nor add index waits for a person", sql: "ALTER TABLE t KEY_BLOCK_SIZE = 8", rows: small,
			issues:   []PlanIssue{inplace("NONE", "no_rebuild")},
			category: PlanCategoryUnclassified, status: PlanStatusNeedsManual, reason: PlanReasonUnclassified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SuggestPlan(PlanInput{
				SQL: tc.sql, Issues: tc.issues, Rows: tc.rows, Threshold: threshold,
				GhostAvailable: !tc.noGhost, PTOSCAvailable: !tc.noPTOSC,
			})
			if got.Category != tc.category || got.Mode != tc.mode || got.Status != tc.status || got.Reason != tc.reason || got.Detail != tc.detail {
				t.Fatalf("got category=%d mode=%q status=%q reason=%q detail=%q, want category=%d mode=%q status=%q reason=%q detail=%q",
					got.Category, got.Mode, got.Status, got.Reason, got.Detail, tc.category, tc.mode, tc.status, tc.reason, tc.detail)
			}
		})
	}
}

// A safe column change is no longer a line in the review; it is a mark on the probe result. Missing it
// would send every MODIFY to "needs a decision", reading it wrongly would hand a narrowing change to a tool.
func TestSuggestPlanReadsTheSafeMarkOnTheProbeResult(t *testing.T) {
	marked := PlanIssue{Code: IssueCodeRebuildCopy, Params: map[string]any{IssueParamColumnChange: ColumnChangeSafe}}
	got := SuggestPlan(PlanInput{SQL: "ALTER TABLE t MODIFY c BIGINT", Issues: []PlanIssue{marked}, Rows: rows(10), Threshold: 100, GhostAvailable: true})
	if got.Category != PlanCategoryBlocksWrites || got.Mode != ModeGhost {
		t.Fatalf("a marked safe COPY change goes to a tool, got %+v", got)
	}
	unmarked := SuggestPlan(PlanInput{SQL: "ALTER TABLE t MODIFY c BIGINT", Issues: []PlanIssue{copyIssue}, Rows: rows(10), Threshold: 100, GhostAvailable: true})
	if unmarked.Status != PlanStatusNeedsManual || unmarked.Detail != PlanDetailColumnChangeUnknown {
		t.Fatalf("without a verdict the change needs a decision, got %+v", unmarked)
	}
}

// With the probe rule off no ALTER can be classified. Naming the rule tells the executor (and the admin)
// what to turn back on, instead of a generic "no probe result".
func TestSuggestPlanNamesTheDisabledProbeRule(t *testing.T) {
	got := SuggestPlan(PlanInput{SQL: "ALTER TABLE t ADD COLUMN c INT", Rows: rows(10), Threshold: 100, ProbeRuleDisabled: true})
	if got.Status != PlanStatusNeedsManual || got.Reason != PlanReasonNotProbed || got.Detail != PlanDetailRuleDisabled {
		t.Fatalf("got %+v", got)
	}
	probed := SuggestPlan(PlanInput{SQL: "ALTER TABLE t ADD COLUMN c INT", Issues: []PlanIssue{instantNote}, Rows: rows(10), Threshold: 100, ProbeRuleDisabled: true})
	if probed.Status != PlanStatusConfirmed {
		t.Fatalf("a statement that was probed before the rule was turned off keeps its result: %+v", probed)
	}
}

// The version mismatch note is shown to the reviewer only; it must not change the suggestion.
func TestSuggestPlanIgnoresVersionMismatch(t *testing.T) {
	base := PlanInput{SQL: "ALTER TABLE t ADD COLUMN c INT", Issues: []PlanIssue{instantNote}, Rows: rows(10), Threshold: 100, GhostAvailable: true}
	with := base
	with.Issues = append([]PlanIssue{{Code: "ddl_algorithm.version_mismatch"}}, base.Issues...)
	if a, b := SuggestPlan(base), SuggestPlan(with); a.Status != b.Status || a.Mode != b.Mode || a.Category != b.Category {
		t.Fatalf("version mismatch changed the suggestion: %+v vs %+v", a, b)
	}
}

// Confirmation is kept for the statements that can affect data: a narrowing column change and a new unique
// key. A tool the platform suggests for any other reason (it only avoids blocking writes or a long native
// run) is confirmed by the platform, so the executor is not asked to press a button that decides nothing.
func TestSuggestPlanAsksForConfirmationOnlyWhenDataIsAtRisk(t *testing.T) {
	small := int64(100)
	suggest := func(sql string, issues ...PlanIssue) PlanSuggestion {
		return SuggestPlan(PlanInput{SQL: sql, Issues: issues, Rows: &small, Threshold: 5_000_000, GhostAvailable: true, PTOSCAvailable: true})
	}
	copyIssue := PlanIssue{Code: IssueCodeRebuildCopy, Params: map[string]any{"lock": "SHARED"}}
	safe := PlanIssue{Code: IssueCodeRebuildCopy, Params: map[string]any{"lock": "SHARED", IssueParamColumnChange: ColumnChangeSafe}}

	if got := suggest("ALTER TABLE t MODIFY c BIGINT NOT NULL", safe); got.Mode != ModeGhost || got.Status != PlanStatusConfirmed {
		t.Errorf("a safe widening that blocks writes: gh-ost confirmed by the platform, got %+v", got)
	}
	if got := suggest("ALTER TABLE t MODIFY c VARCHAR(5) NOT NULL", copyIssue, PlanIssue{Code: IssueCodeColumnChangeUnsafe}); got.Status != PlanStatusNeedsConfirm {
		t.Errorf("a narrowing change must wait for a person, got %+v", got)
	}
	if got := suggest("ALTER TABLE t ADD UNIQUE KEY uk (c)", PlanIssue{Code: IssueCodeRebuildInplace, Params: map[string]any{"lock": "NONE", "detail": "no_rebuild"}}); got.Status != PlanStatusNeedsConfirm {
		t.Errorf("a new unique key must wait for a person, got %+v", got)
	}
}

// gh-ost 1.1.6 and pt-osc 3.7.1 both "succeeded" at DROP PARTITION and TRUNCATE PARTITION on MySQL 8.0 while
// every row was still there: the ALTER runs on an empty copy and the rows are copied over afterwards. Such a
// statement must never reach a tool, whoever picks the mode.
func TestPartitionStatementsOnExistingPartitionsNeverGoToATool(t *testing.T) {
	for sql, nativeOnly := range map[string]bool{
		"ALTER TABLE t DROP PARTITION p1":                                  true,
		"ALTER TABLE t TRUNCATE PARTITION p1":                              true,
		"ALTER TABLE t ADD PARTITION (PARTITION p9 VALUES LESS THAN (99))": true,
		"ALTER TABLE t EXCHANGE PARTITION p1 WITH TABLE t2":                true,
		"ALTER TABLE t OPTIMIZE PARTITION p1":                              true,
		"ALTER TABLE t ADD COLUMN c INT, DROP PARTITION p1":                true,
		"ALTER TABLE t REMOVE PARTITIONING":                                false,
		"ALTER TABLE t PARTITION BY HASH (id) PARTITIONS 8":                false,
		"ALTER TABLE t REORGANIZE PARTITION p1 INTO (PARTITION p1 VALUES LESS THAN (5), PARTITION p1b VALUES LESS THAN (10))": false,
		"ALTER TABLE t REBUILD PARTITION p1": false,
		"ALTER TABLE t ADD COLUMN c INT":     false,
		"DROP TABLE t":                       false,
	} {
		if got := PartitionNativeOnly(sql); got != nativeOnly {
			t.Errorf("PartitionNativeOnly(%q) = %v, want %v", sql, got, nativeOnly)
		}
		_, err := ParseToolAlter(sql, "db")
		if nativeOnly && !errors.Is(err, ErrPartitionNativeOnly) {
			t.Errorf("ParseToolAlter(%q) err = %v, want ErrPartitionNativeOnly", sql, err)
		}
		if !nativeOnly && errors.Is(err, ErrPartitionNativeOnly) {
			t.Errorf("ParseToolAlter(%q) refused a statement the tools can run", sql)
		}
		// The plan still needs the table name and size of a native-only statement.
		if nativeOnly {
			if stmt, err := ParseApprovedAlter(sql, "db"); err != nil || stmt.Table != "t" {
				t.Errorf("ParseApprovedAlter(%q) = %+v, %v", sql, stmt, err)
			}
		}
	}
}

// Adding partitions to a table that ends in MAXVALUE is written as REORGANIZE of that partition. While it is
// empty no row moves, so sending it to gh-ost / pt-osc like other re-partitioning would copy the whole table
// for nothing. Only that exact shape qualifies, and only when the caller found the partition empty.
func TestSuggestPlanRunsAnEmptyMaxValueSplitNatively(t *testing.T) {
	split := "ALTER TABLE t REORGANIZE PARTITION pmax INTO (PARTITION p202701 VALUES LESS THAN ('2027-02-01'), PARTITION pmax VALUES LESS THAN (MAXVALUE))"
	input := PlanInput{SQL: split, GhostAvailable: true, PTOSCAvailable: true, MaxValueSplitEmpty: true}
	if got := SuggestPlan(input); got.Mode != ModeNative || got.Status != PlanStatusConfirmed || got.Reason != PlanReasonPartitionSplitEmptyMaxValue {
		t.Fatalf("empty MAXVALUE split: %+v", got)
	}
	// Rows in MAXVALUE (or an unreadable table): the split moves data, so it still goes to a tool.
	input.MaxValueSplitEmpty = false
	if got := SuggestPlan(input); got.Mode != ModeGhost || got.Reason != PlanReasonPartitionRebuild {
		t.Fatalf("MAXVALUE split not known to be empty: %+v", got)
	}

	for sql, want := range map[string]string{
		split: "pmax",
		"ALTER TABLE t REORGANIZE PARTITION `p_future` INTO (PARTITION p1 VALUES LESS THAN (100), PARTITION p_future VALUES LESS THAN MAXVALUE)":        "p_future",
		"ALTER TABLE t REORGANIZE PARTITION p1 INTO (PARTITION p1a VALUES LESS THAN (50), PARTITION p1b VALUES LESS THAN (100))":                        "",
		"ALTER TABLE t REORGANIZE PARTITION p1, pmax INTO (PARTITION p1 VALUES LESS THAN (50), PARTITION pmax VALUES LESS THAN MAXVALUE)":               "",
		"ALTER TABLE t ADD COLUMN c INT, REORGANIZE PARTITION pmax INTO (PARTITION p1 VALUES LESS THAN (50), PARTITION pmax VALUES LESS THAN MAXVALUE)": "",
		"ALTER TABLE t ADD PARTITION (PARTITION p1 VALUES LESS THAN (50))":                                                                              "",
	} {
		if got, ok := MaxValueSplitPartition(sql); got != want || ok != (want != "") {
			t.Errorf("MaxValueSplitPartition(%q) = %q, %v; want %q", sql, got, ok, want)
		}
	}
}
