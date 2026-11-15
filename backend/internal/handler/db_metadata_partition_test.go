package handler

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

var partitionTestNow = time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)

// toDaysBound mirrors MySQL TO_DAYS(date) as stored in PARTITION_DESCRIPTION.
func toDaysBound(date string) string {
	t, _ := time.Parse("2006-01-02", date)
	return strconv.FormatInt(int64(t.Sub(time.Unix(0, 0).UTC()).Hours()/24)+mysqlToDaysUnixEpoch, 10)
}

func monthlyToDaysSnapshot(bounds []string, withMax bool, maxRows int64) model.DBPartitionSnapshot {
	snapshot := model.DBPartitionSnapshot{DatabaseName: "app", TableName: "t_order", PartitionMethod: "RANGE", PartitionExpression: "to_days(`created_at`)"}
	for i, bound := range bounds {
		snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "p" + bound, Ordinal: i + 1, Description: toDaysBound(bound)})
	}
	if withMax {
		snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "pmax", Ordinal: len(bounds) + 1, Description: "MAXVALUE", Rows: maxRows})
	}
	return snapshot
}

// A monthly TO_DAYS table whose last bound is 27 days away must be flagged (alert window 30 days) and
// the fix must continue the monthly cadence with the configured number of partitions.
func TestAssessPartitionTimeBoundInsideAlertWindow(t *testing.T) {
	snapshot := monthlyToDaysSnapshot([]string{"2026-11-01", "2026-12-01"}, false, 0)

	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})

	if got.Level != partitionLevelCritical || got.Kind != partitionKindTime || got.Reasons[0] != partitionReasonBoundSoon {
		t.Fatalf("assessment = %+v, want critical time bound_soon", got)
	}
	if got.RemainingDays == nil || *got.RemainingDays != 26 {
		t.Fatalf("remaining days = %v, want 26", got.RemainingDays)
	}
	want := "ALTER TABLE `app`.`t_order` ADD PARTITION (\n" +
		"  PARTITION `p202612` VALUES LESS THAN (TO_DAYS('2027-01-01')),\n" +
		"  PARTITION `p202701` VALUES LESS THAN (TO_DAYS('2027-02-01')),\n" +
		"  PARTITION `p202702` VALUES LESS THAN (TO_DAYS('2027-03-01'))\n);"
	if got.FixSQL != want {
		t.Fatalf("fix sql =\n%s\nwant\n%s", got.FixSQL, want)
	}
}

func TestAssessPartitionTimeBoundOutsideAlertWindowIsOK(t *testing.T) {
	snapshot := monthlyToDaysSnapshot([]string{"2027-01-01", "2027-02-01"}, false, 0)

	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})

	if got.Level != partitionLevelOK || got.FixSQL != "" {
		t.Fatalf("assessment = %+v, want ok without fix", got)
	}
}

// Without MAXVALUE, a passed bound means inserts are failing right now (ERROR 1526); the fix must
// catch up past today instead of only adding three partitions that are already in the past.
func TestAssessPartitionPassedBoundCatchesUpPastToday(t *testing.T) {
	snapshot := monthlyToDaysSnapshot([]string{"2026-08-01", "2026-09-01"}, false, 0)

	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})

	if got.Level != partitionLevelCritical || got.Reasons[0] != partitionReasonBoundPassed {
		t.Fatalf("assessment = %+v, want critical bound_passed", got)
	}
	if !strings.Contains(got.FixSQL, "TO_DAYS('2026-12-01')") || strings.Count(got.FixSQL, "PARTITION `p") != 3 {
		t.Fatalf("fix sql must reach past today:\n%s", got.FixSQL)
	}
}

// Rows already in the MAXVALUE partition mean data is outside the planned range; the fix must split
// MAXVALUE (REORGANIZE) and warn that the split moves rows.
func TestAssessPartitionMaxValueWithRowsUsesReorganize(t *testing.T) {
	snapshot := monthlyToDaysSnapshot([]string{"2027-01-01", "2027-02-01"}, true, 120)

	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 2})

	if got.Level != partitionLevelCritical || got.Reasons[0] != partitionReasonMaxValueHasRows {
		t.Fatalf("assessment = %+v, want critical maxvalue_has_rows", got)
	}
	if !strings.HasPrefix(got.FixSQL, "ALTER TABLE `app`.`t_order` REORGANIZE PARTITION `pmax` INTO (") ||
		!strings.Contains(got.FixSQL, "PARTITION `pmax` VALUES LESS THAN MAXVALUE") {
		t.Fatalf("fix sql =\n%s", got.FixSQL)
	}
	if !containsString(got.FixNotes, partitionNoteReorganizeMoves) {
		t.Fatalf("fix notes = %v, want reorganize warning", got.FixNotes)
	}
}

func TestAssessPartitionRangeColumnsDate(t *testing.T) {
	keyType := "date"
	snapshot := model.DBPartitionSnapshot{
		DatabaseName: "app", TableName: "t_daily", PartitionMethod: "RANGE COLUMNS", PartitionExpression: "`d`", KeyColumnType: &keyType,
		Partitions: []model.DBPartitionInfo{
			{Name: "p20261104", Description: "'2026-11-05'"},
			{Name: "p20261105", Description: "'2026-11-06'"},
			{Name: "pmax", Description: "MAXVALUE"},
		},
	}

	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 2})

	if got.Level != partitionLevelCritical || got.Interval != "1d" {
		t.Fatalf("assessment = %+v, want critical daily", got)
	}
	if !strings.Contains(got.FixSQL, "PARTITION `p20261106` VALUES LESS THAN ('2026-11-07')") || !strings.Contains(got.FixSQL, "VALUES LESS THAN (MAXVALUE)") {
		t.Fatalf("fix sql =\n%s", got.FixSQL)
	}
}

// For an auto-increment key, less than one partition width left is the signal; with room left it is OK.
func TestAssessPartitionAutoIncrement(t *testing.T) {
	near := uint64(1950)
	snapshot := model.DBPartitionSnapshot{
		DatabaseName: "app", TableName: "t_id", PartitionMethod: "RANGE", PartitionExpression: "`id`", KeyColumnAutoIncrement: true, AutoIncrementValue: &near,
		Partitions: []model.DBPartitionInfo{{Name: "p1", Description: "1000"}, {Name: "p2", Description: "2000"}},
	}
	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if got.Level != partitionLevelCritical || got.Kind != partitionKindAutoIncrement || got.Reasons[0] != partitionReasonAutoIncrementNearBound {
		t.Fatalf("assessment = %+v, want critical auto_increment_near_bound", got)
	}
	if !strings.Contains(got.FixSQL, "PARTITION `p3000` VALUES LESS THAN (3000)") || !strings.Contains(got.FixSQL, "PARTITION `p5000` VALUES LESS THAN (5000)") {
		t.Fatalf("fix sql =\n%s", got.FixSQL)
	}

	room := uint64(500)
	snapshot.AutoIncrementValue = &room
	if got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3}); got.Level != partitionLevelOK {
		t.Fatalf("assessment = %+v, want ok with a full partition left", got)
	}
}

func TestAssessPartitionNumericWithoutCurrentValueOnlyWarns(t *testing.T) {
	snapshot := model.DBPartitionSnapshot{
		DatabaseName: "app", TableName: "t_num", PartitionMethod: "RANGE", PartitionExpression: "`user_id`",
		Partitions: []model.DBPartitionInfo{{Name: "p1", Description: "1000"}, {Name: "p2", Description: "2000", Rows: 10}},
	}
	got := assessPartitionSnapshot(snapshot, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if got.Level != partitionLevelWarning || got.Reasons[0] != partitionReasonLastPartitionHasRows {
		t.Fatalf("assessment = %+v, want warning last_partition_has_rows", got)
	}
}

func TestAssessPartitionHashIsInfoOnly(t *testing.T) {
	got := assessPartitionSnapshot(model.DBPartitionSnapshot{PartitionMethod: "HASH", PartitionExpression: "`id`", Partitions: []model.DBPartitionInfo{{Name: "p0"}, {Name: "p1"}}}, partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if got.Level != partitionLevelInfo || got.Kind != partitionKindNotRange || got.FixSQL != "" {
		t.Fatalf("assessment = %+v, want info not_range", got)
	}
}

func TestSortPartitionViewsPutsCriticalFirst(t *testing.T) {
	views := []partitionSnapshotView{
		{DBPartitionSnapshot: model.DBPartitionSnapshot{TableName: "a"}, Assessment: partitionAssessment{Level: partitionLevelInfo}},
		{DBPartitionSnapshot: model.DBPartitionSnapshot{TableName: "b"}, Assessment: partitionAssessment{Level: partitionLevelOK}},
		{DBPartitionSnapshot: model.DBPartitionSnapshot{TableName: "c"}, Assessment: partitionAssessment{Level: partitionLevelCritical}},
		{DBPartitionSnapshot: model.DBPartitionSnapshot{TableName: "d"}, Assessment: partitionAssessment{Level: partitionLevelWarning}},
	}
	sortPartitionViews(views)
	order := []string{views[0].TableName, views[1].TableName, views[2].TableName, views[3].TableName}
	if strings.Join(order, ",") != "c,d,b,a" {
		t.Fatalf("order = %v, want c,d,b,a", order)
	}
}

func epochSnapshot(keyType string, bounds ...int64) model.DBPartitionSnapshot {
	snapshot := model.DBPartitionSnapshot{DatabaseName: "app", TableName: "t_index_price", PartitionMethod: "RANGE", PartitionExpression: "`created_time`", KeyColumnType: &keyType}
	for i, bound := range bounds {
		snapshot.Partitions = append(snapshot.Partitions, model.DBPartitionInfo{Name: "p" + strconv.Itoa(i), Description: strconv.FormatInt(bound, 10)})
	}
	return snapshot
}

// Tables partitioned on a BIGINT millisecond timestamp (e.g. RANGE(`created_time`)) are time-based; they
// must get the days-left alert and a fix SQL in milliseconds, not the weaker "last partition has rows" check.
func TestAssessPartitionEpochMillisecondsMonthly(t *testing.T) {
	ms := func(date string) int64 {
		parsed, _ := time.Parse("2006-01-02", date)
		return parsed.UnixMilli()
	}
	got := assessPartitionSnapshot(epochSnapshot("bigint", ms("2026-11-01"), ms("2026-12-01")), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 2})

	if got.Kind != partitionKindTime || got.Level != partitionLevelCritical || got.Interval != "1mo" {
		t.Fatalf("assessment = %+v, want critical monthly time", got)
	}
	want := "  PARTITION `p202612` VALUES LESS THAN (" + strconv.FormatInt(ms("2027-01-01"), 10) + "),\n" +
		"  PARTITION `p202701` VALUES LESS THAN (" + strconv.FormatInt(ms("2027-02-01"), 10) + ")"
	if !strings.Contains(got.FixSQL, want) {
		t.Fatalf("fix sql =\n%s\nwant to contain\n%s", got.FixSQL, want)
	}

	// The reported table: monthly up to 2029-01-01 is time-based and fine.
	healthy := assessPartitionSnapshot(epochSnapshot("bigint", 1859212800000, 1861891200000), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if healthy.Kind != partitionKindTime || healthy.Level != partitionLevelOK || healthy.LastBoundAt.Format("2006-01-02") != "2029-01-01" {
		t.Fatalf("assessment = %+v, want ok time bound 2029-01-01", healthy)
	}
}

// Seconds bounds at Taipei midnight (16:00 UTC) must be read in UTC+8 so names and new bounds stay on
// local midnights.
func TestAssessPartitionEpochSecondsDailyInTaipeiOffset(t *testing.T) {
	taipei := time.FixedZone("UTC+8", 8*3600)
	sec := func(day int) int64 { return time.Date(2026, 11, day, 0, 0, 0, 0, taipei).Unix() }

	got := assessPartitionSnapshot(epochSnapshot("int", sec(5), sec(6)), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 1})

	if got.Kind != partitionKindTime || got.Interval != "1d" {
		t.Fatalf("assessment = %+v, want daily time", got)
	}
	if !strings.Contains(got.FixSQL, "PARTITION `p20261106` VALUES LESS THAN ("+strconv.FormatInt(sec(7), 10)+")") {
		t.Fatalf("fix sql =\n%s", got.FixSQL)
	}
}

// ID ranges must not be mistaken for timestamps: bounds that do not share a time of day stay numeric.
func TestAssessPartitionIDRangeIsNotEpoch(t *testing.T) {
	for _, bounds := range [][]int64{{1000000000, 2000000000}, {1700000000000, 1700000500000}} {
		got := assessPartitionSnapshot(epochSnapshot("bigint", bounds...), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
		if got.Kind != partitionKindNumeric {
			t.Fatalf("bounds %v: kind = %q, want numeric", bounds, got.Kind)
		}
	}
	if got := assessPartitionSnapshot(epochSnapshot("varchar", 1859212800000, 1861891200000), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3}); got.Kind == partitionKindTime {
		t.Fatal("non-integer key column must not be read as a timestamp")
	}
}

var defaultSnowflake = partitionAssessOptions{AlertDays: 30, SuggestCount: 3, SnowflakeEpochMs: 1600000000000, SnowflakeShift: 22}

// snowflakeBound mirrors the history schema.sql generator: (first_of_month_ms_taipei - 1600000000000) << 22.
func snowflakeBound(year int, month time.Month) int64 {
	taipei := time.FixedZone("UTC+8", 8*3600)
	return (time.Date(year, month, 1, 0, 0, 0, 0, taipei).UnixMilli() - 1600000000000) << 22
}

// history t_order / t_order_fill_transaction partition RANGE(`id`) on Snowflake IDs. Read as plain numbers
// they only warn once the last partition has rows (one month before inserts fail); decoded they get the
// same 30-day alert and fix SQL as any time-based partition.
func TestAssessPartitionSnowflakeHistoryOrder(t *testing.T) {
	// The real bounds of p202811 / p202812 in production.
	got := assessPartitionSnapshot(epochSnapshot("bigint", 1087217283891200000, 1098451307724800000), partitionTestNow, defaultSnowflake)
	if got.Kind != partitionKindTime || got.Level != partitionLevelOK || got.Interval != "1mo" {
		t.Fatalf("assessment = %+v, want ok monthly time", got)
	}
	if got.LastBoundAt.Format("2006-01-02 15:04 -07:00") != "2029-01-01 00:00 +08:00" {
		t.Fatalf("last bound = %v, want 2029-01-01 Taipei midnight", got.LastBoundAt)
	}

	near := assessPartitionSnapshot(epochSnapshot("bigint", snowflakeBound(2026, time.November), snowflakeBound(2026, time.December)), partitionTestNow, defaultSnowflake)
	if near.Level != partitionLevelCritical || near.Reasons[0] != partitionReasonBoundSoon {
		t.Fatalf("assessment = %+v, want critical bound_soon", near)
	}
	want := "PARTITION `p202612` VALUES LESS THAN (" + strconv.FormatInt(snowflakeBound(2027, time.January), 10) + ")"
	if !strings.Contains(near.FixSQL, want) {
		t.Fatalf("fix sql =\n%s\nwant to contain %s", near.FixSQL, want)
	}
}

// Without a Snowflake configuration (or for IDs that are not shifted timestamps) the key stays numeric.
func TestAssessPartitionSnowflakeRequiresConfigAndAlignedBounds(t *testing.T) {
	bounds := []int64{1087217283891200000, 1098451307724800000}
	if got := assessPartitionSnapshot(epochSnapshot("bigint", bounds...), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3}); got.Kind != partitionKindNumeric {
		t.Fatalf("kind = %q without snowflake config, want numeric", got.Kind)
	}
	if got := assessPartitionSnapshot(epochSnapshot("bigint", 1000000, 2000000), partitionTestNow, defaultSnowflake); got.Kind != partitionKindNumeric {
		t.Fatalf("kind = %q for plain id ranges, want numeric", got.Kind)
	}
}

// The decodable range is 1971–2200. Pre-2000 history is recognised, and a seconds value that happens to be
// a whole number of thousands (so it also passes the millisecond check) must still be read as seconds:
// read as milliseconds it lands in January 1970, below the lower bound.
func TestAssessPartitionEpochRangeAndSecondsMillisecondsAmbiguity(t *testing.T) {
	ms := func(date string) int64 {
		parsed, _ := time.Parse("2006-01-02", date)
		return parsed.UnixMilli()
	}
	old := assessPartitionSnapshot(epochSnapshot("bigint", ms("1990-01-01"), ms("1990-02-01")), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if old.Kind != partitionKindTime || old.LastBoundAt.Format("2006-01-02") != "1990-02-01" {
		t.Fatalf("assessment = %+v, want 1990 bounds read as milliseconds", old)
	}

	// UTC midnights in 2029 whose seconds values are divisible by 1000.
	seconds := assessPartitionSnapshot(epochSnapshot("bigint", 1861920000, 1862352000), partitionTestNow, partitionAssessOptions{AlertDays: 30, SuggestCount: 3})
	if seconds.Kind != partitionKindTime || seconds.LastBoundAt.Year() != 2029 {
		t.Fatalf("assessment = %+v, want seconds read as 2029", seconds)
	}
}
