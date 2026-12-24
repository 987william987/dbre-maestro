package handler

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// The name of a deleted connection can be given to a new one. On a Lark card or in a notification the old
// tickets must not look like they belong to the connection in use, and connections deleted at different
// times must not look like each other; a connection in use shows its name only.
func TestConnectionDisplayNameMarksADeletedConnectionWithItsDate(t *testing.T) {
	if got := connectionDisplayName("prod-main", nil); got != "prod-main" {
		t.Fatalf("active connection = %q", got)
	}
	// 2026-12-23 17:30 UTC is already the 24th in the zone cards are written in.
	first := time.Date(2026, 12, 23, 17, 30, 0, 0, time.UTC)
	earlier := time.Date(2026, 10, 3, 2, 0, 0, 0, time.UTC)
	if got := connectionDisplayName("prod-main", &first); got != "prod-main（已刪除 2026-12-24）" {
		t.Fatalf("deleted connection = %q", got)
	}
	if connectionDisplayName("prod-main", &first) == connectionDisplayName("prod-main", &earlier) {
		t.Fatal("two generations of one name must be told apart")
	}
}

// The audit list marks entries by the connection they are about, which is recorded in different places for
// different events.
func TestAuditLogConnectionIDFindsTheConnectionOfAnEntry(t *testing.T) {
	connection, ticket := "db_connection", "ticket"
	id := uint64(24)
	for name, tc := range map[string]struct {
		entry model.AuditLog
		want  uint64
	}{
		"connection event":      {model.AuditLog{ResourceType: &connection, ResourceID: &id}, 24},
		"ticket event":          {model.AuditLog{ResourceType: &ticket, ResourceID: &id, Details: json.RawMessage(`{"connection_id":7,"connection_name":"x"}`)}, 7},
		"db_connection_id key":  {model.AuditLog{Details: json.RawMessage(`{"db_connection_id":9}`)}, 9},
		"no connection":         {model.AuditLog{ResourceType: &ticket, ResourceID: &id, Details: json.RawMessage(`{"ticket_no":"TK-1"}`)}, 0},
		"details not an object": {model.AuditLog{Details: json.RawMessage(`"text"`)}, 0},
	} {
		if got := auditLogConnectionID(tc.entry); got != tc.want {
			t.Errorf("%s: connection id = %d, want %d", name, got, tc.want)
		}
	}
}
