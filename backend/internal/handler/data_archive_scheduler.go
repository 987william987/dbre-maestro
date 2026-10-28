package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/job"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// Skip reasons recorded on scheduled runs that did not start.
const (
	DataArchiveSkipUserInactive       = "user_inactive"
	DataArchiveSkipPermissionRevoked  = "permission_revoked"
	DataArchiveSkipScopeRevoked       = "scope_revoked"
	DataArchiveSkipSourceBusy         = "source_busy"
	DataArchiveSkipRevalidationFailed = "revalidation_failed"
)

const (
	DataArchiveSchedulerInterval = time.Minute
	dataArchiveDueBatch          = 50
)

// RunDueSchedules triggers every due cron task once. A trigger that cannot run
// is recorded as a skipped run with a reason and waits for the next schedule.
func (h *DataArchiveHandler) RunDueSchedules(ctx context.Context) {
	now := h.now()
	tasks, err := h.store.ListDueTasks(ctx, now, dataArchiveDueBatch)
	if err != nil {
		slog.Warn("data archive list due tasks failed", "err", err)
		return
	}
	for i := range tasks {
		h.triggerScheduled(ctx, &tasks[i], now)
	}
}

func (h *DataArchiveHandler) triggerScheduled(ctx context.Context, task *model.DataArchiveTask, now time.Time) {
	if task.NextRunAt == nil || task.CronExpression == nil {
		return
	}
	// Missed due times (e.g. the server was down) collapse into this one run.
	var next *time.Time
	location, err := time.LoadLocation(task.Timezone)
	if err != nil {
		location = time.UTC
	}
	if value, err := job.NextCronTime(*task.CronExpression, location, now); err == nil {
		next = &value
	} else {
		slog.Error("data archive cron has no next run; schedule stops", "task_id", task.ID, "err", err)
	}
	claimed, err := h.store.ClaimDueTask(ctx, task.ID, *task.NextRunAt, next)
	if err != nil || !claimed {
		return
	}
	snapshot, _ := json.Marshal(task)
	input := repository.DataArchiveRunInput{
		TaskID: task.ID, TriggerType: "schedule", Snapshot: snapshot,
		SourceKey: repository.DataArchiveTableKey(task.SourceConnectionID, task.SourceDatabase, task.SourceTable),
	}
	if reason, detail := h.scheduleSkipReason(ctx, task); reason != "" {
		h.skipScheduled(ctx, input, reason, detail)
		return
	}
	run, err := h.store.CreateRun(ctx, input)
	if err != nil {
		if errors.Is(err, repository.ErrDataArchiveSourceBusy) {
			h.skipScheduled(ctx, input, DataArchiveSkipSourceBusy, "")
			return
		}
		slog.Error("data archive scheduled run create failed", "task_id", task.ID, "err", err)
		return
	}
	h.NotifyRunChanged(ctx, task.ID, run.ID)
}

func (h *DataArchiveHandler) skipScheduled(ctx context.Context, input repository.DataArchiveRunInput, reason, detail string) {
	run, err := h.store.CreateSkippedRun(ctx, input, reason, detail)
	if err != nil {
		slog.Error("data archive record skipped run failed", "task_id", input.TaskID, "reason", reason, "err", err)
		return
	}
	h.NotifyRunChanged(ctx, input.TaskID, run.ID)
	slog.Warn("data archive scheduled run skipped", "task_id", input.TaskID, "reason", reason, "detail", detail)
}

// scheduleSkipReason re-checks a scheduled task on behalf of the user who last
// changed it: the account, its permission and its DB scope must still hold,
// and the stored task must still revalidate. detail explains a failed
// revalidation so the run history says what changed.
func (h *DataArchiveHandler) scheduleSkipReason(ctx context.Context, task *model.DataArchiveTask) (reason, detail string) {
	user, err := h.getUser(ctx, task.UpdatedBy)
	if err != nil {
		return DataArchiveSkipRevalidationFailed, ""
	}
	if user == nil || !user.IsActive {
		return DataArchiveSkipUserInactive, ""
	}
	permissions, err := h.getPermissions(ctx, task.UpdatedBy)
	if err != nil {
		return DataArchiveSkipRevalidationFailed, ""
	}
	allowed := false
	for _, permission := range permissions {
		if permission == "data_archive.execute" {
			allowed = true
			break
		}
	}
	if !allowed {
		return DataArchiveSkipPermissionRevoked, ""
	}
	connections := []uint64{task.SourceConnectionID}
	if task.DestConnectionID != nil {
		connections = append(connections, *task.DestConnectionID)
	}
	for _, connectionID := range connections {
		inScope, err := h.canAccess(ctx, task.UpdatedBy, connectionID)
		if err != nil {
			return DataArchiveSkipRevalidationFailed, ""
		}
		if !inScope {
			return DataArchiveSkipScopeRevoked, ""
		}
	}
	if err := h.revalidateTask(ctx, task); err != nil {
		var validation *dataarchive.ValidationError
		if errors.As(err, &validation) {
			return validation.Code, validation.Message
		}
		slog.Warn("data archive scheduled revalidation failed", "task_id", task.ID, "err", err)
		return DataArchiveSkipRevalidationFailed, err.Error()
	}
	return "", ""
}

// RunDataArchiveScheduler checks for due tasks every minute until ctx ends.
func RunDataArchiveScheduler(ctx context.Context, h *DataArchiveHandler) {
	ticker := time.NewTicker(DataArchiveSchedulerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.RunDueSchedules(ctx)
		}
	}
}
