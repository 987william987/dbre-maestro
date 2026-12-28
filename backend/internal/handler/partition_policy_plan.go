package handler

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// A partition policy decides from the table as it is right now. This file holds that decision: whether new
// partitions are due, which ALTER TABLE creates them, and the cases where the platform must not act on its own.

const (
	partitionPolicyActionNone    = "none"
	partitionPolicyActionCreate  = "create"
	partitionPolicyActionBlocked = "blocked"

	partitionPolicyStatementAdd        = "add"
	partitionPolicyStatementReorganize = "reorganize"

	// Why the platform will not maintain a table. The UI translates these and says what to do.
	partitionPolicyBlockTableMissing     = "table_missing"
	partitionPolicyBlockNotRange         = "not_range"
	partitionPolicyBlockUnsupportedKey   = "unsupported_key"
	partitionPolicyBlockSubpartitioned   = "subpartitioned"
	partitionPolicyBlockIntervalUnknown  = "interval_unknown"
	partitionPolicyBlockMaxValueHasRows  = "maxvalue_has_rows"
	partitionPolicyBlockConnectionGone   = "connection_deleted"
	partitionPolicyBlockNothingGenerated = "nothing_generated"
)

type partitionPolicyDecision struct {
	Action string `json:"action"`
	// Kind is how the table is partitioned: "time" or "auto_increment" when the platform can maintain it.
	Kind       string `json:"kind"`
	ReasonCode string `json:"reason_code,omitempty"`
	// Statement is "add" (ADD PARTITION) or "reorganize" (split the empty MAXVALUE partition).
	Statement         string                `json:"statement,omitempty"`
	SQL               string                `json:"sql,omitempty"`
	Partitions        []partitionDefinition `json:"partitions"`
	Interval          string                `json:"interval,omitempty"`
	LastBound         string                `json:"last_bound,omitempty"`
	LastBoundAt       *time.Time            `json:"last_bound_at,omitempty"`
	RemainingDays     *int                  `json:"remaining_days,omitempty"`
	CurrentValue      *uint64               `json:"current_value,omitempty"`
	RemainingValues   *int64                `json:"remaining_values,omitempty"`
	HasMaxValue       bool                  `json:"has_maxvalue"`
	MaxValuePartition string                `json:"maxvalue_partition,omitempty"`
	// NameInferred is false when the new names could not be derived from the table's existing partition
	// names and the platform's default naming was used instead.
	NameInferred bool `json:"name_inferred"`
}

// decidePartitionPolicy says what a policy would do to the table right now. snapshot is nil when the table
// is missing or not partitioned. options carries the Snowflake settings; its lead and count come from policy.
func decidePartitionPolicy(snapshot *model.DBPartitionSnapshot, policy model.PartitionPolicy, now time.Time, options partitionAssessOptions) partitionPolicyDecision {
	decision := partitionPolicyDecision{Action: partitionPolicyActionBlocked, Partitions: []partitionDefinition{}}
	if snapshot == nil {
		decision.ReasonCode = partitionPolicyBlockTableMissing
		return decision
	}
	if snapshot.PartitionMethod != "RANGE" && snapshot.PartitionMethod != "RANGE COLUMNS" {
		decision.Kind, decision.ReasonCode = partitionKindNotRange, partitionPolicyBlockNotRange
		return decision
	}
	if snapshot.SubpartitionMethod != nil && *snapshot.SubpartitionMethod != "" {
		decision.ReasonCode = partitionPolicyBlockSubpartitioned
		return decision
	}
	namer := inferPartitionNamer(*snapshot, options)
	options.AlertDays, options.LeadPartitions, options.SuggestCount, options.Namer = policy.LeadValue, policy.LeadValue, policy.CreateCount, &namer
	assessment := assessPartitionSnapshot(*snapshot, now, options)

	decision.Kind = assessment.Kind
	decision.Interval, decision.LastBound, decision.LastBoundAt = assessment.Interval, assessment.LastBound, assessment.LastBoundAt
	decision.RemainingDays, decision.CurrentValue, decision.RemainingValues = assessment.RemainingDays, assessment.CurrentValue, assessment.RemainingValues
	decision.HasMaxValue, decision.MaxValuePartition = assessment.HasMaxValue, assessment.MaxValuePartition
	decision.NameInferred = namer.inferred

	if assessment.Kind != partitionKindTime && assessment.Kind != partitionKindAutoIncrement {
		decision.ReasonCode = partitionPolicyBlockUnsupportedKey
		return decision
	}
	// Rows in MAXVALUE mean data is already past the last bound. Splitting it now moves those rows (a table
	// rewrite on a big table) and where the new bounds belong is a person's call.
	if assessment.MaxValueRows > 0 {
		decision.ReasonCode = partitionPolicyBlockMaxValueHasRows
		return decision
	}
	// One bound gives no interval: the width of the next partition would be a guess.
	if len(boundedPartitions(*snapshot)) < 2 {
		decision.ReasonCode = partitionPolicyBlockIntervalUnknown
		return decision
	}
	if assessment.Level == partitionLevelOK {
		decision.Action = partitionPolicyActionNone
		return decision
	}
	if assessment.FixSQL == "" || len(assessment.fixPartitions) == 0 {
		decision.ReasonCode = partitionPolicyBlockNothingGenerated
		return decision
	}
	decision.Action = partitionPolicyActionCreate
	decision.ReasonCode = strings.Join(assessment.Reasons, ",")
	decision.SQL = strings.TrimSuffix(strings.TrimSpace(assessment.FixSQL), ";")
	decision.Partitions = assessment.fixPartitions
	decision.Statement = partitionPolicyStatementAdd
	if assessment.HasMaxValue {
		decision.Statement = partitionPolicyStatementReorganize
	}
	return decision
}

func boundedPartitions(snapshot model.DBPartitionSnapshot) []model.DBPartitionInfo {
	bounded := make([]model.DBPartitionInfo, 0, len(snapshot.Partitions))
	for _, partition := range snapshot.Partitions {
		if !strings.EqualFold(strings.TrimSpace(partition.Description), "MAXVALUE") {
			bounded = append(bounded, partition)
		}
	}
	return bounded
}

// partitionNamer names new partitions. time gets the period a partition holds (its lower and upper bound);
// value gets the lower and upper bound of a numeric partition and how many new ones precede it.
type partitionNamer struct {
	time     func(start, end time.Time) string
	value    func(lower, upper int64, index int) string
	inferred bool
}

// Date layouts a partition name may end with, longest first so "p202612" reads as year+month, not "2612".
var partitionNameDateLayouts = []string{"2006_01_02", "2006-01-02", "20060102", "2006_01", "2006-01", "200601", "060102", "0601", "2006"}

var partitionNameTrailingNumber = regexp.MustCompile(`^(.*?)(\d+)$`)

// inferPartitionNamer works out how the table names its partitions from the last ones it has, so new ones
// continue the series (p202612 → p202701) instead of following a platform default the table does not use.
// It checks up to three existing partitions and accepts a rule only when it reproduces every one of them.
func inferPartitionNamer(snapshot model.DBPartitionSnapshot, options partitionAssessOptions) partitionNamer {
	bounded := boundedPartitions(snapshot)
	if len(bounded) < 2 {
		return partitionNamer{}
	}
	samples := bounded[max(len(bounded)-4, 0):]

	if codec, ok := timePartitionCodec(snapshot, options); ok {
		type sample struct {
			name       string
			start, end time.Time
		}
		parsed := make([]sample, 0, len(samples))
		for index := 1; index < len(samples); index++ {
			start, okStart := codec.parse(samples[index-1].Description)
			end, okEnd := codec.parse(samples[index].Description)
			if okStart && okEnd {
				parsed = append(parsed, sample{samples[index].Name, start, end})
			}
		}
		if len(parsed) == 0 {
			return partitionNamer{}
		}
		for _, useEnd := range []bool{false, true} {
			for _, layout := range partitionNameDateLayouts {
				basis := func(s sample) time.Time {
					if useEnd {
						return s.end
					}
					return s.start
				}
				first := basis(parsed[0]).Format(layout)
				if !strings.HasSuffix(parsed[0].name, first) {
					continue
				}
				prefix := strings.TrimSuffix(parsed[0].name, first)
				matches := true
				for _, s := range parsed[1:] {
					if s.name != prefix+basis(s).Format(layout) {
						matches = false
						break
					}
				}
				if matches {
					return partitionNamer{inferred: true, time: func(start, end time.Time) string {
						if useEnd {
							return prefix + end.Format(layout)
						}
						return prefix + start.Format(layout)
					}}
				}
			}
		}
		return partitionNamer{}
	}

	type sample struct {
		name         string
		lower, upper int64
	}
	parsed := make([]sample, 0, len(samples))
	for index := 1; index < len(samples); index++ {
		lower, errLower := strconv.ParseInt(strings.TrimSpace(samples[index-1].Description), 10, 64)
		upper, errUpper := strconv.ParseInt(strings.TrimSpace(samples[index].Description), 10, 64)
		if errLower == nil && errUpper == nil {
			parsed = append(parsed, sample{samples[index].Name, lower, upper})
		}
	}
	if len(parsed) == 0 {
		return partitionNamer{}
	}
	for _, useUpper := range []bool{true, false} {
		value := func(s sample) string {
			if useUpper {
				return strconv.FormatInt(s.upper, 10)
			}
			return strconv.FormatInt(s.lower, 10)
		}
		if !strings.HasSuffix(parsed[0].name, value(parsed[0])) {
			continue
		}
		prefix := strings.TrimSuffix(parsed[0].name, value(parsed[0]))
		matches := true
		for _, s := range parsed[1:] {
			if s.name != prefix+value(s) {
				matches = false
				break
			}
		}
		if matches {
			return partitionNamer{inferred: true, value: func(lower, upper int64, _ int) string {
				if useUpper {
					return prefix + strconv.FormatInt(upper, 10)
				}
				return prefix + strconv.FormatInt(lower, 10)
			}}
		}
	}
	// A running number: p7, p8, p9 → p10. Needs two names in a row to see the step of one.
	if len(parsed) >= 2 {
		last := partitionNameTrailingNumber.FindStringSubmatch(parsed[len(parsed)-1].name)
		previous := partitionNameTrailingNumber.FindStringSubmatch(parsed[len(parsed)-2].name)
		if last != nil && previous != nil && last[1] == previous[1] {
			lastNumber, errLast := strconv.ParseInt(last[2], 10, 64)
			previousNumber, errPrevious := strconv.ParseInt(previous[2], 10, 64)
			if errLast == nil && errPrevious == nil && lastNumber == previousNumber+1 {
				width := len(last[2])
				if !strings.HasPrefix(last[2], "0") {
					width = 0
				}
				return partitionNamer{inferred: true, value: func(_, _ int64, index int) string {
					number := strconv.FormatInt(lastNumber+int64(index)+1, 10)
					for len(number) < width {
						number = "0" + number
					}
					return last[1] + number
				}}
			}
		}
	}
	return partitionNamer{}
}
