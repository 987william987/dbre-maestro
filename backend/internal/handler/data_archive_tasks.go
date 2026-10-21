package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/job"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

const dataArchiveTaskRunsShown = 20

type dataArchiveTaskRequest struct {
	dataArchivePreviewRequest
	Name           string `json:"name"`
	ScheduleType   string `json:"schedule_type"`
	CronExpression string `json:"cron_expression,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	PreviewToken   string `json:"preview_token"`
	Version        uint   `json:"version,omitempty"`
}

type dataArchiveVersionRequest struct {
	Version uint `json:"version"`
}

type dataArchiveSchedule struct {
	scheduleType string
	cron         *string
	timezone     string
	location     *time.Location
}

// nextRun returns when a cron task fires next; once tasks only run manually.
func (s dataArchiveSchedule) nextRun(now time.Time) (*time.Time, error) {
	if s.cron == nil {
		return nil, nil
	}
	next, err := job.NextCronTime(*s.cron, s.location, now)
	if err != nil {
		return nil, err
	}
	next = next.UTC()
	return &next, nil
}

func parseDataArchiveSchedule(req dataArchiveTaskRequest) (dataArchiveSchedule, error) {
	invalid := func(message string) error {
		return &dataarchive.ValidationError{Code: "invalid_schedule", Message: message}
	}
	timezone := strings.TrimSpace(req.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return dataArchiveSchedule{}, invalid("unknown timezone")
	}
	schedule := dataArchiveSchedule{scheduleType: req.ScheduleType, timezone: timezone, location: location}
	switch req.ScheduleType {
	case "once":
		if strings.TrimSpace(req.CronExpression) != "" {
			return dataArchiveSchedule{}, invalid("cron_expression is only allowed for cron schedules")
		}
	case "cron":
		expression := strings.TrimSpace(req.CronExpression)
		if err := job.ValidateCronExpression(expression); err != nil {
			return dataArchiveSchedule{}, invalid("cron_expression is not a valid 5-field crontab expression")
		}
		schedule.cron = &expression
	default:
		return dataArchiveSchedule{}, invalid("schedule_type must be once or cron")
	}
	return schedule, nil
}

func decodeDataArchiveJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return false
	}
	return true
}

func dataArchivePathID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id == 0 {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "invalid id")
		return 0, false
	}
	return id, true
}

func (h *DataArchiveHandler) audit(r *http.Request, action string, taskID uint64, details map[string]any) {
	if h.logAudit == nil {
		return
	}
	actor := middleware.UserIDFromCtx(r.Context())
	_ = h.logAudit(r.Context(), repository.AuditEntry{
		ActorID: &actor, ActorName: middleware.UsernameFromCtx(r.Context()), ActionType: action,
		ResourceType: "data_archive_task", ResourceID: &taskID, Details: details, IPAddress: clientIP(r),
	})
}

func dataArchiveTaskAuditDetails(task *model.DataArchiveTask) map[string]any {
	details := map[string]any{
		"mode": task.Mode, "where": task.WhereClause, "schedule_type": task.ScheduleType,
		"source": repository.DataArchiveTableKey(task.SourceConnectionID, task.SourceDatabase, task.SourceTable),
	}
	if task.DestConnectionID != nil && task.DestDatabase != nil && task.DestTable != nil {
		details["dest"] = repository.DataArchiveTableKey(*task.DestConnectionID, *task.DestDatabase, *task.DestTable)
	}
	return details
}

// saveTask runs the shared archive validation, consumes the preview token and
// returns the repository input. It writes the error response on failure.
func (h *DataArchiveHandler) saveTaskInput(w http.ResponseWriter, r *http.Request, req dataArchiveTaskRequest) (repository.DataArchiveTaskInput, bool) {
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 {
		dataArchiveError(w, http.StatusUnprocessableEntity, "invalid_name", "name must be 1 to 128 characters")
		return repository.DataArchiveTaskInput{}, false
	}
	// Schedule problems are reported before the preview token is consumed, so a
	// typo in the cron expression does not cost the user a new preview.
	schedule, err := parseDataArchiveSchedule(req)
	if err != nil {
		writeDataArchiveFailure(w, err, "")
		return repository.DataArchiveTaskInput{}, false
	}
	if strings.TrimSpace(req.PreviewToken) == "" {
		dataArchiveError(w, http.StatusUnprocessableEntity, dataarchive.PreviewExpired, "preview_token is required")
		return repository.DataArchiveTaskInput{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), dataArchivePreviewTimeout)
	defer cancel()
	v, ok := h.validateArchive(w, r.WithContext(ctx), req.dataArchivePreviewRequest)
	if !ok {
		return repository.DataArchiveTaskInput{}, false
	}
	defer v.close()
	if err := h.previews.Consume(req.PreviewToken, middleware.UserIDFromCtx(ctx), v.fingerprint); err != nil {
		writeDataArchiveFailure(w, err, "")
		return repository.DataArchiveTaskInput{}, false
	}
	nextRunAt, err := schedule.nextRun(time.Now())
	if err != nil {
		writeDataArchiveFailure(w, &dataarchive.ValidationError{Code: "invalid_schedule", Message: "cron expression has no upcoming run"}, "")
		return repository.DataArchiveTaskInput{}, false
	}
	options, _ := json.Marshal(v.req.Options)
	input := repository.DataArchiveTaskInput{
		Name: name, Mode: string(v.req.Mode), SourceConnectionID: v.req.Source.ConnectionID, SourceDatabase: v.req.Source.Database, SourceTable: v.req.Source.Table,
		WhereClause: v.where, ToolOptions: options, ScheduleType: schedule.scheduleType, CronExpression: schedule.cron, Timezone: schedule.timezone,
		NextRunAt: nextRunAt, SourceSchemaSHA256: v.sourceTable.CreateTableSHA256, ActorID: middleware.UserIDFromCtx(ctx),
	}
	if index := strings.TrimSpace(v.req.Source.Index); index != "" {
		input.SourceIndex = &index
	}
	if v.req.Dest != nil {
		connection, database, table, hash := v.req.Dest.ConnectionID, v.req.Dest.Database, v.req.Dest.Table, v.destTable.CreateTableSHA256
		input.DestConnectionID, input.DestDatabase, input.DestTable, input.DestSchemaSHA256 = &connection, &database, &table, &hash
	}
	return input, true
}

func writeDataArchiveRepoError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, repository.ErrDataArchiveDestOwned):
		dataArchiveError(w, http.StatusConflict, "dest_owned", "destination table already belongs to another archive task")
	case errors.Is(err, repository.ErrDataArchiveVersionConflict):
		dataArchiveError(w, http.StatusConflict, "version_conflict", "task changed since it was loaded; reload and try again")
	case errors.Is(err, repository.ErrDataArchiveTaskBusy):
		dataArchiveError(w, http.StatusConflict, "task_busy", "task has a queued or running run")
	case errors.Is(err, repository.ErrDataArchiveSourceBusy):
		dataArchiveError(w, http.StatusConflict, "source_busy", "the source table already has a queued or running archive run")
	default:
		jsonErr(w, http.StatusInternalServerError, "save archive task failed")
	}
}

// POST /dba-tools/data-archive/tasks
func (h *DataArchiveHandler) CreateTask(w http.ResponseWriter, r *http.Request) {
	var req dataArchiveTaskRequest
	if !decodeDataArchiveJSON(w, r, &req) {
		return
	}
	if req.TaskID != 0 || req.Version != 0 {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "task_id and version are not allowed when creating a task")
		return
	}
	input, ok := h.saveTaskInput(w, r, req)
	if !ok {
		return
	}
	task, err := h.store.CreateTask(r.Context(), input)
	if err != nil {
		writeDataArchiveRepoError(w, err)
		return
	}
	h.audit(r, "data_archive_task_create", task.ID, dataArchiveTaskAuditDetails(task))
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(task)
}

// PUT /dba-tools/data-archive/tasks/{id}
func (h *DataArchiveHandler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	id, ok := dataArchivePathID(w, r)
	if !ok {
		return
	}
	var req dataArchiveTaskRequest
	if !decodeDataArchiveJSON(w, r, &req) {
		return
	}
	if req.Version == 0 || (req.TaskID != 0 && req.TaskID != id) {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "version is required and task_id must match the path")
		return
	}
	req.TaskID = id
	input, ok := h.saveTaskInput(w, r, req)
	if !ok {
		return
	}
	task, err := h.store.UpdateTask(r.Context(), id, req.Version, input)
	if err != nil {
		writeDataArchiveRepoError(w, err)
		return
	}
	h.audit(r, "data_archive_task_update", task.ID, dataArchiveTaskAuditDetails(task))
	jsonOK(w, task)
}

// GET /dba-tools/data-archive/tasks
func (h *DataArchiveHandler) ListTasks(w http.ResponseWriter, r *http.Request) {
	limit, offset := uint(50), uint(0)
	if value, err := strconv.ParseUint(r.URL.Query().Get("limit"), 10, 32); err == nil && value > 0 && value <= 200 {
		limit = uint(value)
	}
	if value, err := strconv.ParseUint(r.URL.Query().Get("offset"), 10, 32); err == nil {
		offset = uint(value)
	}
	connections, err := h.listConnections(r.Context(), middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load accessible connections failed")
		return
	}
	ids := make([]uint64, 0, len(connections))
	for _, connection := range connections {
		ids = append(ids, connection.ID)
	}
	tasks, total, err := h.store.ListTasksScoped(r.Context(), ids, limit, offset)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list archive tasks failed")
		return
	}
	jsonOK(w, map[string]any{"tasks": tasks, "total": total, "limit": limit, "offset": offset})
}

// GET /dba-tools/data-archive/tasks/{id}
func (h *DataArchiveHandler) GetTask(w http.ResponseWriter, r *http.Request) {
	id, ok := dataArchivePathID(w, r)
	if !ok {
		return
	}
	task, ok := h.scopedTask(w, r, id)
	if !ok {
		return
	}
	runs, err := h.store.ListRunsForTask(r.Context(), task.ID, dataArchiveTaskRunsShown)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list archive runs failed")
		return
	}
	jsonOK(w, map[string]any{"task": task, "runs": runs})
}

// POST /dba-tools/data-archive/tasks/{id}/activate and /deactivate
func (h *DataArchiveHandler) SetTaskActive(active bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := dataArchivePathID(w, r)
		if !ok {
			return
		}
		var req dataArchiveVersionRequest
		if !decodeDataArchiveJSON(w, r, &req) {
			return
		}
		task, ok := h.scopedTask(w, r, id)
		if !ok {
			return
		}
		var nextRunAt *time.Time
		if active && task.CronExpression != nil {
			location, err := time.LoadLocation(task.Timezone)
			if err != nil {
				location = time.UTC
			}
			schedule := dataArchiveSchedule{cron: task.CronExpression, location: location}
			if nextRunAt, err = schedule.nextRun(time.Now()); err != nil {
				writeDataArchiveFailure(w, &dataarchive.ValidationError{Code: "invalid_schedule", Message: "cron expression has no upcoming run"}, "")
				return
			}
		}
		updated, err := h.store.SetTaskActive(r.Context(), id, req.Version, active, nextRunAt, middleware.UserIDFromCtx(r.Context()))
		if err != nil {
			writeDataArchiveRepoError(w, err)
			return
		}
		action := "data_archive_task_deactivate"
		if active {
			action = "data_archive_task_activate"
		}
		h.audit(r, action, id, dataArchiveTaskAuditDetails(updated))
		jsonOK(w, updated)
	}
}

// DELETE /dba-tools/data-archive/tasks/{id}?version=
func (h *DataArchiveHandler) DeleteTask(w http.ResponseWriter, r *http.Request) {
	id, ok := dataArchivePathID(w, r)
	if !ok {
		return
	}
	version, err := strconv.ParseUint(r.URL.Query().Get("version"), 10, 32)
	if err != nil || version == 0 {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "version query parameter is required")
		return
	}
	req := dataArchiveVersionRequest{Version: uint(version)}
	task, ok := h.scopedTask(w, r, id)
	if !ok {
		return
	}
	if err := h.store.DeleteTask(r.Context(), id, req.Version); err != nil {
		writeDataArchiveRepoError(w, err)
		return
	}
	h.audit(r, "data_archive_task_delete", id, dataArchiveTaskAuditDetails(task))
	jsonOK(w, map[string]any{"deleted": true})
}
