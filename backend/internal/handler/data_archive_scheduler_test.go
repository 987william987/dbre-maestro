package handler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

func dueCronTask(dueAt time.Time) model.DataArchiveTask {
	task := *storedPurgeTask("`status`=5", ordersSchemaSHA())
	cron := "0 3 * * *"
	task.ScheduleType, task.CronExpression, task.Timezone, task.NextRunAt, task.IsActive, task.UpdatedBy = "cron", &cron, "UTC", &dueAt, true, 7
	return task
}

// A due task with everything still valid queues one scheduled run and moves
// its next run to the following cron time.
func TestDataArchiveSchedulerTriggersDueTask(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.due = []model.DataArchiveTask{dueCronTask(time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC))}
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	h.handler.RunDueSchedules(context.Background())
	if len(h.store.runInputs) != 1 || h.store.runInputs[0].TriggerType != "schedule" || h.store.runInputs[0].TriggeredBy != nil {
		t.Fatalf("runs=%+v skipped=%v", h.store.runInputs, h.store.skipped)
	}
	if len(h.store.claims) != 1 || !h.store.claims[0].Equal(time.Date(2026, 10, 22, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("next run=%v", h.store.claims)
	}
}

// Missed due times while the server was down produce one run, not a backlog.
func TestDataArchiveSchedulerCollapsesMissedRuns(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.due = []model.DataArchiveTask{dueCronTask(time.Date(2026, 10, 18, 3, 0, 0, 0, time.UTC))}
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	h.handler.RunDueSchedules(context.Background())
	if len(h.store.runInputs) != 1 || !h.store.claims[0].Equal(time.Date(2026, 10, 22, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("runs=%d next=%v", len(h.store.runInputs), h.store.claims)
	}
}

// A scheduled run acts for the user who last changed the task. When that
// user may no longer archive these tables, or the task no longer checks out,
// the trigger is recorded as skipped instead of running.
func TestDataArchiveSchedulerSkipReasons(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*archiveHarness)
		reason string
		// detail must name what changed, so the run history explains the skip.
		detail string
	}{
		{"user deactivated", func(h *archiveHarness) {
			h.handler.getUser = func(_ context.Context, id uint64) (*model.User, error) { return &model.User{ID: id}, nil }
		}, DataArchiveSkipUserInactive, ""},
		{"user deleted", func(h *archiveHarness) {
			h.handler.getUser = func(context.Context, uint64) (*model.User, error) { return nil, nil }
		}, DataArchiveSkipUserInactive, ""},
		{"permission revoked", func(h *archiveHarness) {
			h.handler.getPermissions = func(context.Context, uint64) ([]string, error) { return []string{"data_archive.read"}, nil }
		}, DataArchiveSkipPermissionRevoked, ""},
		{"scope revoked", func(h *archiveHarness) { h.allowed[1] = false }, DataArchiveSkipScopeRevoked, ""},
		{"feature disabled", func(h *archiveHarness) {
			h.handler.settings = fakeDataArchiveSettings{settings: &model.PlatformSettings{}}
		}, DataArchiveDisabled, ""},
		{"condition column dropped", func(h *archiveHarness) {
			h.store.due[0].WhereClause, h.store.due[0].SourceSchemaSHA256 = "`created_time`<100", "old-hash"
			expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
		}, DataArchiveSchemaChanged, "created_time"},
		{"source busy", func(h *archiveHarness) {
			h.store.storeErr = repository.ErrDataArchiveSourceBusy
			expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
		}, DataArchiveSkipSourceBusy, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newArchiveHarness(t, true)
			h.store.due = []model.DataArchiveTask{dueCronTask(time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC))}
			tc.setup(h)
			h.handler.RunDueSchedules(context.Background())
			if len(h.store.skipped) != 1 || h.store.skipped[0] != tc.reason || len(h.store.runInputs) != 0 {
				t.Fatalf("skipped=%v runs=%d, want %s", h.store.skipped, len(h.store.runInputs), tc.reason)
			}
			if tc.detail != "" && !strings.Contains(h.store.skipDetails[0], tc.detail) {
				t.Fatalf("skip detail=%q, want it to mention %q", h.store.skipDetails[0], tc.detail)
			}
			// The schedule keeps going: the next run time still advances.
			if len(h.store.claims) != 1 || h.store.claims[0] == nil {
				t.Fatalf("next run not advanced: %v", h.store.claims)
			}
		})
	}
}

// Losing the claim means another pass already handled this due time.
func TestDataArchiveSchedulerLostClaimDoesNothing(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.due = []model.DataArchiveTask{dueCronTask(time.Date(2026, 10, 21, 3, 0, 0, 0, time.UTC))}
	h.store.claimLost = true
	h.handler.RunDueSchedules(context.Background())
	if len(h.store.runInputs) != 0 || len(h.store.skipped) != 0 {
		t.Fatalf("runs=%d skipped=%v", len(h.store.runInputs), h.store.skipped)
	}
}
