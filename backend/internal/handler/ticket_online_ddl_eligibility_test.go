package handler

import (
	"reflect"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// gh-ost/pt-osc rebuild an existing table through a shadow copy, so only ALTER TABLE can
// use them. Offering them for CREATE/DROP would let an executor pick a mode that fails.
func TestOnlineDDLEligibleExecutionsOnlyAllowsAlterTable(t *testing.T) {
	executions := []model.TicketExecution{
		{ID: 1, SQLStmt: "CREATE TABLE william_new2 (id int PRIMARY KEY)"},
		{ID: 2, SQLStmt: "ALTER TABLE users ADD COLUMN note text"},
		{ID: 3, SQLStmt: "DROP TABLE legacy_users"},
		{ID: 4, SQLStmt: "RENAME TABLE a TO b"},
		{ID: 5, SQLStmt: "ALTER TABLE other_db.orders ADD INDEX idx_created (created_at)"},
	}

	got := onlineDDLEligibleExecutions(executions, "app")
	if want := []uint64{2, 5}; !reflect.DeepEqual(got, want) {
		t.Fatalf("eligible = %v, want %v", got, want)
	}
}

// gh-ost rebuilds rows from binlog events, so it is only offered when binlog is on in ROW format with
// full row images; with MINIMAL or NOBLOB images it would write incomplete rows to the new table.
func TestGhostBinlogReadyRequiresBinlogOnInRowFormat(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]string
		want   bool
	}{
		{"on, row and full image", map[string]string{"log_bin": "ON", "binlog_format": "ROW", "binlog_row_image": "FULL"}, true},
		{"numeric on", map[string]string{"log_bin": "1", "binlog_format": "row", "binlog_row_image": "full"}, true},
		{"minimal row image", map[string]string{"log_bin": "ON", "binlog_format": "ROW", "binlog_row_image": "MINIMAL"}, false},
		{"row image missing", map[string]string{"log_bin": "ON", "binlog_format": "ROW"}, false},
		{"binlog off", map[string]string{"log_bin": "OFF", "binlog_format": "ROW", "binlog_row_image": "FULL"}, false},
		{"mixed format", map[string]string{"log_bin": "ON", "binlog_format": "MIXED", "binlog_row_image": "FULL"}, false},
		{"statement format", map[string]string{"log_bin": "ON", "binlog_format": "STATEMENT", "binlog_row_image": "FULL"}, false},
		{"variables missing", map[string]string{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ghostBinlogReady(tc.values); got != tc.want {
				t.Fatalf("ghostBinlogReady(%v) = %v, want %v", tc.values, got, tc.want)
			}
		})
	}
}
