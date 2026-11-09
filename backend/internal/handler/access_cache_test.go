package handler

import (
	"context"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
)

// The ticket list checked visibility ticket by ticket and re-read the same user's auth groups each time
// (19s on production). Within one request the data must be read once; outside a request cache every call
// still reads the database, so other endpoints see no change.
func TestAccessCacheReadsAuthGroupsOncePerRequest(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := repository.NewUserRepo(sqlx.NewDb(db, "sqlmock"))
	groupRows := func() *sqlmock.Rows { return sqlmock.NewRows([]string{"auth_group"}).AddRow("developer") }

	mock.ExpectQuery("SELECT DISTINCT auth_group").WillReturnRows(groupRows())
	ctx := withAccessCache(context.Background())
	for range 3 {
		groups, err := cachedAuthGroups(ctx, users, 7)
		if err != nil || len(groups) != 1 || groups[0] != model.AuthGroup("developer") {
			t.Fatalf("groups = %v, err = %v", groups, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("cached request: %v", err)
	}

	mock.ExpectQuery("SELECT DISTINCT auth_group").WillReturnRows(groupRows())
	mock.ExpectQuery("SELECT DISTINCT auth_group").WillReturnRows(groupRows())
	for range 2 {
		if _, err := cachedAuthGroups(context.Background(), users, 7); err != nil {
			t.Fatal(err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("uncached calls must each read the database: %v", err)
	}
}

type countingSnapshotReader struct{ calls int }

func (r *countingSnapshotReader) GetWorkflowSnapshot(context.Context, uint64) (*model.TicketWorkflowSnapshot, error) {
	r.calls++
	return nil, nil
}

// A ticket without a snapshot (nil) must be cached too, or every check on it would query again.
func TestAccessCacheCachesMissingWorkflowSnapshot(t *testing.T) {
	reader := &countingSnapshotReader{}
	ctx := withAccessCache(context.Background())
	for range 3 {
		if _, err := cachedWorkflowSnapshot(ctx, reader, 42); err != nil {
			t.Fatal(err)
		}
	}
	if reader.calls != 1 {
		t.Fatalf("snapshot reads = %d, want 1", reader.calls)
	}
}

// The list read one workflow snapshot per candidate ticket; after a batch prefetch the per-ticket reads,
// including tickets with no snapshot, must be served without further queries.
func TestPrefetchWorkflowSnapshotsServesPerTicketReads(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tickets := repository.NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	columns := []string{"ticket_id", "workflow_rule_id", "workflow_rule_name", "approval_enabled", "execution_mode", "approval_user_ids", "executor_user_ids", "admin_user_ids", "error_code", "error_message", "resolution_trace", "resolved_at", "created_at", "updated_at"}
	now := time.Now()
	mock.ExpectQuery("FROM ticket_workflow_snapshots WHERE ticket_id IN").
		WithArgs(1, 2).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(1, nil, "rule", true, "manual", "[10]", "[]", "[]", "", "", "", now, now, now))

	ctx := withAccessCache(context.Background())
	if err := prefetchWorkflowSnapshots(ctx, tickets, []uint64{1, 2}); err != nil {
		t.Fatal(err)
	}
	first, err := cachedWorkflowSnapshot(ctx, tickets, 1)
	if err != nil || first == nil || len(first.ApprovalUserIDs) != 1 || first.ApprovalUserIDs[0] != 10 {
		t.Fatalf("snapshot 1 = %+v, err = %v", first, err)
	}
	if missing, err := cachedWorkflowSnapshot(ctx, tickets, 2); err != nil || missing != nil {
		t.Fatalf("snapshot 2 = %+v, err = %v, want cached nil", missing, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
