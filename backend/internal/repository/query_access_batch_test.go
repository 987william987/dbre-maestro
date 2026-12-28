package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

// Granting several tables at once must be all or nothing, and must not hand out a rule the subject already
// holds a second time: the admin is told which ones were already there instead.
func TestCreateManualRulesSkipsWhatTheSubjectAlreadyHoldsAndIsAllOrNothing(t *testing.T) {
	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	rule := func(subject uint64, table string) model.QueryAccessRule {
		return model.QueryAccessRule{SubjectType: model.QueryAccessSubjectTypeUser, SubjectID: subject, Effect: model.QueryAccessEffectAllow, ConnectionID: 3, DatabasePattern: "app", TablePattern: table, ExpiresAt: &expires}
	}
	held := sqlmock.NewRows([]string{"subject_type", "subject_id", "effect", "connection_id", "database_pattern", "table_pattern"}).AddRow("user", 7, "allow", 3, "app", "orders")
	open := func() (*QueryAccessRepo, sqlmock.Sqlmock) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return &QueryAccessRepo{db: sqlx.NewDb(db, "sqlmock")}, mock
	}

	repo, mock := open()
	mock.ExpectBegin()
	mock.ExpectQuery("FROM query_access_rules").WillReturnRows(held)
	mock.ExpectExec("INSERT INTO query_access_rules").WithArgs("user", uint64(7), "allow", uint64(3), "app", "users", &expires, uint64(1), uint64(1), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectExec("INSERT INTO query_access_rules").WithArgs("user", uint64(8), "allow", uint64(3), "app", "*", &expires, uint64(1), uint64(1), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(12, 1))
	mock.ExpectCommit()
	// "orders" is already held by user 7; "users" appears twice; an empty table means all tables.
	created, skipped, err := repo.CreateManualRules(context.Background(), []model.QueryAccessRule{rule(7, "orders"), rule(7, "users"), rule(7, " users "), rule(8, "")}, 1)
	if err != nil || len(created) != 2 || created[0].ID != 11 || created[1].TablePattern != "*" || len(skipped) != 2 || skipped[0].TablePattern != "orders" {
		t.Fatalf("created=%+v skipped=%+v err=%v", created, skipped, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	// The second insert fails: the first must not stay behind.
	repo, mock = open()
	mock.ExpectBegin()
	mock.ExpectQuery("FROM query_access_rules").WillReturnRows(sqlmock.NewRows([]string{"subject_type"}))
	mock.ExpectExec("INSERT INTO query_access_rules").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectExec("INSERT INTO query_access_rules").WillReturnError(errors.New("connection lost"))
	mock.ExpectRollback()
	if created, _, err := repo.CreateManualRules(context.Background(), []model.QueryAccessRule{rule(7, "a"), rule(7, "b")}, 1); err == nil || created != nil {
		t.Fatalf("a failed batch must create nothing: created=%+v err=%v", created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
