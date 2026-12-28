package handler

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Partition inspection is evaluated at read time from the stored snapshot, so "days left" is always
// relative to now and follows the current alert settings without waiting for the next scan.

const (
	partitionLevelCritical = "critical"
	partitionLevelWarning  = "warning"
	partitionLevelOK       = "ok"
	partitionLevelInfo     = "info"

	partitionKindTime          = "time"
	partitionKindAutoIncrement = "auto_increment"
	partitionKindNumeric       = "numeric"
	partitionKindNotRange      = "not_range"
	partitionKindUnsupported   = "unsupported"

	// Reasons are codes the UI translates.
	partitionReasonBoundPassed            = "bound_passed"
	partitionReasonBoundSoon              = "bound_soon"
	partitionReasonMaxValueHasRows        = "maxvalue_has_rows"
	partitionReasonAutoIncrementPassed    = "auto_increment_passed"
	partitionReasonAutoIncrementNearBound = "auto_increment_near_bound"
	partitionReasonLastPartitionHasRows   = "last_partition_has_rows"

	partitionNoteRenameToConvention = "rename_to_convention"
	partitionNoteReorganizeMoves    = "reorganize_moves_rows"
	partitionNoteUseDDLTicket       = "use_ddl_ticket"
	partitionNoteSingleBoundGuess   = "single_bound_interval_guess"

	// TO_DAYS('1970-01-01') and TO_SECONDS('1970-01-01 00:00:00').
	mysqlToDaysUnixEpoch    = 719528
	mysqlToSecondsUnixEpoch = 62167219200
	maxGeneratedPartitions  = 120
)

type partitionAssessment struct {
	Level             string     `json:"level"`
	Kind              string     `json:"kind"`
	Reasons           []string   `json:"reasons"`
	HasMaxValue       bool       `json:"has_maxvalue"`
	MaxValuePartition string     `json:"maxvalue_partition,omitempty"`
	MaxValueRows      int64      `json:"maxvalue_rows"`
	LastBound         string     `json:"last_bound,omitempty"`
	LastBoundAt       *time.Time `json:"last_bound_at,omitempty"`
	RemainingDays     *int       `json:"remaining_days,omitempty"`
	CurrentValue      *uint64    `json:"current_value,omitempty"`
	RemainingValues   *int64     `json:"remaining_values,omitempty"`
	Interval          string     `json:"interval,omitempty"`
	FixSQL            string     `json:"fix_sql,omitempty"`
	FixNotes          []string   `json:"fix_notes"`
	// fixPartitions are the partitions FixSQL creates, for callers that show or run them one by one.
	fixPartitions []partitionDefinition
}

// partitionDefinition is one new partition: its name and its VALUES LESS THAN bound as written in SQL.
type partitionDefinition struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
}

type partitionSnapshotView struct {
	model.DBPartitionSnapshot
	Assessment partitionAssessment `json:"assessment"`
}

func (h *DBMetadataHandler) ListPartitions(w http.ResponseWriter, r *http.Request) {
	connectionID := parsePositiveUint64(r.URL.Query().Get("db_connection_id"))
	items, err := h.repo.ListPartitionSnapshots(r.Context(), connectionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list partition snapshots failed")
		return
	}
	allowedConnections, err := h.allowedObjectSnapshotConnections(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load object scan scope failed")
		return
	}
	options := partitionAssessOptions{
		AlertDays:        model.DefaultDBMetadataPartitionAlertDays,
		SuggestCount:     model.DefaultDBMetadataPartitionSuggestCount,
		SnowflakeEpochMs: model.DefaultDBMetadataSnowflakeEpochMs,
		SnowflakeShift:   model.DefaultDBMetadataSnowflakeShift,
	}
	if settings, err := h.settings.Get(r.Context()); err == nil && settings != nil {
		if settings.DBMetadataPartitionAlertDays > 0 {
			options.AlertDays = settings.DBMetadataPartitionAlertDays
		}
		if settings.DBMetadataPartitionSuggestCount > 0 {
			options.SuggestCount = settings.DBMetadataPartitionSuggestCount
		}
		options.SnowflakeEpochMs = int64(settings.DBMetadataSnowflakeEpochMs)
		options.SnowflakeShift = settings.DBMetadataSnowflakeShift
	}
	allowedIDs := connectionIDSet(allowedConnections)
	now := time.Now().UTC()
	views := make([]partitionSnapshotView, 0, len(items))
	for _, item := range items {
		if _, ok := allowedIDs[item.DBConnectionID]; !ok {
			continue
		}
		views = append(views, partitionSnapshotView{DBPartitionSnapshot: item, Assessment: assessPartitionSnapshot(item, now, options)})
	}
	sortPartitionViews(views)
	jsonOK(w, map[string]any{
		"items":              views,
		"total":              len(views),
		"connection_options": objectSnapshotConnectionOptions(allowedConnections),
		"alert_days":         options.AlertDays,
		"suggest_count":      options.SuggestCount,
	})
}

// sortPartitionViews puts tables that need action first (critical, then warning).
func sortPartitionViews(views []partitionSnapshotView) {
	rank := map[string]int{partitionLevelCritical: 0, partitionLevelWarning: 1, partitionLevelOK: 2, partitionLevelInfo: 3}
	sort.SliceStable(views, func(i, j int) bool {
		if rank[views[i].Assessment.Level] != rank[views[j].Assessment.Level] {
			return rank[views[i].Assessment.Level] < rank[views[j].Assessment.Level]
		}
		if views[i].ConnectionName != views[j].ConnectionName {
			return views[i].ConnectionName < views[j].ConnectionName
		}
		if views[i].DatabaseName != views[j].DatabaseName {
			return views[i].DatabaseName < views[j].DatabaseName
		}
		return views[i].TableName < views[j].TableName
	})
}

// partitionBoundCodec converts a range bound to and from time for time-based partition keys.
type partitionBoundCodec struct {
	parse  func(description string) (time.Time, bool)
	render func(t time.Time) string
}

func timePartitionCodec(snapshot model.DBPartitionSnapshot, options partitionAssessOptions) (partitionBoundCodec, bool) {
	expression := strings.ToLower(strings.TrimSpace(snapshot.PartitionExpression))
	keyType := ""
	if snapshot.KeyColumnType != nil {
		keyType = strings.ToLower(*snapshot.KeyColumnType)
	}
	parseInt := func(description string) (int64, bool) {
		value, err := strconv.ParseInt(strings.TrimSpace(description), 10, 64)
		return value, err == nil
	}
	switch {
	case snapshot.PartitionMethod == "RANGE" && strings.HasPrefix(expression, "to_days("):
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				days, ok := parseInt(d)
				return time.Unix(0, 0).UTC().AddDate(0, 0, int(days-mysqlToDaysUnixEpoch)), ok
			},
			render: func(t time.Time) string { return fmt.Sprintf("TO_DAYS('%s')", t.Format("2006-01-02")) },
		}, true
	case snapshot.PartitionMethod == "RANGE" && strings.HasPrefix(expression, "unix_timestamp("):
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				seconds, err := strconv.ParseFloat(strings.TrimSpace(d), 64)
				return time.Unix(int64(seconds), 0).UTC(), err == nil
			},
			render: func(t time.Time) string {
				return fmt.Sprintf("UNIX_TIMESTAMP('%s')", t.Format("2006-01-02 15:04:05"))
			},
		}, true
	case snapshot.PartitionMethod == "RANGE" && strings.HasPrefix(expression, "to_seconds("):
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				seconds, ok := parseInt(d)
				return time.Unix(seconds-mysqlToSecondsUnixEpoch, 0).UTC(), ok
			},
			render: func(t time.Time) string { return fmt.Sprintf("TO_SECONDS('%s')", t.Format("2006-01-02 15:04:05")) },
		}, true
	case snapshot.PartitionMethod == "RANGE" && strings.HasPrefix(expression, "year("):
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				year, ok := parseInt(d)
				return time.Date(int(year), 1, 1, 0, 0, 0, 0, time.UTC), ok
			},
			render: func(t time.Time) string { return strconv.Itoa(t.Year()) },
		}, true
	case snapshot.PartitionMethod == "RANGE COLUMNS" && partitionKeyIsSingleColumn(expression) && (keyType == "date" || keyType == "datetime" || keyType == "timestamp"):
		layout := "2006-01-02"
		if keyType != "date" {
			layout = "2006-01-02 15:04:05"
		}
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				value := strings.Trim(strings.TrimSpace(d), "'")
				for _, candidate := range []string{"2006-01-02 15:04:05", "2006-01-02"} {
					if parsed, err := time.Parse(candidate, value); err == nil {
						return parsed, true
					}
				}
				return time.Time{}, false
			},
			render: func(t time.Time) string { return "'" + t.Format(layout) + "'" },
		}, true
	case snapshot.PartitionMethod == "RANGE" && strings.HasPrefix(expression, "`") && partitionKeyIsSingleColumn(expression):
		return epochPartitionCodec(snapshot, keyType, options)
	}
	return partitionBoundCodec{}, false
}

// partitionAssessOptions carries the settings that drive the assessment.
type partitionAssessOptions struct {
	AlertDays    int
	SuggestCount int
	// Snowflake IDs embed (unix_ms - epoch) << shift; shift 0 disables Snowflake detection.
	SnowflakeEpochMs int64
	SnowflakeShift   int
	// LeadPartitions: an AUTO_INCREMENT table is due when fewer than this many partitions' worth of ids
	// remain. Zero means one, the inspection's own rule.
	LeadPartitions int
	// Namer names new partitions the way the table already names its own; nil uses the inspection's defaults.
	Namer *partitionNamer
}

// integerTimeEncoding maps an integer partition bound to Unix milliseconds and back.
type integerTimeEncoding struct {
	decode func(value int64) (int64, bool)
	encode func(unixMs int64) int64
}

// epochPartitionCodec recognises a plain integer column holding time: a Unix timestamp in milliseconds or
// seconds (e.g. RANGE(`created_time`) with bounds like 1861891200000), or a Snowflake ID whose high bits are
// milliseconds since the configured epoch (e.g. the history t_order RANGE(`id`) bounds generated as
// (first_of_month_ms - 1600000000000) << 22). To avoid mistaking ID ranges for time, every bound must fall
// in 1971–2200 and all bounds must share the same time of day (midnight in some fixed UTC offset), which
// ID ranges practically never do. Bounds are read in that offset so calendar-month steps and generated
// partition names follow the table's own timezone.
func epochPartitionCodec(snapshot model.DBPartitionSnapshot, keyType string, options partitionAssessOptions) (partitionBoundCodec, bool) {
	switch keyType {
	case "int", "bigint", "mediumint":
	default:
		return partitionBoundCodec{}, false
	}
	values := make([]int64, 0, len(snapshot.Partitions))
	for _, partition := range snapshot.Partitions {
		description := strings.TrimSpace(partition.Description)
		if strings.EqualFold(description, "MAXVALUE") {
			continue
		}
		value, err := strconv.ParseInt(description, 10, 64)
		if err != nil {
			return partitionBoundCodec{}, false
		}
		values = append(values, value)
	}
	if len(values) < 2 {
		return partitionBoundCodec{}, false
	}
	encodings := []integerTimeEncoding{
		{ // milliseconds
			decode: func(v int64) (int64, bool) { return v, v%1000 == 0 },
			encode: func(ms int64) int64 { return ms },
		},
		{ // seconds
			decode: func(v int64) (int64, bool) { return v * 1000, v >= 0 && v <= math.MaxInt64/1000 },
			encode: func(ms int64) int64 { return ms / 1000 },
		},
	}
	if shift := options.SnowflakeShift; shift > 0 && shift < 63 {
		epoch := options.SnowflakeEpochMs
		mask := int64(1)<<shift - 1
		encodings = append(encodings, integerTimeEncoding{
			decode: func(v int64) (int64, bool) { return epoch + v>>shift, v >= 0 && v&mask == 0 },
			encode: func(ms int64) int64 { return (ms - epoch) << shift },
		})
	}
	// The lower bound separates seconds from milliseconds: milliseconds are tried first, and a seconds
	// value read as milliseconds lands before mid-February 1970, so it must be rejected here to fall
	// through to the seconds encoding. Do not move it earlier than 1971.
	minTime := time.Date(1971, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime := time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, encoding := range encodings {
		timeOfDay := time.Duration(-1)
		matched := true
		for _, value := range values {
			ms, ok := encoding.decode(value)
			if !ok {
				matched = false
				break
			}
			t := time.UnixMilli(ms).UTC()
			if t.Before(minTime) || !t.Before(maxTime) {
				matched = false
				break
			}
			tod := t.Sub(t.Truncate(24 * time.Hour))
			if timeOfDay >= 0 && tod != timeOfDay {
				matched = false
				break
			}
			timeOfDay = tod
		}
		if !matched {
			continue
		}
		// Midnight in the zone whose offset makes this time of day 00:00 (e.g. 16:00 UTC -> UTC+8).
		offset := (24*time.Hour - timeOfDay) % (24 * time.Hour)
		zone := time.FixedZone(fmt.Sprintf("UTC%+d", int(offset.Hours())), int(offset.Seconds()))
		current := encoding
		return partitionBoundCodec{
			parse: func(d string) (time.Time, bool) {
				value, err := strconv.ParseInt(strings.TrimSpace(d), 10, 64)
				if err != nil {
					return time.Time{}, false
				}
				ms, ok := current.decode(value)
				return time.UnixMilli(ms).In(zone), ok
			},
			render: func(t time.Time) string { return strconv.FormatInt(current.encode(t.UnixMilli()), 10) },
		}, true
	}
	return partitionBoundCodec{}, false
}

func partitionKeyIsSingleColumn(expression string) bool {
	return strings.Count(expression, "`") == 2 && !strings.Contains(expression, ",")
}

func assessPartitionSnapshot(snapshot model.DBPartitionSnapshot, now time.Time, options partitionAssessOptions) partitionAssessment {
	alertDays, suggestCount := options.AlertDays, options.SuggestCount
	assessment := partitionAssessment{Level: partitionLevelInfo, Kind: partitionKindNotRange, Reasons: []string{}, FixNotes: []string{}}
	if snapshot.PartitionMethod != "RANGE" && snapshot.PartitionMethod != "RANGE COLUMNS" {
		return assessment
	}
	bounded := make([]model.DBPartitionInfo, 0, len(snapshot.Partitions))
	for _, partition := range snapshot.Partitions {
		if strings.EqualFold(strings.TrimSpace(partition.Description), "MAXVALUE") {
			assessment.HasMaxValue = true
			assessment.MaxValuePartition = partition.Name
			assessment.MaxValueRows = partition.Rows
			continue
		}
		bounded = append(bounded, partition)
	}
	assessment.Kind = partitionKindUnsupported
	assessment.Level = partitionLevelOK
	if assessment.MaxValueRows > 0 {
		assessment.Level = partitionLevelCritical
		assessment.Reasons = append(assessment.Reasons, partitionReasonMaxValueHasRows)
	}
	if len(bounded) == 0 {
		return assessment
	}
	last := bounded[len(bounded)-1]
	assessment.LastBound = last.Description
	var previous *model.DBPartitionInfo
	if len(bounded) > 1 {
		previous = &bounded[len(bounded)-2]
	}

	if codec, ok := timePartitionCodec(snapshot, options); ok {
		assessTimePartition(&assessment, snapshot, codec, last, previous, now, alertDays, suggestCount, options.Namer)
		return assessment
	}
	lastValue, err := strconv.ParseInt(strings.TrimSpace(last.Description), 10, 64)
	if err != nil || snapshot.PartitionMethod != "RANGE" {
		return assessment
	}
	step := lastValue
	if previous != nil {
		if previousValue, err := strconv.ParseInt(strings.TrimSpace(previous.Description), 10, 64); err == nil && lastValue > previousValue {
			step = lastValue - previousValue
		}
	}
	if snapshot.KeyColumnAutoIncrement && snapshot.AutoIncrementValue != nil && *snapshot.AutoIncrementValue <= math.MaxInt64 {
		assessment.Kind = partitionKindAutoIncrement
		current := *snapshot.AutoIncrementValue
		remaining := lastValue - int64(current)
		assessment.CurrentValue = &current
		assessment.RemainingValues = &remaining
		switch {
		case remaining <= 0 && !assessment.HasMaxValue:
			assessment.Level = partitionLevelCritical
			assessment.Reasons = append(assessment.Reasons, partitionReasonAutoIncrementPassed)
		case remaining < step*int64(max(options.LeadPartitions, 1)):
			assessment.Level = partitionLevelCritical
			assessment.Reasons = append(assessment.Reasons, partitionReasonAutoIncrementNearBound)
		}
	} else {
		assessment.Kind = partitionKindNumeric
		if last.Rows > 0 && assessment.Level != partitionLevelCritical {
			assessment.Level = partitionLevelWarning
			assessment.Reasons = append(assessment.Reasons, partitionReasonLastPartitionHasRows)
		}
	}
	assessment.Interval = strconv.FormatInt(step, 10)
	if assessment.Level == partitionLevelOK {
		return assessment
	}
	minimum := lastValue
	if assessment.CurrentValue != nil && int64(*assessment.CurrentValue) > minimum {
		minimum = int64(*assessment.CurrentValue)
	}
	bounds := []string{}
	names := []string{}
	for value := lastValue + step; len(bounds) < maxGeneratedPartitions && (len(bounds) < suggestCount || value-step <= minimum); value += step {
		bounds = append(bounds, strconv.FormatInt(value, 10))
		if options.Namer != nil && options.Namer.value != nil {
			names = append(names, options.Namer.value(value-step, value, len(names)))
		} else {
			names = append(names, "p"+strconv.FormatInt(value, 10))
		}
	}
	finishPartitionFix(&assessment, snapshot, names, bounds)
	if previous == nil {
		assessment.FixNotes = append(assessment.FixNotes, partitionNoteSingleBoundGuess)
	}
	return assessment
}

func assessTimePartition(assessment *partitionAssessment, snapshot model.DBPartitionSnapshot, codec partitionBoundCodec, last model.DBPartitionInfo, previous *model.DBPartitionInfo, now time.Time, alertDays, suggestCount int, namer *partitionNamer) {
	lastAt, ok := codec.parse(last.Description)
	if !ok {
		return
	}
	assessment.Kind = partitionKindTime
	assessment.LastBoundAt = &lastAt
	remaining := int(math.Floor(lastAt.Sub(now).Hours() / 24))
	assessment.RemainingDays = &remaining
	switch {
	case !lastAt.After(now) && !assessment.HasMaxValue:
		assessment.Level = partitionLevelCritical
		assessment.Reasons = append(assessment.Reasons, partitionReasonBoundPassed)
	case remaining < alertDays:
		assessment.Level = partitionLevelCritical
		assessment.Reasons = append(assessment.Reasons, partitionReasonBoundSoon)
	}

	// Step: whole months/years when the last two bounds are calendar-aligned, else a fixed duration.
	var previousAt time.Time
	hasPrevious := false
	if previous != nil {
		previousAt, hasPrevious = codec.parse(previous.Description)
		hasPrevious = hasPrevious && lastAt.After(previousAt)
	}
	months := 1
	var duration time.Duration
	if hasPrevious {
		months = 0
		for candidate := 1; candidate <= 12; candidate++ {
			if previousAt.AddDate(0, candidate, 0).Equal(lastAt) {
				months = candidate
				break
			}
		}
		if months == 0 {
			duration = lastAt.Sub(previousAt)
		}
	}
	next := func(t time.Time) time.Time {
		if months > 0 {
			return t.AddDate(0, months, 0)
		}
		return t.Add(duration)
	}
	nameLayout := "20060102"
	switch {
	case months == 12:
		nameLayout = "2006"
		assessment.Interval = "1y"
	case months > 0:
		nameLayout = "200601"
		assessment.Interval = fmt.Sprintf("%dmo", months)
	default:
		assessment.Interval = fmt.Sprintf("%dd", int(duration.Hours()/24))
	}
	if assessment.Level == partitionLevelOK {
		return
	}
	bounds, names := []string{}, []string{}
	start := lastAt
	for len(bounds) < maxGeneratedPartitions {
		end := next(start)
		if !end.After(start) {
			break
		}
		bounds = append(bounds, codec.render(end))
		if namer != nil && namer.time != nil {
			names = append(names, namer.time(start, end))
		} else {
			// Named after the period the partition holds (its lower bound).
			names = append(names, "p"+start.Format(nameLayout))
		}
		start = end
		if len(bounds) >= suggestCount && start.After(now) {
			break
		}
	}
	finishPartitionFix(assessment, snapshot, names, bounds)
	if !hasPrevious {
		assessment.FixNotes = append(assessment.FixNotes, partitionNoteSingleBoundGuess)
	}
}

// finishPartitionFix renders ADD PARTITION, or REORGANIZE of the MAXVALUE partition when one exists.
func finishPartitionFix(assessment *partitionAssessment, snapshot model.DBPartitionSnapshot, names, bounds []string) {
	if len(bounds) == 0 {
		return
	}
	existing := map[string]struct{}{}
	for _, partition := range snapshot.Partitions {
		existing[strings.ToLower(partition.Name)] = struct{}{}
	}
	columns := snapshot.PartitionMethod == "RANGE COLUMNS"
	definitions := make([]string, 0, len(bounds)+1)
	for i, bound := range bounds {
		name := names[i]
		for suffix := 1; ; suffix++ {
			if _, taken := existing[strings.ToLower(name)]; !taken {
				break
			}
			name = fmt.Sprintf("%s_%d", names[i], suffix)
		}
		existing[strings.ToLower(name)] = struct{}{}
		assessment.fixPartitions = append(assessment.fixPartitions, partitionDefinition{Name: name, Bound: bound})
		definitions = append(definitions, fmt.Sprintf("  PARTITION %s VALUES LESS THAN (%s)", quoteMySQLIdentifier(name), bound))
	}
	table := quoteMySQLIdentifier(snapshot.DatabaseName) + "." + quoteMySQLIdentifier(snapshot.TableName)
	if assessment.HasMaxValue {
		maxValue := "MAXVALUE"
		if columns {
			maxValue = "(MAXVALUE)"
		}
		definitions = append(definitions, fmt.Sprintf("  PARTITION %s VALUES LESS THAN %s", quoteMySQLIdentifier(assessment.MaxValuePartition), maxValue))
		assessment.FixSQL = fmt.Sprintf("ALTER TABLE %s REORGANIZE PARTITION %s INTO (\n%s\n);", table, quoteMySQLIdentifier(assessment.MaxValuePartition), strings.Join(definitions, ",\n"))
		if assessment.MaxValueRows > 0 {
			assessment.FixNotes = append(assessment.FixNotes, partitionNoteReorganizeMoves)
		}
	} else {
		assessment.FixSQL = fmt.Sprintf("ALTER TABLE %s ADD PARTITION (\n%s\n);", table, strings.Join(definitions, ",\n"))
	}
	assessment.FixNotes = append(assessment.FixNotes, partitionNoteRenameToConvention, partitionNoteUseDDLTicket)
}
