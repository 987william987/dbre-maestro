package handler

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/repository"
)

const (
	larkTicketActionExecuteConfirmed = "ticket_execute_confirmed"
	// shortcut: Lark drops a card callback after 3 s, so the card waits at most 2 s for the check and shows a
	// slower check as unavailable; move to a background check plus a card update if that happens often.
	larkCardDDLPrecheckTimeout = 2 * time.Second
	larkCardDDLPrecheckListMax = 5
	// A "仍要執行" older than this checks again instead of executing on a stale result.
	larkCardDDLPrecheckMaxAge = 10 * time.Minute
)

// larkCardDDLPrecheck runs the web's native-DDL pre-flight check before a card Execute of a MySQL DDL ticket.
// A clear check, or a "仍要執行" on a recent warning, lets the execution go on (stop=false). Anything else
// answers with a card that shows the result and asks the executor to execute anyway or cancel.
func (h *TicketHandler) larkCardDDLPrecheck(ctx context.Context, action larkCardActionRequest, userID uint64, username string) (map[string]any, bool) {
	ticket, err := h.resolveTicketByRef(ctx, action.Ticket)
	if err != nil || ticket == nil || ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil {
		return nil, false // Execute reports these cases itself.
	}
	now := time.Now()
	if action.Action == larkTicketActionExecuteConfirmed && larkCardPrecheckIsRecent(action.PrecheckAt, now) {
		return nil, false
	}
	permissions, err := h.users.GetEffectivePermissionKeys(ctx, userID)
	if err != nil {
		return nil, false
	}
	actionCtx := context.WithValue(ctx, middleware.CtxUserID, userID)
	actionCtx = context.WithValue(actionCtx, middleware.CtxUsername, username)
	actionCtx = context.WithValue(actionCtx, middleware.CtxPermissions, permissions)
	// Lock holders and long transactions are shown only to an executor; Execute rejects everyone else.
	if allowed, err := h.canExecuteTicket(actionCtx, ticket, userID); err != nil || !allowed {
		return nil, false
	}
	result, threshold, checkErr := h.computeDDLPrecheck(actionCtx, ticket, 0, larkCardDDLPrecheckTimeout)
	if !larkCardPrecheckNeedsConfirm(result, checkErr) {
		return nil, false
	}
	if checkErr == nil {
		h.auditDDLPrecheckWarning(actionCtx, ticket, userID, username, "", result, threshold, 0)
	}
	card := buildLarkDDLPrecheckCard(actionCtx, h.dbConns, h.users, h.appBaseURL, ticket, h.ticketStateLabel(ticket.Status), result, checkErr, now)
	resp := larkCardToast("warning", "執行前檢查有警告，請確認後再執行。")
	resp["card"] = notification.BuildCardContent(*card)
	return resp, true
}

// larkCardPrecheckNeedsConfirm: a clear check executes; PostgreSQL and other non-MySQL DDL has no
// pre-flight check, so it executes without a warning card; everything else asks the executor.
func larkCardPrecheckNeedsConfirm(result ddlPrecheckResult, checkErr error) bool {
	if errors.Is(checkErr, errDDLPrecheckUnsupportedDB) {
		return false
	}
	return checkErr != nil || result.Status != ddlPrecheckStatusClear
}

// larkCardPrecheckIsRecent: the time only decides whether to check again, never whether the user may execute.
func larkCardPrecheckIsRecent(precheckAt string, now time.Time) bool {
	seconds, err := strconv.ParseInt(precheckAt, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(seconds, 0))
	return age >= 0 && age <= larkCardDDLPrecheckMaxAge
}

func buildLarkDDLPrecheckCard(
	ctx context.Context,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	appBaseURL string,
	ticket *model.Ticket,
	statusLabel string,
	result ddlPrecheckResult,
	checkErr error,
	checkedAt time.Time,
) *notification.Card {
	value := larkTicketCardActionValue(ticket, larkTicketCardStageExecution, false)
	confirmValue := cloneLarkCardActionValue(value)
	confirmValue["precheck_at"] = strconv.FormatInt(checkedAt.Unix(), 10)
	return &notification.Card{
		Title:          "執行前檢查有警告",
		Template:       "red",
		Fields:         buildLarkTicketSummaryFields(ctx, dbConns, users, appBaseURL, ticket, statusLabel),
		MarkdownBlocks: []string{larkDDLPrecheckSummary(result, checkErr)},
		Actions: []notification.CardAction{
			{Action: larkTicketActionExecuteConfirmed, Text: "仍要執行", Type: "danger", Value: confirmValue},
			// Cancel shows the normal summary card with Execute again.
			{Action: larkTicketActionHideDetails, Text: "取消", Type: "default", Value: value},
		},
	}
}

func larkDDLPrecheckSummary(result ddlPrecheckResult, checkErr error) string {
	var b strings.Builder
	b.WriteString("**執行前檢查**\n")
	if checkErr != nil {
		fmt.Fprintf(&b, "檢查無法執行：%s\n", escapeLarkCardText(checkErr.Error()))
	}
	if n := len(result.LockHolders); n > 0 {
		fmt.Fprintf(&b, "目標表有 %d 個 MDL 持有者：\n", n)
		for i, holder := range result.LockHolders {
			if i == larkCardDDLPrecheckListMax {
				fmt.Fprintf(&b, "- 另有 %d 個，見工單網頁\n", n-i)
				break
			}
			fmt.Fprintf(&b, "- thread %d，%s@%s，%s.%s，%s，%d 秒\n", holder.ThreadID, escapeLarkCardText(holder.User), escapeLarkCardText(holder.Host),
				escapeLarkCardText(holder.Database), escapeLarkCardText(holder.Table), escapeLarkCardText(holder.LockType), holder.TimeSeconds)
		}
	}
	if n := len(result.LongTransactions); n > 0 {
		fmt.Fprintf(&b, "有 %d 個超過 %d 秒的長交易：\n", n, result.LongTransactionThresholdSeconds)
		for i, trx := range result.LongTransactions {
			if i == larkCardDDLPrecheckListMax {
				fmt.Fprintf(&b, "- 另有 %d 個，見工單網頁\n", n-i)
				break
			}
			fmt.Fprintf(&b, "- thread %d，%s@%s，已 %d 秒\n", trx.ThreadID, escapeLarkCardText(trx.User), escapeLarkCardText(trx.Host), trx.AgeSeconds)
		}
	}
	for _, item := range result.Unavailable {
		check := "長交易"
		if item.Check == ddlPrecheckCheckMetadataLocks {
			check = "MDL 持有者"
		}
		detail := item.Detail
		if len([]rune(detail)) > 200 {
			detail = string([]rune(detail)[:200]) + "…"
		}
		fmt.Fprintf(&b, "- 無法檢查%s（%s）%s\n", check, item.Reason, escapeLarkCardText(detail))
	}
	b.WriteString("詳細結果見工單網頁。")
	return b.String()
}
