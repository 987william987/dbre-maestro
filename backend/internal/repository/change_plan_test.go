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
