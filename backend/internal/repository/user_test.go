package repository

import (
	"context"
	"reflect"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

func TestUserRepoListUserRelationsLoadsEffectiveAccessInFixedQueries(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewUserRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectQuery(`(?s)SELECT DISTINCT user_id, group_key AS value.*user_auth_groups.*auth_group_memberships.*expires_at >`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "value"}).
			AddRow(7, "developer").
			AddRow(7, "reviewer"))
	mock.ExpectQuery(`(?s)SELECT up.user_id, p.permission_key AS value.*user_permissions`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "value"}).AddRow(7, "tickets.read"))
	mock.ExpectQuery(`(?s)SELECT DISTINCT user_id, permission_key AS value.*is_protected=1.*is_all_permissions=1`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "value"}).
			AddRow(7, "tickets.read").
			AddRow(8, "users.write"))
	mock.ExpectQuery(`(?s)SELECT DISTINCT user_id, db_connection_id AS value.*deleted_at IS NULL.*is_protected=1.*is_all_permissions=1`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "value"}).
			AddRow(7, 3).
			AddRow(7, 9).
			AddRow(8, 3))

	relations, err := repo.ListUserRelations(context.Background())
	if err != nil {
		t.Fatalf("ListUserRelations() error = %v", err)
	}
	if got, want := relations.AuthGroups[7], []model.AuthGroup{"developer", "reviewer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AuthGroups[7] = %#v, want %#v", got, want)
	}
	if got, want := relations.DirectPermissions[7], []string{"tickets.read"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DirectPermissions[7] = %#v, want %#v", got, want)
	}
	if got, want := relations.Permissions[8], []string{"users.write"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Permissions[8] = %#v, want %#v", got, want)
	}
	if got, want := relations.DBConnectionIDs[7], []uint64{3, 9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DBConnectionIDs[7] = %#v, want %#v", got, want)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestUserRepoUpdateLarkUnionIDSkipsAlreadyBoundUnionRecipient(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewUserRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE users
		SET lark_union_id = ?, lark_recipient_type = 'union_id', updated_at = ?
		WHERE id = ? AND (lark_union_id = '' OR (lark_union_id = ? AND lark_recipient_type <> 'union_id'))
	`)).
		WithArgs("on_union", sqlmock.AnyArg(), uint64(42), "on_union").
		WillReturnResult(sqlmock.NewResult(0, 0))

	updated, err := repo.UpdateLarkUnionID(context.Background(), 42, "on_union")
	if err != nil {
		t.Fatalf("UpdateLarkUnionID() error = %v", err)
	}
	if updated {
		t.Fatalf("UpdateLarkUnionID() updated = true, want false for already-bound union recipient")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}
