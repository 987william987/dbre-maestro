package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

func TestChangePlanCreateRejectsUnsupportedTicketTypeBeforePersistence(t *testing.T) {
	repo := NewChangePlanRepo(nil)
	_, err := repo.Create(context.Background(), ChangePlanCreateInput{
		Title: "release", SubmitterID: 1,
		Stages: []ChangePlanStageInput{{Position: 1, Name: "stage", Items: []ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeRedisCommand, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: "SET key value"}}}},
	})
	if !errors.Is(err, ErrInvalidChangePlan) {
		t.Fatalf("Create() error = %v, want ErrInvalidChangePlan", err)
	}
}

func TestChangePlanCreateRejectsNonContiguousStageOrder(t *testing.T) {
	repo := NewChangePlanRepo(nil)
	_, err := repo.Create(context.Background(), ChangePlanCreateInput{Title: "release", SubmitterID: 1, Stages: []ChangePlanStageInput{{Position: 2, Items: []ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDDL, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: "CREATE TABLE t(id int)"}}}}})
	if !errors.Is(err, ErrInvalidChangePlan) {
		t.Fatalf("Create() error = %v, want ErrInvalidChangePlan", err)
	}
}

func TestChangePlanCreateRejectsMultipleItemsInOneStageBeforePersistence(t *testing.T) {
	repo := NewChangePlanRepo(nil)
	item := ChangePlanItemInput{Position: 1, TicketType: model.TicketTypeDDL, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: "CREATE TABLE t(id int)"}
	second := item
	second.Position = 2
	second.Title = "second change"
	_, err := repo.Create(context.Background(), ChangePlanCreateInput{Title: "release", SubmitterID: 1, Stages: []ChangePlanStageInput{{Position: 1, Items: []ChangePlanItemInput{item, second}}}})
	if !errors.Is(err, ErrInvalidChangePlan) {
		t.Fatalf("Create() error = %v, want ErrInvalidChangePlan because one stage must map to one child ticket", err)
	}
}

func TestChangePlanCreateRejectsInvalidReviewSnapshotBeforePersistence(t *testing.T) {
	repo := NewChangePlanRepo(nil)
	_, err := repo.Create(context.Background(), ChangePlanCreateInput{
		Title: "release", SubmitterID: 1,
		Stages: []ChangePlanStageInput{{Position: 1, Name: "stage", Items: []ChangePlanItemInput{{
			Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: "UPDATE t SET id=1",
			ReviewSnapshots: []model.ChangePlanReviewSnapshot{{StatementSeq: 1, ReviewedSQLSHA256: strings.Repeat("a", 64), ReviewMode: "prospective", ReviewStatus: "passed", ScanRowsConfidence: "untrusted", RequiresExecutionPrecheck: false}},
		}}}},
	})
	if !errors.Is(err, ErrInvalidChangePlan) {
		t.Fatalf("Create() error = %v, want ErrInvalidChangePlan", err)
	}
}

func TestChangePlanCreateRollsBackWhenReviewSnapshotCannotBePersisted(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO change_plans`).WillReturnResult(sqlmock.NewResult(7, 1))
	mock.ExpectExec(`INSERT INTO change_plan_stages`).WillReturnResult(sqlmock.NewResult(8, 1))
	mock.ExpectExec(`INSERT INTO change_plan_items`).WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectExec(`INSERT INTO change_plan_review_snapshots`).WillReturnError(errors.New("snapshot insert failed"))
	mock.ExpectRollback()
	_, err = repo.Create(context.Background(), ChangePlanCreateInput{Title: "release", SubmitterID: 1, Stages: []ChangePlanStageInput{{Position: 1, Name: "stage", Items: []ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: "UPDATE t SET id=1", ReviewSnapshots: []model.ChangePlanReviewSnapshot{{StatementSeq: 1, ReviewedSQLSHA256: strings.Repeat("a", 64), ReviewMode: "real", ReviewStatus: "passed", ScanRowsConfidence: "trusted"}}}}}}})
	if err == nil || !strings.Contains(err.Error(), "snapshot insert failed") {
		t.Fatalf("Create() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanGetByIDAlwaysScopesToOwner(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectQuery(`SELECT p\.\*,u\.username AS submitter_name,.*source_plan_no,.*continued_by_plan_id,.*continued_by_plan_no.*FROM change_plans p JOIN users u ON u\.id=p\.submitter_id WHERE p\.id=\? AND p\.submitter_id=\?`).WithArgs(uint64(9), uint64(3)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	plan, err := repo.GetOwnedByID(context.Background(), 9, 3)
	if err != nil || plan != nil {
		t.Fatalf("GetOwnedByID() = %#v, %v; want nil, nil", plan, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanSubmitUsesConditionalOwnerTransition(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='active'.*submitter_id=\? AND status='draft' AND preview_hash=\?`).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), uint64(9), uint64(3), "hash").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	ok, err := repo.Submit(context.Background(), 9, 3, "hash")
	if err != nil || ok {
		t.Fatalf("Submit() = %v, %v; want false, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanRetryNeedsAdminAttentionActivatesPlanAndStageAtomically(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='active'.*status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status='active'.*status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(4), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_items SET status=CASE`).WithArgs(sqlmock.AnyArg(), uint64(4)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ok, err := repo.RetryNeedsAdminAttention(context.Background(), 9, 4)
	if err != nil || !ok {
		t.Fatalf("RetryNeedsAdminAttention() = %v, %v; want true, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanRetryNeedsAdminAttentionRejectsEveryOtherPlanStatus(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='active'.*status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ok, err := repo.RetryNeedsAdminAttention(context.Background(), 9, 4)
	if err != nil || ok {
		t.Fatalf("RetryNeedsAdminAttention() = %v, %v; failed, withdrawn, and legacy blocked plans must remain terminal/non-retryable", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanRetryNeedsAdminAttentionRollsBackWhenStageChangedConcurrently(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='active'.*status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status='active'.*status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(4), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ok, err := repo.RetryNeedsAdminAttention(context.Background(), 9, 4)
	if err != nil || ok {
		t.Fatalf("RetryNeedsAdminAttention() = %v, %v; plan transition must roll back when its stage cannot transition", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanTerminalizeFailedClosesOnlyPendingChildrenAndAuditsAsSystem(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	stage := uint(2)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id,plan_no,status FROM change_plans.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "plan_no", "status"}).AddRow(9, "CP-009", "active"))
	mock.ExpectQuery(`SELECT t.id,t.ticket_no,t.status.*change_plan_id=\?.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_no", "status"}).
		AddRow(11, "TK-11", model.TicketStatusPendingReview).
		AddRow(12, "TK-12", model.TicketStatusApproved).
		AddRow(13, "TK-13", model.TicketStatusExecuting).
		AddRow(14, "TK-14", model.TicketStatusCompleted).
		AddRow(15, "TK-15", model.TicketStatusPendingExecution).
		AddRow(16, "TK-16", model.TicketStatusFailed).
		AddRow(17, "TK-17", model.TicketStatusRejected).
		AddRow(18, "TK-18", model.TicketStatusWithdrawn).
		AddRow(19, "TK-19", model.TicketStatusStopped).
		AddRow(20, "TK-20", model.TicketStatusInterrupted))
	mock.ExpectExec(`UPDATE tickets SET status=\?,.*source_change_plan_item_id IN`).WithArgs(model.TicketStatusWithdrawn, sqlmock.AnyArg(), "Automatically withdrawn because Change Plan CP-009 failed at Stage 2.", sqlmock.AnyArg(), uint64(11), model.TicketStatusPendingReview, uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO audit_logs.*'system'`).WithArgs("ticket_withdraw", uint64(11), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`UPDATE tickets SET status=\?,.*source_change_plan_item_id IN`).WithArgs(model.TicketStatusRejected, sqlmock.AnyArg(), "Automatically rejected because Change Plan CP-009 failed at Stage 2.", "Automatically rejected because Change Plan CP-009 failed at Stage 2.", sqlmock.AnyArg(), uint64(12), model.TicketStatusApproved, uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO audit_logs.*'system'`).WithArgs("ticket_reject", uint64(12), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(2, 1))
	mock.ExpectExec(`UPDATE tickets SET status=\?,.*source_change_plan_item_id IN`).WithArgs(model.TicketStatusRejected, sqlmock.AnyArg(), "Automatically rejected because Change Plan CP-009 failed at Stage 2.", "Automatically rejected because Change Plan CP-009 failed at Stage 2.", sqlmock.AnyArg(), uint64(15), model.TicketStatusPendingExecution, uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO audit_logs.*'system'`).WithArgs("ticket_reject", uint64(15), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(4, 1))
	mock.ExpectExec(`UPDATE change_plans SET status=\?`).WithArgs(model.ChangePlanStatusFailed, "upstream_ticket_blocked", "upstream ticket did not complete successfully", sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status=\?`).WithArgs(model.ChangePlanStatusFailed, sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO audit_logs.*'system'`).WithArgs("change_plan_failed", uint64(9), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectCommit()

	result, err := repo.Terminalize(context.Background(), ChangePlanTerminalizeInput{PlanID: 9, TargetStatus: model.ChangePlanStatusFailed, FailedStagePosition: &stage, StableErrorCode: "upstream_ticket_blocked", ErrorSummary: "upstream ticket did not complete successfully"})
	if err != nil || len(result.ChangedTickets) != 3 || result.ChangedTickets[0].ToStatus != model.TicketStatusWithdrawn || result.ChangedTickets[1].ToStatus != model.TicketStatusRejected || result.ChangedTickets[2].ToStatus != model.TicketStatusRejected {
		t.Fatalf("Terminalize() = %#v, %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanTerminalizeWithdrawRejectsExecutingChildWithoutMutation(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id,plan_no,status FROM change_plans.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "plan_no", "status"}).AddRow(9, "CP-009", "active"))
	mock.ExpectQuery(`SELECT t.id,t.ticket_no,t.status.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_no", "status"}).AddRow(13, "TK-13", model.TicketStatusExecuting))
	mock.ExpectRollback()

	result, err := repo.Terminalize(context.Background(), ChangePlanTerminalizeInput{PlanID: 9, TargetStatus: model.ChangePlanStatusWithdrawn})
	if result != nil || !errors.Is(err, ErrChangePlanExecutingChild) {
		t.Fatalf("Terminalize() = %#v, %v; want executing-child conflict", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanTerminalizeIsIdempotentOnlyForTheSameTerminalStatus(t *testing.T) {
	for _, tt := range []struct {
		name       string
		stored     model.ChangePlanStatus
		target     model.ChangePlanStatus
		wantCommit bool
	}{
		{name: "same failed status", stored: model.ChangePlanStatusFailed, target: model.ChangePlanStatusFailed, wantCommit: true},
		{name: "terminal status cannot be rewritten", stored: model.ChangePlanStatusWithdrawn, target: model.ChangePlanStatusFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rawDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer rawDB.Close()
			repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT id,plan_no,status FROM change_plans.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "plan_no", "status"}).AddRow(9, "CP-009", tt.stored))
			if tt.wantCommit {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			result, err := repo.Terminalize(context.Background(), ChangePlanTerminalizeInput{PlanID: 9, TargetStatus: tt.target})
			if tt.wantCommit && (err != nil || result == nil || result.TargetStatus != tt.target) {
				t.Fatalf("Terminalize() = %#v, %v; want idempotent success", result, err)
			}
			if !tt.wantCommit && (result != nil || !errors.Is(err, ErrChangePlanTerminalConflict)) {
				t.Fatalf("Terminalize() = %#v, %v; want immutable terminal conflict", result, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestChangePlanMarkNeedsAdminAttentionPausesOnlyTheCurrentPlanScope(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plan_items i JOIN change_plan_stages`).WithArgs("connection_scope_revoked", "scope revoked", sqlmock.AnyArg(), uint64(10), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status='needs_admin_attention'`).WithArgs(sqlmock.AnyArg(), uint64(4), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plans SET status='needs_admin_attention'`).WithArgs("connection_scope_revoked", "scope revoked", sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO audit_logs.*change_plan_needs_admin_attention`).WithArgs(uint64(9), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	if err := repo.MarkNeedsAdminAttention(context.Background(), 9, 4, 10, "connection_scope_revoked", "scope revoked"); err != nil {
		t.Fatalf("MarkNeedsAdminAttention() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanMarkNeedsAdminAttentionRollsBackWhenStageNoLongerMatches(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plan_stages SET status='needs_admin_attention'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	err = repo.MarkNeedsAdminAttention(context.Background(), 9, 4, 0, "future_unknown", "unknown")
	if !errors.Is(err, ErrChangePlanTerminalConflict) {
		t.Fatalf("MarkNeedsAdminAttention() error = %v, want terminal conflict", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanMarkNeedsAdminAttentionHandlesMissingCurrentStage(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='needs_admin_attention'`).WithArgs("materialization_failed", "current stage is missing", sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO audit_logs.*change_plan_needs_admin_attention`).WithArgs(uint64(9), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	if err := repo.MarkNeedsAdminAttention(context.Background(), 9, 0, 0, "materialization_failed", "current stage is missing"); err != nil {
		t.Fatalf("MarkNeedsAdminAttention() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanSubmitActivatesStageAndItemsAtomically(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plans SET status='active'`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status=CASE`).WithArgs(sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE change_plan_items i JOIN change_plan_stages`).WithArgs(sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()
	ok, err := repo.Submit(context.Background(), 9, 3, "hash")
	if err != nil || !ok {
		t.Fatalf("Submit() = %v, %v; want true, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestChangePlanClaimItemIsConditional(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewChangePlanRepo(sqlx.NewDb(rawDB, "sqlmock"))
	mock.ExpectExec(`UPDATE change_plan_items i JOIN change_plan_stages.*i.status='waiting_dependency'.*i.ticket_id IS NULL`).WithArgs(sqlmock.AnyArg(), uint64(10), uint64(2), uint64(1), uint(1), uint(1)).WillReturnResult(sqlmock.NewResult(0, 0))
	claimed, err := repo.ClaimItem(context.Background(), 1, 2, 10, 1)
	if err != nil || claimed {
		t.Fatalf("ClaimItem()=%v,%v; want false,nil", claimed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTicketCreateRollsBackWhenChangePlanItemCannotBeLinked(t *testing.T) {
	rawDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	repo := NewTicketRepo(sqlx.NewDb(rawDB, "sqlmock"))
	itemID := uint64(10)
	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO tickets`).WillReturnResult(sqlmock.NewResult(99, 1))
	mock.ExpectExec(`UPDATE change_plan_items SET ticket_id=\?,status='ticket_created'`).WithArgs(int64(99), sqlmock.AnyArg(), itemID).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	_, err = repo.CreateWithScopes(context.Background(), &model.Ticket{Title: "change", SQLContent: "CREATE TABLE t(id INT)", TicketType: model.TicketTypeDDL, SubmitterID: 7, SourceChangePlanItemID: &itemID}, nil)
	if err == nil || !strings.Contains(err.Error(), "item is not materializing") {
		t.Fatalf("CreateWithScopes() error=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
