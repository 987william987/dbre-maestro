package repository

import (
	"context"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// A ticket whose statement audit details exceed MySQL sort_buffer_size made the
// ticket detail page fail with ER_OUT_OF_SORTMEMORY. The sorted page query must
// therefore never select details, and the returned order must still follow it.
func TestAuditListSortsIDsWithoutDetailsAndKeepsOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewAuditRepo(sqlx.NewDb(db, "sqlmock"))
	resourceType := "ticket"
	resourceID := uint64(42)
	now := time.Now()

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM audit_logs WHERE 1=1 AND resource_type = \? AND resource_id = \?`).
		WithArgs(resourceType, resourceID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`^SELECT id FROM audit_logs WHERE 1=1 AND resource_type = \? AND resource_id = \? ORDER BY created_at DESC, id DESC LIMIT \? OFFSET \?$`).
		WithArgs(resourceType, resourceID, 200, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9).AddRow(3))
	mock.ExpectQuery(`SELECT id, actor_id, actor_name, action_type, resource_type, resource_id, details, ip_address, created_at FROM audit_logs WHERE id IN \(\?, \?\)$`).
		WithArgs(uint64(9), uint64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "actor_id", "actor_name", "action_type", "resource_type", "resource_id", "details", "ip_address", "created_at"}).
			AddRow(3, nil, "alice", "ticket_submit", "ticket", 42, []byte(`{"sql":"short"}`), nil, now.Add(-time.Minute)).
			AddRow(9, nil, "bob", "ticket_statement_execute_complete", "ticket", 42, []byte(`{"sql":"long"}`), nil, now))

	logs, total, err := repo.List(context.Background(), AuditListFilter{ResourceType: &resourceType, ResourceID: &resourceID}, 200, 0)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if total != 2 || len(logs) != 2 || logs[0].ID != 9 || logs[1].ID != 3 {
		t.Fatalf("List() = total %d, logs %#v; want newest-first ids [9 3]", total, logs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestAuditListEmptyPageSkipsDetailsQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewAuditRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM audit_logs`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`^SELECT id FROM audit_logs`).WithArgs(50, 0).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, total, err := repo.List(context.Background(), AuditListFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if logs == nil || len(logs) != 0 || total != 0 {
		t.Fatalf("List() = %#v, %d; want empty non-nil slice so the API returns []", logs, total)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// What an agent does in a person's name is recorded under the person. The entry must still say which agent
// did it and from which conversation, or the log would read as if the person had been on the platform.
func TestWithAgentViaAddsTheAgentToAuditDetails(t *testing.T) {
	ctx := WithAgentVia(context.Background(), AgentVia{AgentID: 50, AgentName: "andy-the-bot", ChatType: "p2p", ChatID: "oc_1", MessageID: "om_1"})

	original := map[string]any{"ticket_no": "TK-1"}
	got, ok := withAgentVia(ctx, original).(map[string]any)
	if !ok || got["ticket_no"] != "TK-1" {
		t.Fatalf("details = %#v", got)
	}
	via, _ := got["via_agent"].(map[string]any)
	if via["agent_name"] != "andy-the-bot" || via["message_id"] != "om_1" {
		t.Fatalf("via_agent = %#v", via)
	}
	if _, touched := original["via_agent"]; touched {
		t.Fatal("the caller's map was modified")
	}
	if fromNil, _ := withAgentVia(ctx, nil).(map[string]any); fromNil["via_agent"] == nil {
		t.Fatalf("nil details = %#v, want via_agent added", fromNil)
	}
	if plain := withAgentVia(context.Background(), original).(map[string]any); plain["via_agent"] != nil {
		t.Fatal("a person's own request must not be marked")
	}
}
