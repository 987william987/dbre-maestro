package handler

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"

	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// A change plan is visible to its submitter and to full-queue viewers (admin,
// DBA, all-permissions); only they may be told it changed.
func TestPublishChangePlanUpdateReachesOwnerAndFullQueueViewers(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.MatchExpectationsInOrder(false)
	for _, id := range []uint64{8, 9} {
		mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"id", "is_protected", "is_active"}).AddRow(id, false, true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	}
	mock.ExpectQuery(`SELECT DISTINCT auth_group`).WithArgs(uint64(8), sqlmock.AnyArg(), uint64(8), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"auth_group"}).AddRow("dba"))
	mock.ExpectQuery(`SELECT DISTINCT auth_group`).WithArgs(uint64(9), sqlmock.AnyArg(), uint64(9), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"auth_group"}).AddRow("developer"))

	broker := realtime.NewBroker()
	owner, cancelOwner := broker.Subscribe(7, 2)
	defer cancelOwner()
	dba, cancelDBA := broker.Subscribe(8, 2)
	defer cancelDBA()
	developer, cancelDeveloper := broker.Subscribe(9, 2)
	defer cancelDeveloper()
	h := &TicketHandler{broker: broker, users: repository.NewUserRepo(sqlx.NewDb(db, "sqlmock"))}

	h.publishChangePlanUpdate(context.Background(), 31, 7)

	for name, stream := range map[string]<-chan realtime.Event{"owner": owner, "dba": dba} {
		select {
		case event := <-stream:
			if event.Type != "change_plan.updated" || string(event.Data) != `{"plan_id":31}` {
				t.Fatalf("%s event=%s %s", name, event.Type, event.Data)
			}
		default:
			t.Fatalf("%s got no event", name)
		}
	}
	select {
	case event := <-developer:
		t.Fatalf("developer who cannot open the plan got %s", event.Type)
	default:
	}
}
