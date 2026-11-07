package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type changePlanExecutionGateError struct{ Code, Message string }

func (e *changePlanExecutionGateError) Error() string { return e.Message }

func (h *TicketHandler) enforceChangePlanExecutionGate(ctx context.Context, ticket *model.Ticket, actorID uint64) error {
	if ticket == nil || h.tickets == nil {
		return nil
	}
	gate, err := h.tickets.ChangePlanExecutionGate(ctx, ticket.ID)
	if err != nil {
		return fmt.Errorf("load change plan execution gate: %w", err)
	}
	if gate.Standalone {
		return nil
	}
	principalID := actorID
	permission := permissionTicketExecute
	if principalID == 0 {
		principalID, permission = ticket.SubmitterID, "tickets.apply"
	}
	user, err := h.users.GetByID(ctx, principalID)
	if err != nil || user == nil || !user.IsActive {
		return &changePlanExecutionGateError{Code: "execution_actor_inactive", Message: "execution actor is inactive"}
	}
	permissions, err := h.users.GetEffectivePermissionKeys(ctx, principalID)
	if err != nil || !changePlanHasPermission(permissions, permission) {
		return &changePlanExecutionGateError{Code: "execution_permission_revoked", Message: "execution permission was revoked"}
	}
	if ticket.DBConnectionID == nil {
		return &changePlanExecutionGateError{Code: "connection_scope_revoked", Message: "ticket has no target connection"}
	}
	allowed, err := userCanAccessConnection(ctx, h.users, principalID, *ticket.DBConnectionID)
	if err != nil || !allowed {
		return &changePlanExecutionGateError{Code: "connection_scope_revoked", Message: "connection scope was revoked"}
	}
	if !gate.Eligible {
		return &changePlanExecutionGateError{Code: gate.Reason, Message: "change plan stage is not eligible for execution"}
	}
	if !gate.RequiresPrecheck || gate.PrecheckStatus == "passed" {
		return nil
	}
	if ticket.TicketType != model.TicketTypeDML {
		return &changePlanExecutionGateError{Code: "execution_precheck_failed", Message: "execution precheck is only valid for DML"}
	}
	database := optionalTrimmedString(pointerStringValue(ticket.DatabaseName))
	review := h.executionPrecheckReview
	if review == nil {
		review = h.runTicketSQLReviewWithType
	}
	results := review(ctx, *ticket.DBConnectionID, ticket.TicketType, ticket.SQLContent, database)
	// The precheck is the deferred real-table review of a DML the preview could only check against the
	// prospective shadow. Keep all its findings (warnings included) as the ticket's review results so the
	// executor sees them; only errors block.
	if err := h.tickets.ReplaceReviewResults(ctx, ticket.ID, ticketReviewResultsFromItems(ticket.ID, results)); err != nil {
		slog.Warn("persist change plan execution precheck review failed", "ticket_id", ticket.ID, "err", err)
	}
	issues := []string{}
	for _, result := range results {
		if result.Status == "error" {
			message := "SQL review failed"
			if result.Message != nil && strings.TrimSpace(*result.Message) != "" {
				message = strings.TrimSpace(*result.Message)
			}
			issues = append(issues, formatChangePlanPrecheckIssue(gate.ReviewSnapshots, result.Seq, message))
		}
	}
	if len(issues) > 0 {
		summary := strings.Join(issues, "; ")
		if len(summary) > 512 {
			summary = summary[:512]
		}
		terminalized, err := h.tickets.BlockChangePlanExecutionPrecheck(ctx, gate, summary)
		if err != nil {
			return err
		}
		h.syncChangePlanTerminalizedTickets(ctx, terminalized)
		return &changePlanExecutionGateError{Code: "execution_precheck_failed", Message: summary}
	}
	if err := h.tickets.PassChangePlanExecutionPrecheck(ctx, gate.ItemID); err != nil {
		return err
	}
	return nil
}

func (h *TicketHandler) syncChangePlanTerminalizedTickets(ctx context.Context, result *repository.ChangePlanTerminalizeResult) {
	if result == nil {
		return
	}
	for _, changed := range result.ChangedTickets {
		h.queueLarkTicketCardSync(changed.ID)
		h.publishTicketUpdateByID(ctx, changed.ID, nil, nil)
	}
}

func formatChangePlanPrecheckIssue(snapshots []model.ChangePlanReviewSnapshot, statementSeq int, message string) string {
	location := fmt.Sprintf("statement %d", statementSeq)
	if snapshot := changePlanSnapshotForStatement(snapshots, statementSeq); snapshot != nil && snapshot.SourceStartLine != nil && snapshot.SourceStatementSeq != nil {
		location = fmt.Sprintf("line %d (statement %d)", *snapshot.SourceStartLine, *snapshot.SourceStatementSeq)
		if snapshot.SourceBlockPosition != nil {
			location = fmt.Sprintf("block %d, %s", *snapshot.SourceBlockPosition, location)
		}
	}
	return fmt.Sprintf("%s: %s", location, message)
}

func changePlanSnapshotForStatement(snapshots []model.ChangePlanReviewSnapshot, statementSeq int) *model.ChangePlanReviewSnapshot {
	for index := range snapshots {
		if snapshots[index].StatementSeq == statementSeq {
			return &snapshots[index]
		}
	}
	return nil
}

func pointerStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (h *TicketHandler) startEligibleChangePlanAutoExecution(ctx context.Context, ticket *model.Ticket) error {
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil || !h.shouldAutoExecuteAfterApproval(ticket, resolution) {
		return err
	}
	return h.startWorkflowAutoExecution(ctx, ticket, nil, resolution, "Workflow Rule 設定為免審批並自動執行，系統已開始執行。")
}

func writeChangePlanExecutionGateError(w http.ResponseWriter, err error) {
	if gateErr, ok := err.(*changePlanExecutionGateError); ok {
		status := http.StatusConflict
		if gateErr.Code == "execution_precheck_failed" {
			status = http.StatusUnprocessableEntity
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": gateErr.Code, "error": gateErr.Message})
		return
	}
	jsonErr(w, http.StatusInternalServerError, "change plan execution gate failed")
}
