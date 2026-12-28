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
	// Exchange: the database for the archive tables is missing, or a table already has the name an archive
	// table would get while the partition still holds rows, or that name is longer than MySQL allows.
	partitionRetentionBlockArchiveDatabaseMissing = "archive_database_missing"
	partitionRetentionBlockArchiveTableExists     = "archive_table_exists"
	partitionRetentionBlockArchiveNameTooLong     = "archive_name_too_long"
	// MySQL 8.0 refuses EXCHANGE PARTITION (error 1731) on a table that has had an INSTANT column change
	// (ADD or DROP COLUMN) until the whole table is rebuilt. Rebuilding one partition is not enough.
	partitionRetentionBlockInstantColumns = "instant_ddl_blocks_exchange"
	mysqlErrorNonMatchingAttribute        = 1731

	mysqlIdentifierMaxLength = 64
)

// partitionArchiveState is what the target says about one partition that is to be exchanged out.
type partitionArchiveState struct {
	// TableExists: a table with the archive table's name is already there.
	TableExists bool
	// PartitionEmpty: the partition holds no rows (looked at, not estimated).
	PartitionEmpty bool
}

// partitionArchiveSurvey is what the target holds that an exchange depends on.
type partitionArchiveSurvey struct {
	DatabaseExists bool
	States         map[string]partitionArchiveState
	// InstantColumns: the table carries INSTANT column changes, so MySQL would refuse the exchange.
	InstantColumns bool
}

// partitionRetentionStep is the work for one partition, statement by statement.
type partitionRetentionStep struct {
	partition  string
	statements []string
	// createsArchive: the first statement creates the archive table, which is dropped again (still empty) if
	// a later statement fails before the exchange.
	createsArchive bool
	archiveTable   string
}

type partitionRetentionItem struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
	// Rows is MySQL's estimate (information_schema), shown so the DBA sees roughly how much goes.
	Rows int64 `json:"rows"`
	// ArchiveTable is the table the partition is exchanged into, for an exchange.
	ArchiveTable string `json:"archive_table,omitempty"`
	// Resumes: an earlier exchange already moved this partition's rows; only the empty partition is left to remove.
	Resumes bool `json:"resumes,omitempty"`
}

type partitionRetentionDecision struct {
	Action string `json:"action"`
	// Mode is "drop" or "exchange".
	Mode            string `json:"mode,omitempty"`
	ArchiveDatabase string `json:"archive_database,omitempty"`
	// Detail names what a blocked reason is about (the tables that are in the way).
	Detail     string                   `json:"detail,omitempty"`
	ReasonCode string                   `json:"reason_code,omitempty"`
	SQL        string                   `json:"sql,omitempty"`
	Partitions []partitionRetentionItem `json:"partitions"`
	// Closed is how many partitions lie wholly in the past; Kept how many of those stay.
	Closed int `json:"closed"`
	Kept   int `json:"kept"`
	// Next is the partition that passes the retention next, so the DBA sees when the rule bites.
	Next *partitionRetentionNext `json:"next,omitempty"`
	// steps is the exchange, one partition after the other; nil for a plain drop (SQL is the one statement).
	steps []partitionRetentionStep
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
	if policy.RetentionMode != model.PartitionRetentionDrop && policy.RetentionMode != model.PartitionRetentionExchange {
		return decision
	}
	decision.Action, decision.Mode = partitionRetentionActionBlocked, policy.RetentionMode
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
	if policy.RetentionMode == model.PartitionRetentionExchange {
		decision.ArchiveDatabase = partitionArchiveDatabase(policy)
		for index := range decision.Partitions {
			decision.Partitions[index].ArchiveTable = policy.TableName + "_" + decision.Partitions[index].Name
			if len(decision.Partitions[index].ArchiveTable) > mysqlIdentifierMaxLength {
				decision.Action, decision.ReasonCode, decision.Detail = partitionRetentionActionBlocked, partitionRetentionBlockArchiveNameTooLong, decision.Partitions[index].ArchiveTable
				return decision
			}
		}
		// The statements depend on what is already on the target; planPartitionExchange writes them.
		return decision
	}
	decision.SQL = fmt.Sprintf("ALTER TABLE %s.%s DROP PARTITION %s", quoteMySQLIdentifier(policy.DatabaseName), quoteMySQLIdentifier(policy.TableName), strings.Join(quoted, ", "))
	return decision
}

func partitionArchiveDatabase(policy model.PartitionPolicy) string {
	if policy.ArchiveDatabase != "" {
		return policy.ArchiveDatabase
	}
	return policy.DatabaseName
}

// planPartitionExchange turns "these partitions are past the retention" into the statements that exchange
// each one out, given what the target already holds. Per partition:
//
//	CREATE TABLE archive LIKE source      an empty copy of the table's structure
//	ALTER TABLE archive REMOVE PARTITIONING
//	ALTER TABLE source EXCHANGE PARTITION p WITH TABLE archive   swaps the two: metadata only, no rows move
//	ALTER TABLE source DROP PARTITION p   the partition is empty now
//
// A table already carrying the archive name stops everything while the partition still has rows: the
// platform will not guess whose table that is. With the partition empty, an earlier run got as far as the
// exchange and only the last statement is left.
func planPartitionExchange(decision partitionRetentionDecision, policy model.PartitionPolicy, survey partitionArchiveSurvey) partitionRetentionDecision {
	databaseExists, states := survey.DatabaseExists, survey.States
	if decision.Action != partitionRetentionActionDrop || decision.Mode != model.PartitionRetentionExchange {
		return decision
	}
	if !databaseExists {
		decision.Action, decision.ReasonCode, decision.Detail = partitionRetentionActionBlocked, partitionRetentionBlockArchiveDatabaseMissing, decision.ArchiveDatabase
		return decision
	}
	source := quoteMySQLIdentifier(policy.DatabaseName) + "." + quoteMySQLIdentifier(policy.TableName)
	inTheWay := []string{}
	statements := []string{}
	for index := range decision.Partitions {
		partition := &decision.Partitions[index]
		archive := quoteMySQLIdentifier(decision.ArchiveDatabase) + "." + quoteMySQLIdentifier(partition.ArchiveTable)
		dropPartition := fmt.Sprintf("ALTER TABLE %s DROP PARTITION %s", source, quoteMySQLIdentifier(partition.Name))
		step := partitionRetentionStep{partition: partition.Name, archiveTable: archive}
		state := states[partition.Name]
		switch {
		case state.TableExists && !state.PartitionEmpty:
			inTheWay = append(inTheWay, decision.ArchiveDatabase+"."+partition.ArchiveTable)
			continue
		case state.TableExists:
			partition.Resumes = true
			step.statements = []string{dropPartition}
		default:
			step.createsArchive = true
			step.statements = []string{
				fmt.Sprintf("CREATE TABLE %s LIKE %s", archive, source),
				fmt.Sprintf("ALTER TABLE %s REMOVE PARTITIONING", archive),
				fmt.Sprintf("ALTER TABLE %s EXCHANGE PARTITION %s WITH TABLE %s", source, quoteMySQLIdentifier(partition.Name), archive),
				dropPartition,
			}
		}
		decision.steps = append(decision.steps, step)
		statements = append(statements, step.statements...)
	}
	// Only an exchange itself trips over INSTANT columns; removing a partition an earlier run emptied does not.
	if survey.InstantColumns && len(inTheWay) == 0 {
		for _, step := range decision.steps {
			if step.createsArchive {
				decision.Action, decision.ReasonCode, decision.steps = partitionRetentionActionBlocked, partitionRetentionBlockInstantColumns, nil
				return decision
			}
		}
	}
	if len(inTheWay) > 0 {
		decision.Action, decision.ReasonCode, decision.Detail, decision.steps = partitionRetentionActionBlocked, partitionRetentionBlockArchiveTableExists, strings.Join(inTheWay, ", "), nil
		return decision
	}
	decision.SQL = strings.Join(statements, ";\n")
	return decision
}
