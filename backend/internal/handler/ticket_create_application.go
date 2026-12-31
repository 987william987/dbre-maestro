package handler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type createDDLOrDMLTicketCommand struct {
	Title                  string
	Description            *string
	SQLContent             string
	TicketType             model.TicketType
	DBConnectionID         *uint64
	DatabaseName           string
	SubmitterID            uint64
	SubmittedViaAgentID    *uint64
	ActorName              string
	IPAddress              string
	SourceChangePlanItemID *uint64
}

type createDDLOrDMLTicketResult struct {
	Ticket                *model.Ticket
	ReviewResultCount     int
	ValidationDuration    time.Duration
	ReviewDuration        time.Duration
	TicketPersistDuration time.Duration
	ReviewPersistDuration time.Duration
	AuditDuration         time.Duration
	WorkflowDuration      time.Duration
	PublishDuration       time.Duration
}

type preparedDDLOrDMLTicket struct {
	Ticket        *model.Ticket
	ReviewResults []model.TicketReviewResult
}

type createDDLOrDMLTicketError struct {
	Kind    createDDLOrDMLTicketErrorKind
	Message string
}

func (e *createDDLOrDMLTicketError) Error() string { return e.Message }

type createDDLOrDMLTicketErrorKind string

const (
	createDDLOrDMLTicketInvalid   createDDLOrDMLTicketErrorKind = "invalid"
	createDDLOrDMLTicketForbidden createDDLOrDMLTicketErrorKind = "forbidden"
	createDDLOrDMLTicketInternal  createDDLOrDMLTicketErrorKind = "internal"
)

// createDDLOrDMLTicket is the application entry point shared by direct tickets
// and, later, Change Plan materialization. HTTP binding and error rendering stay
// in the handler.
func (h *TicketHandler) createDDLOrDMLTicket(ctx context.Context, cmd createDDLOrDMLTicketCommand) (*createDDLOrDMLTicketResult, error) {
	result := &createDDLOrDMLTicketResult{}
	prepared, validationDuration, reviewDuration, err := h.prepareDDLOrDMLTicket(ctx, cmd)
	if err != nil {
		return nil, err
	}
	result.ValidationDuration = validationDuration
	result.ReviewDuration = reviewDuration
	result.ReviewResultCount = len(prepared.ReviewResults)
	ticket := prepared.Ticket
	reviewResults := prepared.ReviewResults

	persistStartedAt := time.Now()
	created, err := h.tickets.CreateWithScopes(ctx, ticket, nil)
	result.TicketPersistDuration = time.Since(persistStartedAt)
	if err != nil {
		slog.Error("create ticket failed", "err", err, "title", cmd.Title, "ticket_type", cmd.TicketType, "db_connection_id", cmd.DBConnectionID, "submitter_id", cmd.SubmitterID)
		return nil, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInternal, Message: "create ticket failed"}
	}

	reviewPersistStartedAt := time.Now()
	for i := range reviewResults {
		reviewResults[i].TicketID = created.ID
	}
	if len(reviewResults) > 0 {
		if err := h.tickets.ReplaceReviewResults(ctx, created.ID, reviewResults); err != nil {
			slog.Error("persist ticket review results failed", "ticket_id", created.ID, "err", err)
			return nil, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInternal, Message: "persist ticket review results failed"}
		}
	}
	result.ReviewPersistDuration = time.Since(reviewPersistStartedAt)

	auditStartedAt := time.Now()
	h.audit.Log(ctx, repository.AuditEntry{ActorID: &cmd.SubmitterID, ActorName: cmd.ActorName, ActionType: "ticket_submit", ResourceType: "ticket", ResourceID: &created.ID, Details: h.ticketAuditDetails(ctx, created, nil), IPAddress: cmd.IPAddress})
	result.AuditDuration = time.Since(auditStartedAt)

	workflowStartedAt := time.Now()
	created, err = h.applyWorkflowAfterCreate(ctx, created, &cmd.SubmitterID, cmd.IPAddress)
	result.WorkflowDuration = time.Since(workflowStartedAt)
	if err != nil {
		return nil, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInternal, Message: "resolve ticket workflow failed"}
	}
	publishStartedAt := time.Now()
	h.publishTicketUpdateByID(ctx, created.ID, created, &cmd.SubmitterID)
	result.PublishDuration = time.Since(publishStartedAt)
	result.Ticket = created
	return result, nil
}

func (h *TicketHandler) prepareDDLOrDMLTicket(ctx context.Context, cmd createDDLOrDMLTicketCommand) (*preparedDDLOrDMLTicket, time.Duration, time.Duration, error) {
	validationStartedAt := time.Now()
	if cmd.TicketType != model.TicketTypeDDL && cmd.TicketType != model.TicketTypeDML {
		return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: "invalid ticket_type"}
	}
	if cmd.Title == "" || cmd.SQLContent == "" {
		return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: "title and sql_content are required"}
	}
	if strings.TrimSpace(cmd.DatabaseName) == "" {
		return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: "database_name is required"}
	}
	if cmd.DBConnectionID != nil {
		hasAccess, err := userCanAccessConnection(ctx, h.users, cmd.SubmitterID, *cmd.DBConnectionID)
		if err != nil {
			return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInternal, Message: "db scope check failed"}
		}
		if !hasAccess {
			return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketForbidden, Message: "access to this connection is not allowed"}
		}
		if err := h.validateTicketConnectionType(ctx, cmd.TicketType, *cmd.DBConnectionID); err != nil {
			return nil, 0, 0, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: err.Error()}
		}
	}
	validationDuration := time.Since(validationStartedAt)

	reviewStartedAt := time.Now()
	databaseName := optionalTrimmedString(cmd.DatabaseName)
	var reviewResults []ticketReviewItem
	if cmd.DBConnectionID != nil {
		reviewResults = h.runTicketSQLReviewWithType(ctx, *cmd.DBConnectionID, cmd.TicketType, cmd.SQLContent, databaseName)
	}
	reviewDuration := time.Since(reviewStartedAt)
	issues := make([]string, 0)
	for _, reviewResult := range reviewResults {
		if reviewResult.Status == "error" && reviewResult.Message != nil && strings.TrimSpace(*reviewResult.Message) != "" {
			issues = append(issues, fmt.Sprintf("statement %d (%s): %s", reviewResult.Seq, reviewResult.Phase, *reviewResult.Message))
		}
	}
	if len(issues) > 0 {
		return nil, validationDuration, reviewDuration, &createDDLOrDMLTicketError{Kind: createDDLOrDMLTicketInvalid, Message: "SQL review failed: " + strings.Join(issues, "; ")}
	}

	ticket := &model.Ticket{
		Title:                  cmd.Title,
		Description:            cmd.Description,
		SQLContent:             cmd.SQLContent,
		TicketType:             cmd.TicketType,
		DBConnectionID:         cmd.DBConnectionID,
		DatabaseName:           databaseName,
		SubmitterID:            cmd.SubmitterID,
		SubmittedViaAgentID:    cmd.SubmittedViaAgentID,
		SourceChangePlanItemID: cmd.SourceChangePlanItemID,
	}
	persistedResults := make([]model.TicketReviewResult, 0, len(reviewResults))
	for _, reviewResult := range reviewResults {
		tables := make(model.TicketReviewTables, 0, len(reviewResult.Tables))
		for _, table := range reviewResult.Tables {
			tables = append(tables, model.TicketReviewTable{DatabaseName: table.DatabaseName, SchemaName: table.SchemaName, TableName: table.TableName, RowCount: table.RowCount, DataSizeBytes: table.DataSizeBytes})
		}
		persistedResults = append(persistedResults, model.TicketReviewResult{
			Seq: reviewResult.Seq, SQLStmt: reviewResult.SQLStmt, Phase: reviewResult.Phase,
			ValidationStage: reviewResult.ValidationStage, StatementKind: reviewResult.StatementKind, ObjectType: reviewResult.ObjectType,
			Tables: tables, ValidationMethod: reviewResult.ValidationMethod, ScanRows: reviewResult.ScanRows,
			Status: reviewResult.Status, Message: reviewResult.Message, Issues: reviewResult.Issues,
		})
	}
	return &preparedDDLOrDMLTicket{Ticket: ticket, ReviewResults: persistedResults}, validationDuration, reviewDuration, nil
}
