package handler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
	card := buildLarkDDLPrecheckCard(context.Background(), nil, nil, "", ticket, "待執行", result, nil, time.Unix(1700000000, 0))

	if len(card.Actions) != 2 || card.Actions[0].Action != larkTicketActionExecuteConfirmed || card.Actions[1].Action != larkTicketActionHideDetails {
		t.Fatalf("actions = %+v, want execute anyway + cancel", card.Actions)
	}
	for _, action := range card.Actions {
		if action.Value["card_stage"] != larkTicketCardStageExecution || action.Value["ticket_no"] != "TK-1" || action.Value["handled"] != false {
			t.Fatalf("action value = %+v, want unhandled execution-stage value of TK-1", action.Value)
		}
	}
	if card.Actions[0].Value["precheck_at"] != "1700000000" {
		t.Fatalf("execute-anyway value = %+v, want precheck_at of the check", card.Actions[0].Value)
	}
	if _, ok := card.Actions[1].Value["precheck_at"]; ok {
		t.Fatalf("cancel value = %+v, want no precheck_at", card.Actions[1].Value)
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
	card := buildLarkDDLPrecheckCard(context.Background(), nil, nil, "", ticket, "待執行", ddlPrecheckResult{}, errors.New("load statement executions failed"), time.Now())
	if summary := strings.Join(card.MarkdownBlocks, "\n"); !strings.Contains(summary, "檢查無法執行：load statement executions failed") {
		t.Fatalf("summary = %q, want the check error", summary)
	}
}

func TestLarkCardPrecheckNeedsConfirm(t *testing.T) {
	cases := []struct {
		name   string
		result ddlPrecheckResult
		err    error
		want   bool
	}{
		{"clear executes", ddlPrecheckResult{Status: ddlPrecheckStatusClear}, nil, false},
		{"warning asks", ddlPrecheckResult{Status: ddlPrecheckStatusWarning}, nil, true},
		{"unavailable asks", ddlPrecheckResult{Status: ddlPrecheckStatusUnavailable}, nil, true},
		{"check error asks", ddlPrecheckResult{}, errors.New("load statement executions failed"), true},
		{"non-mysql executes without a card", ddlPrecheckResult{}, errDDLPrecheckUnsupportedDB, false},
	}
	for _, tc := range cases {
		if got := larkCardPrecheckNeedsConfirm(tc.result, tc.err); got != tc.want {
			t.Errorf("%s: larkCardPrecheckNeedsConfirm() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestLarkCardPrecheckIsRecent(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cases := map[string]bool{
		"1700000000": true,  // just checked
		"1699999400": true,  // exactly 10 minutes
		"1699999399": false, // older than 10 minutes: check again
		"1700000060": false, // in the future
		"":           false,
		"abc":        false,
	}
	for value, want := range cases {
		if got := larkCardPrecheckIsRecent(value, now); got != want {
			t.Errorf("larkCardPrecheckIsRecent(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestParseLarkCardActionReadsPrecheckAt(t *testing.T) {
	action := parseLarkCardAction(map[string]any{"event": map[string]any{"action": map[string]any{"value": map[string]any{
		"action": larkTicketActionExecuteConfirmed, "ticket_no": "TK-1", "card_stage": larkTicketCardStageExecution, "precheck_at": "1700000000",
	}}}})
	if action.Action != larkTicketActionExecuteConfirmed || action.PrecheckAt != "1700000000" {
		t.Fatalf("parseLarkCardAction() = %+v, want execute-confirmed with precheck_at", action)
	}
}
