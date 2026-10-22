package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// Skip reasons and run-time check failures shared with the scheduler.
const (
	DataArchiveDisabled      = "data_archive_disabled"
	DataArchiveToolMissing   = "tool_unavailable"
	DataArchiveSchemaChanged = "schema_incompatible"
)

// revalidateTask re-checks a stored task before it runs: the feature flag and
// tool, both connections, MySQL 8.0, and the table schemas. When a schema hash
// changed, the stored condition and destination compatibility are checked
// again and the new hashes are saved. Scope and permission are checked by the
// caller, because they depend on who triggers the run.
func (h *DataArchiveHandler) revalidateTask(ctx context.Context, task *model.DataArchiveTask) error {
	settings, err := h.settings.Get(ctx)
	if err != nil {
		return err
	}
	if !settings.DataArchiveEnabled {
		return &dataarchive.ValidationError{Code: DataArchiveDisabled, Message: "data archive is disabled in settings"}
	}
	if !h.readiness(ctx, h.toolPath).Available {
		return &dataarchive.ValidationError{Code: DataArchiveToolMissing, Message: "pt-archiver is not available in this image"}
	}
	open := func(id uint64) (*sql.DB, error) {
		connection, err := h.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if connection == nil {
			return nil, &dataarchive.ValidationError{Code: "connection_missing", Message: "archive connection no longer exists"}
		}
		return h.openReadonly(ctx, h.resolver, connection)
	}
	sourceDB, err := open(task.SourceConnectionID)
	if err != nil {
		return err
	}
	defer h.closeDB(sourceDB)
	sourceServer, err := dataarchive.InspectServer(ctx, sourceDB)
	if err != nil {
		return err
	}
	sourceTable, err := dataarchive.InspectTable(ctx, sourceDB, task.SourceDatabase, task.SourceTable)
	if err != nil {
		return err
	}
	if err := dataarchive.CheckSource(sourceServer, sourceTable); err != nil {
		return err
	}
	var destTable *dataarchive.TableInfo
	var destServer dataarchive.ServerInfo
	if task.DestConnectionID != nil {
		destDB := sourceDB
		if *task.DestConnectionID != task.SourceConnectionID {
			if destDB, err = open(*task.DestConnectionID); err != nil {
				return err
			}
			defer h.closeDB(destDB)
		}
		if destServer, err = dataarchive.InspectServer(ctx, destDB); err != nil {
			return err
		}
		if destTable, err = dataarchive.InspectTable(ctx, destDB, *task.DestDatabase, *task.DestTable); err != nil {
			return err
		}
	}
	sourceChanged := sourceTable.CreateTableSHA256 != task.SourceSchemaSHA256
	destChanged := destTable == nil && task.DestConnectionID != nil ||
		destTable != nil && (task.DestSchemaSHA256 == nil || destTable.CreateTableSHA256 != *task.DestSchemaSHA256)
	if !sourceChanged && !destChanged {
		return nil
	}
	schemaError := func(err error) error {
		var validation *dataarchive.ValidationError
		if errors.As(err, &validation) {
			return &dataarchive.ValidationError{Code: DataArchiveSchemaChanged, Message: validation.Code + ": " + validation.Message}
		}
		return err
	}
	if _, err := dataarchive.NormalizeWhere(task.WhereClause, task.SourceTable, sourceTable.ColumnNames()); err != nil {
		return schemaError(err)
	}
	if task.SourceIndex != nil {
		if err := dataarchive.CheckSourceIndex(dataarchive.Mode(task.Mode), sourceTable, *task.SourceIndex); err != nil {
			return schemaError(err)
		}
	}
	var destSHA *string
	if task.DestConnectionID != nil {
		if err := dataarchive.CheckMoveDest(dataarchive.MoveDestCheck{
			SameServer: task.Mode == string(dataarchive.ModeMoveSameInstance), Server: destServer,
			Source: sourceTable, Dest: destTable, RequireEmpty: false,
		}); err != nil {
			return schemaError(err)
		}
		destSHA = &destTable.CreateTableSHA256
	}
	return h.store.UpdateSchemaHashes(ctx, task.ID, sourceTable.CreateTableSHA256, destSHA)
}

// POST /dba-tools/data-archive/tasks/{id}/runs
func (h *DataArchiveHandler) StartRun(w http.ResponseWriter, r *http.Request) {
	id, ok := dataArchivePathID(w, r)
	if !ok {
		return
	}
	task, ok := h.scopedTask(w, r, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dataArchivePreviewTimeout)
	defer cancel()
	if err := h.revalidateTask(ctx, task); err != nil {
		var validation *dataarchive.ValidationError
		if errors.As(err, &validation) && (validation.Code == DataArchiveDisabled || validation.Code == DataArchiveToolMissing) {
			dataArchiveError(w, http.StatusConflict, validation.Code, validation.Message)
			return
		}
		writeDataArchiveFailure(w, err, "revalidate archive task failed")
		return
	}
	snapshot, _ := json.Marshal(task)
	actor := middleware.UserIDFromCtx(r.Context())
	run, err := h.store.CreateRun(r.Context(), repository.DataArchiveRunInput{
		TaskID: task.ID, TriggerType: "manual", TriggeredBy: &actor, Snapshot: snapshot,
		SourceKey: repository.DataArchiveTableKey(task.SourceConnectionID, task.SourceDatabase, task.SourceTable),
	})
	if err != nil {
		writeDataArchiveRepoError(w, err)
		return
	}
	h.audit(r, "data_archive_run_start", task.ID, map[string]any{"run_id": run.ID, "trigger": "manual"})
	h.NotifyRunChanged(r.Context(), task.ID, run.ID)
	jsonCreated(w, run)
}

// scopedRun loads a run whose task the caller may see.
func (h *DataArchiveHandler) scopedRun(w http.ResponseWriter, r *http.Request) (*model.DataArchiveRun, bool) {
	id, ok := dataArchivePathID(w, r)
	if !ok {
		return nil, false
	}
	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load archive run failed")
		return nil, false
	}
	if run == nil {
		dataArchiveError(w, http.StatusNotFound, "run_not_found", "archive run not found")
		return nil, false
	}
	if _, ok := h.scopedTask(w, r, run.TaskID); !ok {
		return nil, false
	}
	return run, true
}

// GET /dba-tools/data-archive/runs/{id}
func (h *DataArchiveHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	if run, ok := h.scopedRun(w, r); ok {
		jsonOK(w, run)
	}
}

// GET /dba-tools/data-archive/runs/{id}/events?after_id=&limit=
func (h *DataArchiveHandler) ListRunEvents(w http.ResponseWriter, r *http.Request) {
	run, ok := h.scopedRun(w, r)
	if !ok {
		return
	}
	afterID, _ := strconv.ParseUint(r.URL.Query().Get("after_id"), 10, 64)
	limit := uint(500)
	if value, err := strconv.ParseUint(r.URL.Query().Get("limit"), 10, 32); err == nil && value > 0 && value <= 1000 {
		limit = uint(value)
	}
	events, err := h.store.ListEvents(r.Context(), run.ID, afterID, limit)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list archive run events failed")
		return
	}
	jsonOK(w, map[string]any{"events": events})
}

// POST /dba-tools/data-archive/runs/{id}/stop
func (h *DataArchiveHandler) StopRun(w http.ResponseWriter, r *http.Request) {
	run, ok := h.scopedRun(w, r)
	if !ok {
		return
	}
	stopped, err := h.store.RequestStop(r.Context(), run.ID, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "stop archive run failed")
		return
	}
	if !stopped {
		dataArchiveError(w, http.StatusConflict, "run_not_active", "run is not queued or running")
		return
	}
	h.audit(r, "data_archive_run_stop", run.TaskID, map[string]any{"run_id": run.ID})
	h.NotifyRunChanged(r.Context(), run.TaskID, run.ID)
	updated, err := h.store.GetRun(r.Context(), run.ID)
	if err != nil || updated == nil {
		jsonOK(w, map[string]any{"stop_requested": true})
		return
	}
	jsonOK(w, updated)
}

// dataArchiveRunUpdatedEvent only says which run changed; the page re-reads it
// through the REST endpoints, which apply permission and DB scope checks.
type dataArchiveRunUpdatedEvent struct {
	TaskID uint64 `json:"task_id"`
	RunID  uint64 `json:"run_id"`
}

// NotifyRunChanged tells connected users who may read archive tasks that a run
// was queued, progressed, stopped or finished. The runner calls it too.
func (h *DataArchiveHandler) NotifyRunChanged(ctx context.Context, taskID, runID uint64) {
	if h.broker == nil {
		return
	}
	var recipients []uint64
	for _, userID := range h.broker.SubscribedUserIDs() {
		permissions, err := h.getPermissions(ctx, userID)
		if err != nil {
			continue
		}
		for _, permission := range permissions {
			if permission == "data_archive.read" {
				recipients = append(recipients, userID)
				break
			}
		}
	}
	h.broker.PublishToUsers(recipients, "data_archive.run.updated", dataArchiveRunUpdatedEvent{TaskID: taskID, RunID: runID})
}
