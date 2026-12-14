package handler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
)

func runCardBaseValue() map[string]any {
	return map[string]any{"ticket_id": uint64(3), "ticket_no": "TK-3", "card_stage": larkTicketCardStageExecution, "handled": false}
}

func actionNames(actions []notification.CardAction) string {
	names := make([]string, 0, len(actions))
	for _, action := range actions {
		names = append(names, action.Action)
	}
	return strings.Join(names, ",")
}

// While a tool runs, the card is the executor's remote control: it must offer exactly the controls that
// apply to the tool's state, carry the run version the server checks, and ask before a cancel.
func TestBuildLarkRunCardViewControlsFollowTheToolState(t *testing.T) {
	progress, phase, eta, throttle := 42.5, "copying rows", "3m10s", "max-load"
	executions := []model.TicketExecution{
		{ID: 11, Seq: 1, SQLStmt: "ALTER TABLE t ADD COLUMN a INT", Status: "completed"},
		{ID: 12, Seq: 2, SQLStmt: "ALTER TABLE t MODIFY v BIGINT", Status: "running"},
		{ID: 13, Seq: 3, SQLStmt: "ALTER TABLE t ADD INDEX i (v)", Status: "pending"},
	}
	run := model.OnlineDDLRun{ExecutionID: 12, Mode: onlineddl.ModeGhost, Status: onlineddl.StatusRunning, Version: 7,
		ProgressPercent: &progress, Phase: &phase, ETADisplay: &eta, ThrottleReason: &throttle}
	ticket := &model.Ticket{ID: 3, Status: model.TicketStatusExecuting}

	running := buildLarkRunCardView(ticket, executions, []model.OnlineDDLRun{run}, nil, 3, runCardBaseValue())
	if got := actionNames(running.actions); got != "ticket_stmt_pause,ticket_stmt_cancel,ticket_refresh" {
		t.Fatalf("running actions = %s", got)
	}
	if running.actions[0].Value["execution_id"] != uint64(12) || running.actions[0].Value["run_version"] != uint64(7) {
		t.Fatalf("pause value = %+v, want the statement and run version", running.actions[0].Value)
	}
	if running.actions[1].Confirm == nil || !strings.Contains(running.actions[1].Confirm.Text, "剩下的語句不會執行") {
		t.Fatalf("cancel must ask first and say what it means: %+v", running.actions[1].Confirm)
	}
	block := running.markdown()
	for _, want := range []string{"**執行進度**：已完成 1／3 句", "第 2 句｜gh-ost｜**執行中** 42.5%", "階段 copying rows", "預計剩餘 3m10s", "節流：max-load"} {
		if !strings.Contains(block, want) {
			t.Errorf("block %q does not contain %q", block, want)
		}
	}
	// Finished and waiting statements are counted, not listed.
	if strings.Contains(block, "ADD COLUMN a INT") || strings.Contains(block, "ADD INDEX i") {
		t.Errorf("only the statement in progress is listed: %q", block)
	}

	paused := run
	paused.Status = onlineddl.StatusPaused
	pausedView := buildLarkRunCardView(ticket, executions, []model.OnlineDDLRun{paused}, nil, 3, runCardBaseValue())
	if got := actionNames(pausedView.actions); got != "ticket_stmt_resume,ticket_stmt_cancel,ticket_refresh" {
		t.Fatalf("paused actions = %s", got)
	}
	if !strings.Contains(pausedView.markdown(), "**已暫停**") || pausedView.signature == running.signature {
		t.Fatalf("a paused tool must be shown as paused and re-render the card")
	}

	// Cards are patched only when the signature changes: a 5%% step does, a smaller move does not.
	nearby, further := 44.0, 47.0
	sameBucket, nextBucket := run, run
	sameBucket.ProgressPercent, nextBucket.ProgressPercent = &nearby, &further
	if buildLarkRunCardView(ticket, executions, []model.OnlineDDLRun{sameBucket}, nil, 3, runCardBaseValue()).signature != running.signature {
		t.Fatal("progress within the same 5% step must not re-render the card")
	}
	if buildLarkRunCardView(ticket, executions, []model.OnlineDDLRun{nextBucket}, nil, 3, runCardBaseValue()).signature == running.signature {
		t.Fatal("progress into the next 5% step must re-render the card")
	}
}

// A lock wait timeout is the one failure the executor can fix by trying again, so the card offers the retry
// with the attempts used so far; other failures and exhausted retries only show the error.
func TestBuildLarkRunCardViewOffersLockWaitRetry(t *testing.T) {
	lockWait := model.TicketExecutionInterruptionLockWaitTimeout
	message := "Error 1205: Lock wait timeout exceeded; try restarting transaction"
	failed := model.TicketExecution{ID: 21, Seq: 1, SQLStmt: "ALTER TABLE t ADD COLUMN a INT", Status: "failed", InterruptionReason: &lockWait, ErrorMsg: &message, LockWaitRetryCount: 1}
	ticket := &model.Ticket{ID: 3, Status: model.TicketStatusFailed}

	view := buildLarkRunCardView(ticket, []model.TicketExecution{failed}, nil, nil, 3, runCardBaseValue())
	if got := actionNames(view.actions); got != "ticket_stmt_retry_lock_wait" || view.actions[0].Text != "重試 #1（1/3）" || view.actions[0].Value["execution_id"] != uint64(21) {
		t.Fatalf("actions = %+v", view.actions)
	}
	if !strings.Contains(view.markdown(), "<font color='red'>**第 1 句｜原生｜失敗**</font>") || !strings.Contains(view.markdown(), "錯誤：Error 1205") {
		t.Fatalf("the failed statement must show its error: %q", view.markdown())
	}

	exhausted := failed
	exhausted.LockWaitRetryCount = 3
	if got := buildLarkRunCardView(ticket, []model.TicketExecution{exhausted}, nil, nil, 3, runCardBaseValue()); len(got.actions) != 0 {
		t.Fatalf("no retry once the limit is reached: %+v", got.actions)
	}
	other := failed
	other.InterruptionReason = nil
	if got := buildLarkRunCardView(ticket, []model.TicketExecution{other}, nil, nil, 3, runCardBaseValue()); len(got.actions) != 0 {
		t.Fatalf("no retry for other failures: %+v", got.actions)
	}
}

// A long ticket shows how far it got and the statement in progress, not every statement.
func TestBuildLarkRunCardViewCountsFinishedStatements(t *testing.T) {
	executions := make([]model.TicketExecution, 0, 20)
	for i := 1; i <= 20; i++ {
		status := "pending"
		if i < 12 {
			status = "completed"
		} else if i == 12 {
			status = "running"
		}
		executions = append(executions, model.TicketExecution{ID: uint64(i), Seq: i, SQLStmt: "ALTER TABLE t ADD COLUMN c INT", Status: status})
	}
	view := buildLarkRunCardView(&model.Ticket{Status: model.TicketStatusExecuting}, executions, nil, nil, 3, runCardBaseValue())
	block := view.markdown()
	if len(view.lines) != 1 || !strings.Contains(block, "**執行進度**：已完成 11／20 句") || !strings.Contains(block, "第 12 句｜原生｜**執行中**") {
		t.Fatalf("block = %q", block)
	}
}

// Lark asks for confirmation only when the button carries a confirm block; without it "取消" would fire at once.
func TestBuildCardContentRendersButtonConfirm(t *testing.T) {
	content := notification.BuildCardContent(notification.Card{Title: "t", Actions: []notification.CardAction{
		{Action: "a", Text: "取消", Value: map[string]any{"k": "v"}, Confirm: &notification.CardConfirm{Title: "確定取消？", Text: "說明"}},
		{Action: "b", Text: "暫停", Value: map[string]any{"k": "v"}},
	}})
	raw, _ := json.Marshal(content)
	if strings.Count(string(raw), `"confirm"`) != 1 || !strings.Contains(string(raw), "確定取消？") {
		t.Fatalf("card = %s", raw)
	}
}

// Lark refuses to update a message after 14 days; the card is re-sent a day early rather than left stale.
func TestLarkTicketCardTooOldToUpdate(t *testing.T) {
	now := time.Now()
	if larkTicketCardTooOldToUpdate(now.Add(-12*24*time.Hour), now) {
		t.Fatal("a 12 day old card can still be updated")
	}
	if !larkTicketCardTooOldToUpdate(now.Add(-13*24*time.Hour-time.Minute), now) {
		t.Fatal("a card older than 13 days must be sent again")
	}
	if larkTicketCardTooOldToUpdate(time.Time{}, now) {
		t.Fatal("a record without a send time is updated in place")
	}
}

// Button values come back from Lark as JSON numbers or strings depending on the callback path.
func TestUintFromAny(t *testing.T) {
	for value, want := range map[any]uint64{float64(12): 12, "34": 34, json.Number("56"): 56, uint64(7): 7, "x": 0, float64(-1): 0} {
		if got := uintFromAny(value); got != want {
			t.Errorf("uintFromAny(%v) = %d, want %d", value, got, want)
		}
	}
	if uintFromAny(nil) != 0 {
		t.Error("nil must be 0")
	}
}

// A statement stopped by a failed dry-run was never sent to the database, so the card offers a retry: it
// runs the dry-run again (the cause may be gone, e.g. the statement it depended on has run). Without it the
// executor would have to open the platform just to try again.
func TestBuildLarkRunCardViewOffersRetryAfterFailedDryRun(t *testing.T) {
	dryRunFailed := model.TicketExecutionInterruptionDryRunFailed
	message := "Statement #4 was not run: The gh-ost dry-run failed"
	executions := []model.TicketExecution{
		{ID: 41, Seq: 3, SQLStmt: "ALTER TABLE t ADD COLUMN c INT", Status: "completed"},
		{ID: 42, Seq: 4, SQLStmt: "ALTER TABLE t ADD INDEX i (c)", Status: "failed", InterruptionReason: &dryRunFailed, ErrorMsg: &message},
	}
	for _, status := range []model.TicketStatus{model.TicketStatusFailed, model.TicketStatusExecuting} {
		view := buildLarkRunCardView(&model.Ticket{ID: 3, Status: status}, executions, nil, nil, 3, runCardBaseValue())
		var retry *notification.CardAction
		for i := range view.actions {
			if view.actions[i].Action == larkTicketActionStmtRetryDryRun {
				retry = &view.actions[i]
			}
		}
		if retry == nil || retry.Text != "重試 #4" || retry.Value["execution_id"] != uint64(42) {
			t.Fatalf("ticket %s: actions = %+v, want a retry for statement #4", status, view.actions)
		}
	}
	done := buildLarkRunCardView(&model.Ticket{ID: 3, Status: model.TicketStatusCompleted}, executions, nil, nil, 3, runCardBaseValue())
	for _, action := range done.actions {
		if action.Action == larkTicketActionStmtRetryDryRun {
			t.Fatal("a finished ticket offers no retry")
		}
	}
}

// A card retry after a lock wait timeout runs only when the pre-flight check found nothing: a check that
// could not finish (timeout, unreachable target) used to retry straight away, unlike Execute, so the retry
// could queue behind the same long transaction again.
func TestLarkCardRetryLockWaitNeedsAClearCheck(t *testing.T) {
	cases := []struct {
		name     string
		result   ddlPrecheckResult
		checkErr error
		want     string
	}{
		{"no lock holder", ddlPrecheckResult{Status: ddlPrecheckStatusClear}, nil, ""},
		{"database without a pre-flight check", ddlPrecheckResult{}, errDDLPrecheckUnsupportedDB, ""},
		{"lock holder found", ddlPrecheckResult{Status: ddlPrecheckStatusWarning}, nil, "仍有 MDL 持有者或長交易"},
		{"check did not finish", ddlPrecheckResult{Status: ddlPrecheckStatusUnavailable}, nil, "無法確認目標表上是否有鎖"},
		{"check failed", ddlPrecheckResult{}, errors.New("dial tcp: timeout"), "無法確認目標表上是否有鎖"},
	}
	for _, tc := range cases {
		err := larkCardRetryLockWaitRefusal(tc.result, tc.checkErr)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: card must retry, got %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: error = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}
}

// Lark cannot update a card older than 14 days, so the ticket is sent again as a new card. That send finishes
// in the background; until then (and forever, when it fails) the old record must not trigger another send on
// each sync, which used to repeat the card and an in-app notification every 30 seconds while a tool ran.
func TestOutdatedLarkTicketCardIsReplacedOnlyOnce(t *testing.T) {
	if larkTicketCardNeedsSync(repository.LarkTicketCard{LastTicketStatus: larkTicketCardReplaced}, "executing") {
		t.Fatal("a replaced card must not be synced (or sent) again")
	}
	if !larkTicketCardNeedsSync(repository.LarkTicketCard{LastTicketStatus: "pending_execution"}, "executing") {
		t.Fatal("a card showing an older state must be synced")
	}
	if larkTicketCardNeedsSync(repository.LarkTicketCard{LastTicketStatus: "executing"}, "executing") {
		t.Fatal("a card already showing the state must not be synced")
	}

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &TicketHandler{notifRepo: repository.NewNotificationRepo(sqlx.NewDb(db, "mysql"))}
	// A finished ticket is not sent again; its outdated card is retired once.
	mock.ExpectExec(`UPDATE lark_ticket_cards SET last_ticket_status = \?`).WithArgs(larkTicketCardReplaced, sqlmock.AnyArg(), uint64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	h.resendLarkTicketCard(context.Background(), &model.Ticket{ID: 1, Status: model.TicketStatusCompleted}, repository.LarkTicketCard{ID: 7, LastTicketStatus: "executing"}, larkTicketCardStageExecution)
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
