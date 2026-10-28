package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// expectArchiveTable's CREATE TABLE has this hash.
func ordersSchemaSHA() string {
	sum := sha256.Sum256([]byte("CREATE TABLE `orders` (`id` bigint) ENGINE=InnoDB"))
	return hex.EncodeToString(sum[:])
}

func storedPurgeTask(where, schemaSHA string) *model.DataArchiveTask {
	return &model.DataArchiveTask{ID: 5, Mode: "purge", SourceConnectionID: 1, SourceDatabase: "app", SourceTable: "orders", WhereClause: where, SourceSchemaSHA256: schemaSHA}
}

// A manual run is queued only after the stored task still checks out, and the
// run holds the source table so no second run can start on it.
func TestDataArchiveStartRun(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.tasks[5] = storedPurgeTask("`status`=5", ordersSchemaSHA())
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	rec, body := h.call(t, http.MethodPost, "/tasks/5/runs", h.handler.StartRun, "5", "")
	if rec.Code != http.StatusCreated || body["status"] != "queued" {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// The page shows the queued run id from this body, which needs JSON.
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type=%q", ct)
	}
	in := h.store.runInputs[0]
	if in.TriggerType != "manual" || *in.TriggeredBy != 7 || in.SourceKey != repository.DataArchiveTableKey(1, "app", "orders") || len(h.store.hashUpdates) != 0 {
		t.Fatalf("run input=%+v hash updates=%v", in, h.store.hashUpdates)
	}
	h.store.storeErr = repository.ErrDataArchiveSourceBusy
	expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
	if rec, body := h.call(t, http.MethodPost, "/tasks/5/runs", h.handler.StartRun, "5", ""); rec.Code != http.StatusConflict || body["code"] != "source_busy" {
		t.Fatalf("busy status=%d body=%v", rec.Code, body)
	}
}

func TestDataArchiveStartRunRevalidation(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		h := newArchiveHarness(t, false)
		h.store.tasks[5] = storedPurgeTask("`status`=5", ordersSchemaSHA())
		if rec, body := h.call(t, http.MethodPost, "/tasks/5/runs", h.handler.StartRun, "5", ""); rec.Code != http.StatusConflict || body["code"] != DataArchiveDisabled || len(h.store.runInputs) != 0 {
			t.Fatalf("status=%d body=%v", rec.Code, body)
		}
	})
	// DDL that keeps the condition valid is accepted and remembered.
	t.Run("compatible schema change", func(t *testing.T) {
		h := newArchiveHarness(t, true)
		h.store.tasks[5] = storedPurgeTask("`status`=5", "old-hash")
		expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
		if rec, _ := h.call(t, http.MethodPost, "/tasks/5/runs", h.handler.StartRun, "5", ""); rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if len(h.store.hashUpdates) != 1 || h.store.hashUpdates[0] != "5:"+ordersSchemaSHA() {
			t.Fatalf("hash updates=%v", h.store.hashUpdates)
		}
	})
	// A dropped column would make pt-archiver fail mid-way or match other rows.
	t.Run("condition column dropped", func(t *testing.T) {
		h := newArchiveHarness(t, true)
		h.store.tasks[5] = storedPurgeTask("`created_time`<100", "old-hash")
		expectArchiveTable(h.dbs[1], "app", "orders", "8.0.39", 0)
		rec, body := h.call(t, http.MethodPost, "/tasks/5/runs", h.handler.StartRun, "5", "")
		if rec.Code != http.StatusUnprocessableEntity || body["code"] != DataArchiveSchemaChanged || len(h.store.runInputs) != 0 || len(h.store.hashUpdates) != 0 {
			t.Fatalf("status=%d body=%v", rec.Code, body)
		}
	})
}

func TestDataArchiveStopAndReadRuns(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.store.tasks[5] = storedPurgeTask("`status`=5", ordersSchemaSHA())
	h.store.runs[21] = &model.DataArchiveRun{ID: 21, TaskID: 5, Status: model.DataArchiveRunRunning}
	h.store.runs[22] = &model.DataArchiveRun{ID: 22, TaskID: 5, Status: model.DataArchiveRunSucceeded}
	if rec, body := h.call(t, http.MethodPost, "/runs/21/stop", h.handler.StopRun, "21", ""); rec.Code != http.StatusOK || body["status"] != "stop_requested" {
		t.Fatalf("stop status=%d body=%v", rec.Code, body)
	}
	if rec, body := h.call(t, http.MethodPost, "/runs/22/stop", h.handler.StopRun, "22", ""); rec.Code != http.StatusConflict || body["code"] != "run_not_active" {
		t.Fatalf("stop finished run status=%d body=%v", rec.Code, body)
	}
	if rec, _ := h.call(t, http.MethodGet, "/runs/22/events", h.handler.ListRunEvents, "22", ""); rec.Code != http.StatusOK {
		t.Fatalf("events status=%d", rec.Code)
	}
	// Runs inherit the visibility of their task.
	h.store.tasks[6] = existingMoveTask(6, 1, 3, "orders")
	h.store.runs[23] = &model.DataArchiveRun{ID: 23, TaskID: 6, Status: model.DataArchiveRunRunning}
	h.allowed[3] = false
	for _, call := range []func() int{
		func() int {
			rec, _ := h.call(t, http.MethodGet, "/runs/23", h.handler.GetRun, "23", "")
			return rec.Code
		},
		func() int {
			rec, _ := h.call(t, http.MethodPost, "/runs/23/stop", h.handler.StopRun, "23", "")
			return rec.Code
		},
	} {
		if code := call(); code != http.StatusNotFound {
			t.Fatalf("out-of-scope run status=%d", code)
		}
	}
	if h.store.runs[23].Status != model.DataArchiveRunRunning {
		t.Fatal("out-of-scope run was stopped")
	}
	if rec, _ := h.call(t, http.MethodGet, "/runs/99", h.handler.GetRun, "99", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing run status=%d", rec.Code)
	}
}

// Open pages refresh from this event instead of polling. It only names the run
// and goes to connected users who may read archive tasks; the page then reads
// the run through REST, which applies DB scope.
func TestDataArchiveRunChangeReachesOnlyReaders(t *testing.T) {
	h := newArchiveHarness(t, true)
	broker := realtime.NewBroker()
	h.handler.broker = broker
	h.handler.getPermissions = func(_ context.Context, id uint64) ([]string, error) {
		if id == 1 {
			return []string{"data_archive.read"}, nil
		}
		return []string{"sql_editor.query"}, nil
	}
	reader, cancelReader := broker.Subscribe(1, 4)
	defer cancelReader()
	other, cancelOther := broker.Subscribe(2, 4)
	defer cancelOther()

	h.handler.NotifyRunChanged(context.Background(), 5, 21)

	select {
	case event := <-reader:
		var payload map[string]any
		if err := json.Unmarshal(event.Data, &payload); err != nil || event.Type != "data_archive.run.updated" || payload["task_id"] != float64(5) || payload["run_id"] != float64(21) || len(payload) != 2 {
			t.Fatalf("event=%s %s", event.Type, event.Data)
		}
	default:
		t.Fatal("reader got no event")
	}
	select {
	case event := <-other:
		t.Fatalf("user without data_archive.read got %s", event.Type)
	default:
	}
}
