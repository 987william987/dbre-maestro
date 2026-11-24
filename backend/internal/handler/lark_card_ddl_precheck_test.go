package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

func TestValidateLarkTicketActionStageExecuteConfirmed(t *testing.T) {
	action := larkCardActionRequest{Action: larkTicketActionExecuteConfirmed, CardStage: larkTicketCardStageExecution}
	if err := validateLarkTicketActionStageForTicket(&model.Ticket{Status: model.TicketStatusPendingExecution}, action); err != nil {
		t.Fatalf("pending execution: error = %v, want nil", err)
	}
	if err := validateLarkTicketActionStageForTicket(&model.Ticket{Status: model.TicketStatusExecuting}, action); err == nil {
		t.Fatal("executing ticket: error = nil, want stale execution rejection")
	}
}

func TestBuildLarkDDLPrecheckCardAsksToExecuteAnywayOrCancel(t *testing.T) {
	ticket := &model.Ticket{ID: 7, TicketNo: "TK-1", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}
	holders := make([]ddlPrecheckLockHolder, larkCardDDLPrecheckListMax+2)
	for i := range holders {
		holders[i] = ddlPrecheckLockHolder{ThreadID: uint64(100 + i), User: "app", Host: "10.0.0.1", Database: "db", Table: "t_order", LockType: "SHARED_READ", TimeSeconds: 30}
	}
	result := ddlPrecheckResult{
		Status:                          ddlPrecheckStatusWarning,
		LongTransactionThresholdSeconds: 60,
		LockHolders:                     holders,
		LongTransactions:                []ddlPrecheckLongTransaction{{ThreadID: 9, User: "etl", Host: "10.0.0.2", AgeSeconds: 600}},
		Unavailable:                     []ddlPrecheckUnavailable{{Check: ddlPrecheckCheckMetadataLocks, Reason: ddlPrecheckReasonPermissionDenied, Detail: strings.Repeat("x", 300)}},
	}
	card := buildLarkDDLPrecheckCard(context.Background(), nil, nil, "", ticket, "待執行", result, nil)

	if len(card.Actions) != 2 || card.Actions[0].Action != larkTicketActionExecuteConfirmed || card.Actions[1].Action != larkTicketActionHideDetails {
		t.Fatalf("actions = %+v, want execute anyway + cancel", card.Actions)
	}
	for _, action := range card.Actions {
		if action.Value["card_stage"] != larkTicketCardStageExecution || action.Value["ticket_no"] != "TK-1" || action.Value["handled"] != false {
			t.Fatalf("action value = %+v, want unhandled execution-stage value of TK-1", action.Value)
		}
	}
	summary := strings.Join(card.MarkdownBlocks, "\n")
	for _, want := range []string{"7 個 MDL 持有者", "thread 100", "另有 2 個", "1 個超過 60 秒的長交易", "thread 9", "無法檢查MDL 持有者（permission_denied）"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "thread 105") || strings.Contains(summary, strings.Repeat("x", 201)) {
		t.Fatalf("summary not capped:\n%s", summary)
	}
}

func TestBuildLarkDDLPrecheckCardShowsCheckError(t *testing.T) {
	ticket := &model.Ticket{ID: 7, TicketNo: "TK-1", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}
	card := buildLarkDDLPrecheckCard(context.Background(), nil, nil, "", ticket, "待執行", ddlPrecheckResult{}, errors.New("only mysql ddl tickets support precheck"))
	if summary := strings.Join(card.MarkdownBlocks, "\n"); !strings.Contains(summary, "檢查無法執行：only mysql ddl tickets support precheck") {
		t.Fatalf("summary = %q, want the check error", summary)
	}
}
