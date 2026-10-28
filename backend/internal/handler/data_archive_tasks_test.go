package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

func (h *archiveHarness) call(t *testing.T, method, path string, handler http.HandlerFunc, id, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	ctx := context.WithValue(req.Context(), middleware.CtxUserID, uint64(7))
	if id != "" {
		route := chi.NewRouteContext()
		route.URLParams.Add("id", id)
		ctx = context.WithValue(ctx, chi.RouteCtxKey, route)
	}
	rec := httptest.NewRecorder()
	handler(rec, req.WithContext(ctx))
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec, decoded
}

func (h *archiveHarness) callWithParam(t *testing.T, path string, handler http.HandlerFunc, key, value string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	route := chi.NewRouteContext()
	route.URLParams.Add(key, value)
	ctx := context.WithValue(context.WithValue(req.Context(), middleware.CtxUserID, uint64(7)), chi.RouteCtxKey, route)
	rec := httptest.NewRecorder()
	handler(rec, req.WithContext(ctx))
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec, decoded
}

// previewToken runs a real preview for purgeBody and returns its token.
func (h *archiveHarness) previewToken(t *testing.T) string {
	t.Helper()
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	expectArchiveExplains(h.dbs[1], "range")
	rec, body := h.preview(t, purgeBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	return body["preview_token"].(string)
}

func purgeTaskBody(where, token, schedule string) string {
	return fmt.Sprintf(`{"mode":"purge","source":{"connection_id":1,"database":"app","table":"orders"},"where":%q,"name":"spot_order cleanup",%s,"preview_token":%q}`, where, schedule, token)
}

const cronSchedule = `"schedule_type":"cron","cron_expression":"0 3 * * *","timezone":"Asia/Taipei"`

// Creating a task requires a preview of exactly this definition; the stored
// condition is the normalized one the user saw, and cron tasks get a next run.
func TestDataArchiveCreateTaskFromPreview(t *testing.T) {
	h := newArchiveHarness(t, true)
	token := h.previewToken(t)
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	rec, body := h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", purgeTaskBody("status = 5", token, cronSchedule))
	if rec.Code != http.StatusCreated || body["id"] != float64(11) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// The page reads the created task's name from this body; without the JSON
	// content type the API client hands it back as plain text.
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type=%q", ct)
	}
	if len(h.store.created) != 1 {
		t.Fatalf("created=%d", len(h.store.created))
	}
	created := h.store.created[0]
	if created.WhereClause != "`status`=5" || created.ActorID != 7 || created.NextRunAt == nil || created.CronExpression == nil || created.Timezone != "Asia/Taipei" {
		t.Fatalf("created=%+v", created)
	}
	if created.NextRunAt.Location().String() != "UTC" || created.NextRunAt.In(mustLocation(t, "Asia/Taipei")).Hour() != 3 {
		t.Fatalf("next run=%v, want 03:00 Asia/Taipei stored in UTC", created.NextRunAt)
	}
	// The token was single-use.
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	rec, body = h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", purgeTaskBody("status = 5", token, cronSchedule))
	if rec.Code != http.StatusUnprocessableEntity || body["code"] != dataarchive.PreviewReplayed {
		t.Fatalf("reused token status=%d body=%v", rec.Code, body)
	}
}

// A token proves the user previewed this condition; it must not create a task
// with a different one, which would archive rows nobody reviewed.
func TestDataArchiveCreateTaskRejectsChangedDefinition(t *testing.T) {
	h := newArchiveHarness(t, true)
	token := h.previewToken(t)
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	rec, body := h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", purgeTaskBody("status = 4", token, `"schedule_type":"once"`))
	if rec.Code != http.StatusUnprocessableEntity || body["code"] != dataarchive.PreviewMismatch || len(h.store.created) != 0 {
		t.Fatalf("status=%d body=%v created=%d", rec.Code, body, len(h.store.created))
	}
}

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	location, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return location
}

// Schedule mistakes are reported before the token is spent, so the user can fix
// a cron typo and submit again without previewing again.
func TestDataArchiveCreateTaskScheduleErrorKeepsToken(t *testing.T) {
	h := newArchiveHarness(t, true)
	token := h.previewToken(t)
	rec, body := h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", purgeTaskBody("status = 5", token, `"schedule_type":"cron","cron_expression":"every night"`))
	if rec.Code != http.StatusUnprocessableEntity || body["code"] != "invalid_schedule" {
		t.Fatalf("status=%d body=%v", rec.Code, body)
	}
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	rec, _ = h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", purgeTaskBody("status = 5", token, cronSchedule))
	if rec.Code != http.StatusCreated {
		t.Fatalf("retry with same token status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDataArchiveTaskRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		code string
	}{
		{"missing token", purgeTaskBody("status = 5", "", `"schedule_type":"once"`), dataarchive.PreviewExpired},
		{"empty name", `{"mode":"purge","source":{"connection_id":1,"database":"app","table":"orders"},"where":"status = 5","name":" ","schedule_type":"once","preview_token":"x"}`, "invalid_name"},
		{"unknown schedule", purgeTaskBody("status = 5", "x", `"schedule_type":"hourly"`), "invalid_schedule"},
		{"cron on once task", purgeTaskBody("status = 5", "x", `"schedule_type":"once","cron_expression":"0 3 * * *"`), "invalid_schedule"},
		{"bad timezone", purgeTaskBody("status = 5", "x", `"schedule_type":"cron","cron_expression":"0 3 * * *","timezone":"Mars/Base"`), "invalid_schedule"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newArchiveHarness(t, true)
			rec, body := h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", tc.body)
			if rec.Code != http.StatusUnprocessableEntity || body["code"] != tc.code || len(h.store.created) != 0 {
				t.Fatalf("status=%d body=%v", rec.Code, body)
			}
		})
	}
	h := newArchiveHarness(t, true)
	if rec, _ := h.call(t, http.MethodPost, "/tasks", h.handler.CreateTask, "", `{"mode":"purge","task_id":3}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("create with task_id status=%d", rec.Code)
	}
}

// Concurrent edits must not silently overwrite each other.
func TestDataArchiveUpdateTaskVersionConflict(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.tasks[5] = &model.DataArchiveTask{ID: 5, Mode: "purge", SourceConnectionID: 1, SourceDatabase: "app", SourceTable: "orders"}
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	expectArchiveExplains(h.dbs[1], "range")
	_, preview := h.preview(t, `{"task_id":5,"mode":"purge","source":{"connection_id":1,"database":"app","table":"orders"},"where":"status = 5"}`)
	h.store.storeErr = repository.ErrDataArchiveVersionConflict
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	body := fmt.Sprintf(`{"mode":"purge","source":{"connection_id":1,"database":"app","table":"orders"},"where":"status = 5","name":"n","schedule_type":"once","preview_token":%q,"version":1}`, preview["preview_token"])
	rec, decoded := h.call(t, http.MethodPut, "/tasks/5", h.handler.UpdateTask, "5", body)
	if rec.Code != http.StatusConflict || decoded["code"] != "version_conflict" {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A preview made for creating cannot be used to overwrite an existing task.
	if rec, _ := h.call(t, http.MethodPut, "/tasks/5", h.handler.UpdateTask, "5", `{"mode":"purge","name":"n","schedule_type":"once","preview_token":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("update without version status=%d", rec.Code)
	}
}

// Users only see tasks on connections inside their DB scope.
func TestDataArchiveListAndGetRespectScope(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.handler.listConnections = func(context.Context, uint64) ([]model.DBConnection, error) {
		return []model.DBConnection{{ID: 1}, {ID: 3}}, nil
	}
	if rec, _ := h.call(t, http.MethodGet, "/tasks", h.handler.ListTasks, "", ""); rec.Code != http.StatusOK || fmt.Sprint(h.store.listedScope) != "[1 3]" {
		t.Fatalf("status=%d scope=%v", rec.Code, h.store.listedScope)
	}
	h.store.tasks[6] = existingMoveTask(6, 1, 3, "orders")
	h.allowed[3] = false
	if rec, body := h.call(t, http.MethodGet, "/tasks/6", h.handler.GetTask, "6", ""); rec.Code != http.StatusNotFound || body["code"] != "task_not_found" {
		t.Fatalf("out-of-scope get status=%d body=%v", rec.Code, body)
	}
	h.allowed[3] = true
	if rec, body := h.call(t, http.MethodGet, "/tasks/6", h.handler.GetTask, "6", ""); rec.Code != http.StatusOK || body["task"] == nil {
		t.Fatalf("get status=%d body=%v", rec.Code, body)
	}
}

func TestDataArchiveDeleteAndActivate(t *testing.T) {
	h := newArchiveHarness(t, true)
	cron := "30 2 * * *"
	h.store.tasks[5] = &model.DataArchiveTask{ID: 5, Mode: "purge", SourceConnectionID: 1, SourceDatabase: "app", SourceTable: "orders", ScheduleType: "cron", CronExpression: &cron, Timezone: "UTC"}
	h.store.storeErr = repository.ErrDataArchiveTaskBusy
	if rec, body := h.call(t, http.MethodDelete, "/tasks/5?version=1", h.handler.DeleteTask, "5", ""); rec.Code != http.StatusConflict || body["code"] != "task_busy" {
		t.Fatalf("delete busy status=%d body=%v", rec.Code, body)
	}
	h.store.storeErr = nil
	rec, body := h.call(t, http.MethodPost, "/tasks/5/activate", h.handler.SetTaskActive(true), "5", `{"version":1}`)
	if rec.Code != http.StatusOK || len(h.store.activeCalls) != 1 || h.store.activeCalls[0] == nil || h.store.activeCalls[0].UTC().Hour() != 2 || h.store.activeCalls[0].Minute() != 30 {
		t.Fatalf("activate status=%d body=%v next=%v", rec.Code, body, h.store.activeCalls)
	}
	// Deactivating clears the next run so the scheduler skips the task.
	if rec, _ := h.call(t, http.MethodPost, "/tasks/5/deactivate", h.handler.SetTaskActive(false), "5", `{"version":2}`); rec.Code != http.StatusOK || h.store.activeCalls[1] != nil {
		t.Fatalf("deactivate status=%d next=%v", rec.Code, h.store.activeCalls)
	}
}
