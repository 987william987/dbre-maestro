package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// The retention part of a partition policy: which partitions are older than what the policy keeps, and the
// DROP PARTITION that removes them. Only partitions whose whole range lies in the past are ever candidates;
// the partition being written to, the ones ahead of it, and MAXVALUE are never dropped.

const (
	partitionRetentionActionOff     = "off"
	partitionRetentionActionNone    = "none"
	partitionRetentionActionDrop    = "drop"
	partitionRetentionActionBlocked = "blocked"

	// Keeping "N days" needs bounds that are points in time.
	partitionRetentionBlockDaysNeedTime = "retention_days_needs_time_key"
	// The DBA confirmed a list that is no longer what the table would lose.
	partitionRetentionExpiredSetChanged = "expired_set_changed"
)

type partitionRetentionItem struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
	// Rows is MySQL's estimate (information_schema), shown so the DBA sees roughly how much goes.
	Rows int64 `json:"rows"`
}

type partitionRetentionDecision struct {
	Action     string                   `json:"action"`
	ReasonCode string                   `json:"reason_code,omitempty"`
	SQL        string                   `json:"sql,omitempty"`
	Partitions []partitionRetentionItem `json:"partitions"`
	// Closed is how many partitions lie wholly in the past; Kept how many of those stay.
	Closed int `json:"closed"`
	Kept   int `json:"kept"`
	// Next is the partition that passes the retention next, so the DBA sees when the rule bites.
	Next *partitionRetentionNext `json:"next,omitempty"`
}

type partitionRetentionNext struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
	// At is when it passes the retention, when that is a point in time already known.
	At *time.Time `json:"at,omitempty"`
	// AtID is the AUTO_INCREMENT value at which it does, for a table partitioned by id.
	AtID string `json:"at_id,omitempty"`
}

func (d partitionRetentionDecision) names() []string {
	names := make([]string, 0, len(d.Partitions))
	for _, partition := range d.Partitions {
		names = append(names, partition.Name)
	}
	return names
}

// decidePartitionRetention says which partitions the policy would drop right now.
func decidePartitionRetention(snapshot *model.DBPartitionSnapshot, policy model.PartitionPolicy, now time.Time, options partitionAssessOptions) partitionRetentionDecision {
	decision := partitionRetentionDecision{Action: partitionRetentionActionOff, Partitions: []partitionRetentionItem{}}
	if policy.RetentionMode != model.PartitionRetentionDrop {
		return decision
	}
	decision.Action = partitionRetentionActionBlocked
	if snapshot == nil {
		decision.ReasonCode = partitionPolicyBlockTableMissing
		return decision
	}
	if snapshot.PartitionMethod != "RANGE" && snapshot.PartitionMethod != "RANGE COLUMNS" {
		decision.ReasonCode = partitionPolicyBlockNotRange
		return decision
	}
	if snapshot.SubpartitionMethod != nil && *snapshot.SubpartitionMethod != "" {
		decision.ReasonCode = partitionPolicyBlockSubpartitioned
		return decision
	}
	bounded := boundedPartitions(*snapshot)
	// closed counts the leading partitions whose upper bound has been passed: nothing is written to them any more.
	closed := 0
	// expiredByAge counts the leading partitions older than the retention, when it is given in days.
	expiredByAge := 0
	// uppers are the bounds as points in time, for a time-partitioned table.
	var uppers []time.Time
	switch assessPartitionSnapshot(*snapshot, now, options).Kind {
	case partitionKindTime:
		codec, ok := timePartitionCodec(*snapshot, options)
		if !ok {
			decision.ReasonCode = partitionPolicyBlockUnsupportedKey
			return decision
		}
		cutoff := now.AddDate(0, 0, -policy.RetentionValue)
		for _, partition := range bounded {
			upper, ok := codec.parse(partition.Description)
			if !ok {
				decision.ReasonCode = partitionPolicyBlockUnsupportedKey
				return decision
			}
			uppers = append(uppers, upper)
			if upper.After(now) || closed != len(uppers)-1 {
				continue
			}
			closed++
			if !upper.After(cutoff) && expiredByAge == closed-1 {
				expiredByAge++
			}
		}
	case partitionKindAutoIncrement:
		if policy.RetentionUnit == model.PartitionRetentionUnitDays {
			decision.ReasonCode = partitionRetentionBlockDaysNeedTime
			return decision
		}
		for _, partition := range bounded {
			upper, err := strconv.ParseUint(strings.TrimSpace(partition.Description), 10, 64)
			// AUTO_INCREMENT is the next id to hand out: at or past the bound, every id of the partition is used.
			if err != nil || snapshot.AutoIncrementValue == nil || *snapshot.AutoIncrementValue < upper {
				break
			}
			closed++
		}
	default:
		decision.ReasonCode = partitionPolicyBlockUnsupportedKey
		return decision
	}

	expired := expiredByAge
	if policy.RetentionUnit == model.PartitionRetentionUnitPartitions {
		expired = max(closed-policy.RetentionValue, 0)
	}
	// A table must keep a partition, and its newest one is never the platform's to drop.
	expired = min(expired, len(snapshot.Partitions)-1)
	decision.Closed, decision.Kept = closed, closed-max(expired, 0)
	// The first partition that stays is the next to go, unless it is the table's newest (never dropped).
	if next := max(expired, 0); next < len(bounded) && next < len(snapshot.Partitions)-1 {
		decision.Next = &partitionRetentionNext{Name: bounded[next].Name, Bound: bounded[next].Description}
		if policy.RetentionUnit == model.PartitionRetentionUnitDays {
			at := uppers[next].AddDate(0, 0, policy.RetentionValue)
			decision.Next.At = &at
		} else if closing := next + policy.RetentionValue; closing < len(bounded) {
			// It goes once RetentionValue newer partitions have closed: when the bound of that one is passed.
			if uppers != nil {
				decision.Next.At = &uppers[closing]
			} else {
				decision.Next.AtID = strings.TrimSpace(bounded[closing].Description)
			}
		}
	}
	if expired <= 0 {
		decision.Action = partitionRetentionActionNone
		return decision
	}
	quoted := make([]string, 0, expired)
	for _, partition := range bounded[:expired] {
		decision.Partitions = append(decision.Partitions, partitionRetentionItem{Name: partition.Name, Bound: partition.Description, Rows: partition.Rows})
		quoted = append(quoted, quoteMySQLIdentifier(partition.Name))
	}
	decision.Action = partitionRetentionActionDrop
	decision.SQL = fmt.Sprintf("ALTER TABLE %s.%s DROP PARTITION %s", quoteMySQLIdentifier(policy.DatabaseName), quoteMySQLIdentifier(policy.TableName), strings.Join(quoted, ", "))
	return decision
}
