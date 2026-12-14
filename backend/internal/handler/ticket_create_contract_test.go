package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
	"github.com/jmoiron/sqlx"
)

func ticketContractConnectionRows(dbType string) *sqlmock.Rows {
	now := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	return sqlmock.NewRows([]string{
		"id", "name", "db_type", "host", "port", "readonly_host", "readonly_port",
		"readwrite_host", "readwrite_port", "database_name", "username", "password_encrypted",
		"encryption_key_version", "ssl_mode", "created_by", "created_at", "updated_at", "deleted_at",
	}).AddRow(5, "app-db", dbType, "db.internal", 5432, "db.internal", 5432, "db.internal", 5432,
		"app", "readonly", []byte("cipher"), 1, "prefer", 1, now, now, nil)
}

func ticketContractRows(ticketType model.TicketType, sqlContent string, status model.TicketStatus) *sqlmock.Rows {
	now := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	return sqlmock.NewRows([]string{
		"id", "ticket_no", "title", "description", "sql_content", "ticket_type", "db_connection_id",
		"database_name", "status", "submitter_id", "created_at", "updated_at",
	}).AddRow(101, "TK-CONTRACT-101", "Release change", nil, sqlContent, ticketType, 5, "app", status, 1, now, now)
}

func expectTicketContractConnection(mock sqlmock.Sqlmock, dbType string, includeDeleted bool) {
	query := `SELECT \* FROM db_connections WHERE id = \?`
	if !includeDeleted {
		query += ` AND deleted_at IS NULL`
	}
	mock.ExpectQuery(query).WithArgs(uint64(5)).WillReturnRows(ticketContractConnectionRows(dbType))
	mock.ExpectQuery(`SELECT \* FROM db_connection_credentials WHERE db_connection_id = \? ORDER BY credential_role`).
		WithArgs(uint64(5)).WillReturnRows(sqlmock.NewRows([]string{"id", "db_connection_id", "credential_role", "username", "password_encrypted", "encryption_key_version", "created_at", "updated_at"}))
}

func expectTicketContractScope(mock sqlmock.Sqlmock, allowed bool) {
	mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(uint64(1)).WillReturnRows(protectedUserRows())
	rows := sqlmock.NewRows([]string{"id"})
	if allowed {
		rows.AddRow(5)
	}
	mock.ExpectQuery(`SELECT id FROM db_connections`).WillReturnRows(rows)
}

func newTicketContractHandler(db *sqlx.DB) *TicketHandler {
	return NewTicketHandler(
		repository.NewTicketRepo(db), nil, nil, repository.NewAuditRepo(db), repository.NewSettingsRepo(db, nil),
		repository.NewDBConnectionRepo(db, []byte("01234567890123456789012345678901")),
		repository.NewUserRepo(db), nil, nil, nil, nil, repository.NewSQLReviewRuleRepo(db),
		nil, nil, nil, nil, "",
	)
}

func expectNoWorkflowBypasses(mock sqlmock.Sqlmock) {
	for range 2 {
		for range 2 {
			mock.ExpectQuery(`SELECT value FROM platform_settings WHERE key_name = \?`).
				WillReturnRows(sqlmock.NewRows([]string{"value"}))
		}
		mock.ExpectQuery(`(?s)SELECT DISTINCT auth_group.*FROM.*user_auth_groups`).
			WithArgs(uint64(1), sqlmock.AnyArg(), uint64(1), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"auth_group"}))
	}
}

func ticketContractRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/tickets", strings.NewReader(body))
	ctx := context.WithValue(req.Context(), middleware.CtxUserID, uint64(1))
	ctx = context.WithValue(ctx, middleware.CtxUsername, "admin")
	ctx = context.WithValue(ctx, middleware.CtxPermissions, []string{"tickets.apply"})
	return req.WithContext(ctx)
}

func TestTicketHandlerCreateDDLAndDMLPreservesReviewWorkflowAndAuditContract(t *testing.T) {
	tests := []struct {
		name       string
		ticketType model.TicketType
		sqlContent string
	}{
		{name: "DDL", ticketType: model.TicketTypeDDL, sqlContent: "CREATE TABLE public.users (id bigint PRIMARY KEY)"},
		{name: "DML", ticketType: model.TicketTypeDML, sqlContent: "UPDATE public.users SET id = 2 WHERE id = 1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rawDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer rawDB.Close()
			mock.MatchExpectationsInOrder(true)
			db := sqlx.NewDb(rawDB, "sqlmock")

			expectTicketContractScope(mock, true)
			expectTicketContractConnection(mock, "postgres", false)
			expectTicketContractConnection(mock, "postgres", false)
			mock.ExpectQuery(`FROM db_object_snapshots`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			// A PostgreSQL ticket is reviewed with the PostgreSQL rules only, not the MySQL ones.
			mock.ExpectQuery(`SELECT \* FROM sql_review_rules WHERE engine = \? ORDER BY rule_name`).WithArgs("postgresql").WillReturnRows(sqlmock.NewRows([]string{"id", "rule_name"}))

			mock.ExpectBegin()
			mock.ExpectExec(`INSERT INTO tickets`).WillReturnResult(sqlmock.NewResult(101, 1))
			mock.ExpectCommit()
			mock.ExpectQuery(`SELECT \* FROM tickets WHERE id = \?`).WithArgs(uint64(101)).WillReturnRows(ticketContractRows(tt.ticketType, tt.sqlContent, model.TicketStatusPendingReview))

			mock.ExpectBegin()
			mock.ExpectExec(`DELETE FROM ticket_review_results`).WithArgs(uint64(101)).WillReturnResult(sqlmock.NewResult(0, 0))
			// 兩條語句的審查結果在同一個多列 INSERT 寫入
			mock.ExpectExec(`INSERT INTO ticket_review_results .* VALUES \(\?(, \?){13}\), \(\?(, \?){13}\)$`).WillReturnResult(sqlmock.NewResult(1, 2))
			mock.ExpectCommit()

			mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(uint64(1)).WillReturnRows(protectedUserRows())
			expectTicketContractConnection(mock, "postgres", true)
			mock.ExpectExec(`INSERT INTO audit_logs`).WithArgs(sqlmock.AnyArg(), "admin", "ticket_submit", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))

			mock.ExpectQuery(`SELECT ticket_id, workflow_rule_id`).WithArgs(uint64(101)).WillReturnRows(sqlmock.NewRows([]string{"ticket_id"}))
			mock.ExpectQuery(`FROM workflow_rules`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectQuery(`(?s)SELECT DISTINCT u\.\*.*FROM users`).
				WithArgs(model.AuthGroupAdmin, sqlmock.AnyArg(), model.AuthGroupAdmin, sqlmock.AnyArg()).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			expectNoWorkflowBypasses(mock)
			mock.ExpectExec(`INSERT INTO ticket_workflow_snapshots`).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectExec(`UPDATE tickets SET status = \?`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`SELECT \* FROM tickets WHERE id = \?`).WithArgs(uint64(101)).WillReturnRows(ticketContractRows(tt.ticketType, tt.sqlContent, model.TicketStatusNeedsAdminAttention))

			mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(uint64(1)).WillReturnRows(protectedUserRows())
			expectTicketContractConnection(mock, "postgres", true)
			mock.ExpectExec(`INSERT INTO audit_logs`).WithArgs(sqlmock.AnyArg(), "admin", "workflow_resolution_failed", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(2, 1))
			mock.ExpectQuery(`SELECT ticket_id, workflow_rule_id`).WithArgs(uint64(101)).WillReturnRows(sqlmock.NewRows([]string{
				"ticket_id", "workflow_rule_id", "workflow_rule_name", "approval_enabled", "execution_mode", "approval_user_ids", "executor_user_ids", "admin_user_ids", "error_code", "error_message", "resolution_trace", "resolved_at", "created_at", "updated_at",
			}).AddRow(101, nil, "", true, "manual", "[]", "[]", "[]", "no_matching_rule", "no matching workflow rule", `{}`, time.Now(), time.Now(), time.Now()))
			expectNoWorkflowBypasses(mock)
			mock.ExpectQuery(`(?s)SELECT DISTINCT u\.\*.*FROM users`).
				WithArgs(model.AuthGroupAdmin, sqlmock.AnyArg(), model.AuthGroupAdmin, sqlmock.AnyArg()).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectQuery(`SELECT \* FROM tickets WHERE id = \?`).WithArgs(uint64(101)).WillReturnRows(ticketContractRows(tt.ticketType, tt.sqlContent, model.TicketStatusNeedsAdminAttention))

			body, err := json.Marshal(map[string]any{
				"title": "Release change", "sql_content": tt.sqlContent, "ticket_type": tt.ticketType,
				"db_connection_id": 5, "database_name": "app",
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			rec := httptest.NewRecorder()
			newTicketContractHandler(db).Create(rec, ticketContractRequest(string(body)))

			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d, want %d, body=%s, expectations=%v", rec.Code, http.StatusCreated, rec.Body.String(), mock.ExpectationsWereMet())
			}
			var created model.Ticket
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if created.ID != 101 || created.TicketType != tt.ticketType || created.Status != model.TicketStatusNeedsAdminAttention || created.SubmitterID != 1 {
				t.Fatalf("unexpected created ticket: %#v", created)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sql expectations: %v", err)
			}
		})
	}
}

func TestTicketHandlerCreateDDLAndDMLRejectsUnsafeInputsBeforePersistence(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		arrange    func(sqlmock.Sqlmock)
		wantStatus int
		wantError  string
	}{
		{
			name:       "DB scope denied",
			body:       `{"title":"change","sql_content":"CREATE TABLE users (id bigint)","ticket_type":"ddl","db_connection_id":5,"database_name":"app"}`,
			arrange:    func(mock sqlmock.Sqlmock) { expectTicketContractScope(mock, false) },
			wantStatus: http.StatusForbidden, wantError: "access to this connection is not allowed",
		},
		{
			name: "connection type mismatch",
			body: `{"title":"change","sql_content":"CREATE TABLE users (id bigint)","ticket_type":"ddl","db_connection_id":5,"database_name":"app"}`,
			arrange: func(mock sqlmock.Sqlmock) {
				expectTicketContractScope(mock, true)
				expectTicketContractConnection(mock, "redis", false)
			},
			wantStatus: http.StatusUnprocessableEntity, wantError: "ddl tickets only support mysql and postgres connections",
		},
		{
			name: "SQL review failure",
			body: `{"title":"change","sql_content":"UPDATE public.users SET","ticket_type":"dml","db_connection_id":5,"database_name":"app"}`,
			arrange: func(mock sqlmock.Sqlmock) {
				expectTicketContractScope(mock, true)
				expectTicketContractConnection(mock, "postgres", false)
				expectTicketContractConnection(mock, "postgres", false)
			},
			wantStatus: http.StatusUnprocessableEntity, wantError: "SQL review failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rawDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer rawDB.Close()
			tt.arrange(mock)
			rec := httptest.NewRecorder()
			newTicketContractHandler(sqlx.NewDb(rawDB, "sqlmock")).Create(rec, ticketContractRequest(tt.body))
			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantError) {
				t.Fatalf("status/body = %d %s, want %d containing %q", rec.Code, rec.Body.String(), tt.wantStatus, tt.wantError)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sql expectations: %v", err)
			}
		})
	}
}

func TestOrdinaryTicketWorkflowRetryRemainsRestrictedToAdminAttentionStatus(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer rawDB.Close()
	mock.ExpectQuery(`SELECT \* FROM tickets WHERE id = \?`).WithArgs(uint64(101)).
		WillReturnRows(ticketContractRows(model.TicketTypeDDL, "CREATE TABLE public.users (id bigint)", model.TicketStatusPendingReview))

	req := httptest.NewRequest(http.MethodPost, "/tickets/101/retry-workflow-resolution", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", "101")
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx)
	ctx = context.WithValue(ctx, middleware.CtxUserID, uint64(1))
	ctx = context.WithValue(ctx, middleware.CtxPermissions, []string{"settings.write"})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	newTicketContractHandler(sqlx.NewDb(rawDB, "sqlmock")).RetryWorkflowResolution(rec, req)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "not waiting for admin attention") {
		t.Fatalf("status/body = %d %s; ordinary ticket retry eligibility changed", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}
