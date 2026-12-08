package model

import (
	"encoding/json"
	"fmt"
	"time"
)

// NullableJSON is a JSON column that may be NULL; a NULL value is omitted from API responses.
type NullableJSON json.RawMessage

func (j *NullableJSON) Scan(value any) error {
	switch v := value.(type) {
	case nil:
		*j = nil
	case []byte:
		*j = append((*j)[:0], v...)
	case string:
		*j = NullableJSON(v)
	default:
		return fmt.Errorf("unsupported JSON column type %T", value)
	}
	return nil
}

func (j NullableJSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *NullableJSON) UnmarshalJSON(data []byte) error {
	*j = append((*j)[:0], data...)
	return nil
}

const (
	TicketExecutionPlanSourceSuggested = "suggested"
	TicketExecutionPlanSourceManual    = "manual"
)

// TicketExecutionPlan is the way one DDL statement of a ticket is going to run. Whole-ticket execution
// follows it; a NULL ConfirmedBy on a confirmed item means the platform confirmed it without a person.
type TicketExecutionPlan struct {
	ID           uint64       `db:"id"             json:"id"`
	TicketID     uint64       `db:"ticket_id"      json:"ticket_id"`
	ExecutionID  uint64       `db:"execution_id"   json:"execution_id"`
	SQLSHA256    string       `db:"sql_sha256"     json:"sql_sha256"`
	Mode         string       `db:"mode"           json:"mode"`
	Parameters   NullableJSON `db:"parameters"     json:"parameters,omitempty"`
	Preset       string       `db:"preset"         json:"preset"`
	Category     int          `db:"category"       json:"category"`
	Reasons      NullableJSON `db:"reasons"        json:"reasons,omitempty"`
	Status       string       `db:"status"         json:"status"`
	Source       string       `db:"source"         json:"source"`
	DryRunAt     *time.Time   `db:"dry_run_at"     json:"dry_run_at,omitempty"`
	DryRunResult NullableJSON `db:"dry_run_result" json:"dry_run_result,omitempty"`
	ConfirmedBy  *uint64      `db:"confirmed_by"   json:"confirmed_by,omitempty"`
	ConfirmedAt  *time.Time   `db:"confirmed_at"   json:"confirmed_at,omitempty"`
	Version      int          `db:"version"        json:"version"`
	CreatedAt    time.Time    `db:"created_at"     json:"created_at"`
	UpdatedAt    time.Time    `db:"updated_at"     json:"updated_at"`
}

// TicketExecutionPlanReasons is stored in the reasons column and explains the suggestion to the executor.
type TicketExecutionPlanReasons struct {
	Reason    string   `json:"reason"`
	Detail    string   `json:"detail,omitempty"`
	Rows      *int64   `json:"rows,omitempty"`
	Threshold int64    `json:"threshold,omitempty"`
	Fallbacks []string `json:"fallbacks,omitempty"`
	// Table and its size when the plan was made, so whoever executes the ticket sees how big the change is.
	// TableRows is the database's estimate, not an exact count. Absent when the size could not be read.
	Table      string `json:"table,omitempty"`
	TableBytes *int64 `json:"table_bytes,omitempty"`
	TableRows  *int64 `json:"table_rows,omitempty"`
}
