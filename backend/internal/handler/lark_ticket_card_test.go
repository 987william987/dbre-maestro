package handler

import (
	"strconv"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

func TestBuildLarkTicketCardActionsForPendingReview(t *testing.T) {
	ticket := &model.Ticket{ID: 7, TicketNo: "TK-7", TicketType: model.TicketTypeSQLExport}
	actions := buildLarkTicketCardActions(ticket, "ticket_pending_review")
	if len(actions) != 3 {
		t.Fatalf("actions len = %d, want 3", len(actions))
	}
	if actions[0].Action != larkTicketActionApprove || actions[1].Action != larkTicketActionReject || actions[2].Action != larkTicketActionViewDetails || actions[2].URL != "" {
		t.Fatalf("actions = %#v, want approve/reject/view", actions)
	}
}

func TestLarkTicketCardRenderStateKeepsRoleStagesIndependent(t *testing.T) {
	reviewState, reviewLabel := larkTicketCardRenderState(larkTicketCardStageReview, model.TicketStatusExecuting)
	if reviewState != "review_approved" || reviewLabel != "已審批" {
		t.Fatalf("review projection = (%q, %q)", reviewState, reviewLabel)
	}
	executionState, executionLabel := larkTicketCardRenderState(larkTicketCardStageExecution, model.TicketStatusExecuting)
	if executionState != "executing" || executionLabel != "執行中" {
		t.Fatalf("execution projection = (%q, %q)", executionState, executionLabel)
	}
	if state, _ := larkTicketCardRenderState(larkTicketCardStageExecution, model.TicketStatusPendingReview); state != "" {
		t.Fatalf("execution card should not project review lifecycle, got %q", state)
	}
}

func TestBuildLarkTicketCardActionsForPendingExecution(t *testing.T) {
	ticket := &model.Ticket{ID: 8, TicketNo: "TK-8", TicketType: model.TicketTypeDDL}
	actions := buildLarkTicketCardActions(ticket, "ticket_pending_execution")
	if len(actions) != 3 {
		t.Fatalf("actions len = %d, want 3", len(actions))
	}
	if actions[0].Action != larkTicketActionExecute || actions[1].Action != larkTicketActionReject || actions[2].Action != larkTicketActionViewDetails || actions[2].URL != "" {
		t.Fatalf("actions = %#v, want execute/reject/view", actions)
	}
}

func TestBuildLarkTicketCardActionsForTerminalNotificationOnlyView(t *testing.T) {
	ticket := &model.Ticket{ID: 9, TicketNo: "TK-9", TicketType: model.TicketTypeDML}
	actions := buildLarkTicketCardActions(ticket, "ticket_executed")
	if len(actions) != 1 || actions[0].URL != "" || actions[0].Action != larkTicketActionViewDetails {
		t.Fatalf("actions = %#v, want view only", actions)
	}
}

func TestBuildLarkTicketDetailCardKeepsCurrentStatusActions(t *testing.T) {
	ticket := &model.Ticket{ID: 10, TicketNo: "TK-10", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingReview}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待審核", larkTicketCardStageReview, false, nil)
	if card == nil {
		t.Fatal("detail card = nil")
	}
	if len(card.Actions) != 3 || card.Actions[0].Action != larkTicketActionApprove || card.Actions[1].Action != larkTicketActionReject || card.Actions[2].Action != larkTicketActionHideDetails || card.Actions[2].Text != "收起詳情" {
		t.Fatalf("detail card actions = %#v, want approve/reject/hide", card.Actions)
	}
}

func TestBuildLarkTicketDetailCardForTerminalStatusOnlyShowsView(t *testing.T) {
	ticket := &model.Ticket{ID: 11, TicketNo: "TK-11", TicketType: model.TicketTypeDDL, Status: model.TicketStatusCompleted}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "已完成", larkTicketCardStageResult, true, nil)
	if card == nil {
		t.Fatal("detail card = nil")
	}
	if len(card.Actions) != 1 || card.Actions[0].Action != larkTicketActionHideDetails {
		t.Fatalf("detail card actions = %#v, want hide only", card.Actions)
	}
}

func TestBuildLarkTicketDetailCardOmitsStatementStatusBlock(t *testing.T) {
	ticket := &model.Ticket{
		ID:         16,
		TicketNo:   "TK-16",
		TicketType: model.TicketTypeDDL,
		Status:     model.TicketStatusCompleted,
		SQLContent: "ALTER TABLE test_a ADD COLUMN note VARCHAR(255);",
	}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "已完成", larkTicketCardStageResult, true, nil)
	if card == nil {
		t.Fatal("detail card = nil")
	}
	content := strings.Join(card.MarkdownBlocks, "\n")
	if strings.Contains(content, "語句狀態") {
		t.Fatalf("detail card markdown = %q, want no statement status block", content)
	}
	if !strings.Contains(content, "**SQL**") {
		t.Fatalf("detail card markdown = %q, want SQL block", content)
	}
}

func TestBuildLarkTicketSummaryCardRestoresViewDetailsAction(t *testing.T) {
	ticket := &model.Ticket{ID: 12, TicketNo: "TK-12", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingReview}
	card := buildLarkTicketSummaryCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待審核", larkTicketCardStageReview, false)
	if card == nil {
		t.Fatal("summary card = nil")
	}
	if card.Title != "工單待審核" {
		t.Fatalf("summary card title = %q, want 工單待審核", card.Title)
	}
	if len(card.Actions) != 3 || card.Actions[0].Action != larkTicketActionApprove || card.Actions[1].Action != larkTicketActionReject || card.Actions[2].Action != larkTicketActionViewDetails || card.Actions[2].Text != "查看詳情" {
		t.Fatalf("summary card actions = %#v, want approve/reject/view", card.Actions)
	}
}

func TestBuildLarkTicketSummaryCardKeepsHandledReviewContext(t *testing.T) {
	ticket := &model.Ticket{ID: 15, TicketNo: "TK-15", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}
	card := buildLarkTicketSummaryCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待執行", larkTicketCardStageReview, true)
	if card == nil {
		t.Fatal("summary card = nil")
	}
	if card.Title != "審批已完成" {
		t.Fatalf("summary card title = %q, want 審批已完成", card.Title)
	}
	if len(card.Actions) != 1 || card.Actions[0].Action != larkTicketActionViewDetails {
		t.Fatalf("summary card actions = %#v, want view only", card.Actions)
	}
}

func TestLarkTicketCardContextMarksStaleReviewCardHandled(t *testing.T) {
	ticket := &model.Ticket{Status: model.TicketStatusPendingExecution}
	if !larkTicketCardContextHandled(ticket, larkTicketCardStageReview, false) {
		t.Fatal("stale review card should be handled after ticket leaves pending review")
	}
}

func TestBuildLarkTicketDetailCardKeepsOriginalReviewStageAfterTicketMovesForward(t *testing.T) {
	ticket := &model.Ticket{ID: 13, TicketNo: "TK-13", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待執行", larkTicketCardStageReview, false, nil)
	if card == nil {
		t.Fatal("detail card = nil")
	}
	if len(card.Actions) != 3 || card.Actions[0].Action != larkTicketActionApprove || card.Actions[1].Action != larkTicketActionReject || card.Actions[2].Action != larkTicketActionHideDetails {
		t.Fatalf("detail card actions = %#v, want original review-stage actions", card.Actions)
	}
}

func TestBuildLarkTicketDetailCardHandledOnlyShowsHide(t *testing.T) {
	ticket := &model.Ticket{ID: 14, TicketNo: "TK-14", TicketType: model.TicketTypeDDL, Status: model.TicketStatusPendingExecution}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待執行", larkTicketCardStageReview, true, nil)
	if card == nil {
		t.Fatal("detail card = nil")
	}
	if len(card.Actions) != 1 || card.Actions[0].Action != larkTicketActionHideDetails {
		t.Fatalf("detail card actions = %#v, want hide only for handled card", card.Actions)
	}
}

func TestAppendLarkTicketLinkFieldRendersFullURL(t *testing.T) {
	fields := appendLarkTicketLinkField(nil, "https://dbre.example.test/tickets/TK-9")
	if len(fields) != 1 || fields[0].Label != "工單連結" || fields[0].Value != "[https://dbre.example.test/tickets/TK-9](https://dbre.example.test/tickets/TK-9)" {
		t.Fatalf("appendLarkTicketLinkField() = %#v", fields)
	}
}

// Reviewers approve query-access tickets from Lark; the card used to show the "QUERY ACCESS REQUEST"
// placeholder as SQL, so they could not see which tables were requested or for how long.
func TestBuildLarkTicketDetailCardShowsQueryAccessRules(t *testing.T) {
	minutes := 7 * 24 * 60
	conn := "spot-share-prod"
	table := "t_asset_flow"
	ticket := &model.Ticket{ID: 12, TicketNo: "TK-12", TicketType: model.TicketTypeQueryAccess, Status: model.TicketStatusPendingReview, SQLContent: "QUERY ACCESS REQUEST", ApprovedDurationMinutes: &minutes}
	items := []model.QueryAccessTicketItem{
		{ID: 74, ConnectionID: 3, DBConnectionName: &conn, Effect: model.QueryAccessEffectAllow, DatabasePattern: "asset_db", TablePattern: "t_asset_flow", TableName: &table},
		{ID: 75, ConnectionID: 3, DBConnectionName: &conn, Effect: model.QueryAccessEffectAllow, DatabasePattern: "asset_db", TablePattern: "*"},
	}
	card := buildLarkTicketDetailCard(t.Context(), nil, nil, "https://dbre.example.test", ticket, "待審核", larkTicketCardStageReview, false, items)
	content := strings.Join(card.MarkdownBlocks, "\n")
	for _, want := range []string{"申請規則", "存取期限：7 天", "1. 允許 spot-share-prod / asset_db / t_asset_flow", "2. 允許 spot-share-prod / asset_db / 全部資料表"} {
		if !strings.Contains(content, want) {
			t.Fatalf("card content %q missing %q", content, want)
		}
	}
	if strings.Contains(content, "QUERY ACCESS REQUEST") || strings.Contains(content, "74") {
		t.Fatalf("card must not show the SQL placeholder or rule row ids: %q", content)
	}
}

// Sensitive-access tickets are mostly submitted by a shared bot account, so the card is all the reviewer has
// to judge the request: why it is needed, which sensitive columns the query reads, and for how long.
func TestLarkAccessReviewBlocksShowReasonAndSensitiveColumns(t *testing.T) {
	minutes := 10
	description := "申請原因：Alice 查用戶 123 的提現紀錄，需要核對收款地址"
	database, table := "acme_sys_main", "t_user"
	ticket := &model.Ticket{ID: 13, TicketNo: "TK-13", TicketType: model.TicketTypeSensitiveQueryAccess, Description: &description, ApprovedDurationMinutes: &minutes}
	scopes := []model.TicketScope{
		{DatabaseName: &database, TableName: &table, ColumnName: "email", IsSensitive: true},
		{DatabaseName: &database, TableName: &table, ColumnName: "email", IsSensitive: true},
		{DatabaseName: &database, TableName: &table, ColumnName: "phone", IsSensitive: true},
		{DatabaseName: &database, TableName: &table, ColumnName: "id"},
	}
	content := strings.Join(larkAccessReviewBlocks(ticket, scopes, true), "\n")
	for _, want := range []string{"Alice 查用戶 123 的提現紀錄", "**命中敏感欄位**（存取期限：10 分鐘）", "- acme_sys_main.t_user.email", "- acme_sys_main.t_user.phone"} {
		if !strings.Contains(content, want) {
			t.Fatalf("blocks %q missing %q", content, want)
		}
	}
	if strings.Count(content, "t_user.email") != 1 || strings.Contains(content, "t_user.id") {
		t.Fatalf("blocks must list each sensitive column once and no other column: %q", content)
	}
	// The detail card already shows the description; repeating it would push the SQL further down.
	if detail := strings.Join(larkAccessReviewBlocks(ticket, scopes, false), "\n"); strings.Contains(detail, "Alice") || !strings.Contains(detail, "t_user.phone") {
		t.Fatalf("detail blocks = %q, want columns without the description", detail)
	}
}

// A request without a reason must be visible as such, and other ticket types keep their short card.
func TestLarkAccessReviewBlocksOnlyForAccessTickets(t *testing.T) {
	queryAccess := larkAccessReviewBlocks(&model.Ticket{TicketType: model.TicketTypeQueryAccess}, nil, true)
	if len(queryAccess) != 1 || !strings.Contains(queryAccess[0], "未填寫") || strings.Contains(queryAccess[0], "敏感欄位") {
		t.Fatalf("query access blocks = %q, want only a missing-reason note", queryAccess)
	}
	// Expanding the card must not make the note disappear: the detail card only shows a description that exists.
	if detail := larkAccessReviewBlocks(&model.Ticket{TicketType: model.TicketTypeQueryAccess}, nil, false); len(detail) != 1 || !strings.Contains(detail[0], "未填寫") {
		t.Fatalf("detail blocks without a description = %q, want the missing-reason note", detail)
	}
	description := "加索引"
	if blocks := larkAccessReviewBlocks(&model.Ticket{TicketType: model.TicketTypeDDL, Description: &description}, nil, true); len(blocks) != 0 {
		t.Fatalf("ddl blocks = %q, want none", blocks)
	}
}

// A wide SELECT * must not push the approve / reject buttons off the card.
func TestLarkAccessReviewBlocksLimitColumns(t *testing.T) {
	scopes := []model.TicketScope{}
	for index := 0; index < larkSensitiveColumnsLimit+5; index++ {
		scopes = append(scopes, model.TicketScope{ColumnName: "c" + strconv.Itoa(index), IsSensitive: true})
	}
	description := "核對提現紀錄"
	blocks := larkAccessReviewBlocks(&model.Ticket{TicketType: model.TicketTypeSensitiveQueryAccess, Description: &description}, scopes, false)
	if len(blocks) != 1 || strings.Count(blocks[0], "\n- ") != larkSensitiveColumnsLimit || !strings.Contains(blocks[0], "另有 5 個欄位") {
		t.Fatalf("blocks = %q, want %d columns and a remainder note", blocks, larkSensitiveColumnsLimit)
	}
}
