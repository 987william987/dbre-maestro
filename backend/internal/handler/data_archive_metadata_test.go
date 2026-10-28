package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// The form only offers MySQL connections inside the caller's DB scope.
func TestDataArchiveMetadataConnectionsAreScopedMySQL(t *testing.T) {
	h := newArchiveHarness(t, true)
	h.handler.listConnections = func(context.Context, uint64) ([]model.DBConnection, error) {
		return []model.DBConnection{{ID: 1, Name: "app", DBType: "mysql"}, {ID: 4, Name: "cache", DBType: "redis"}, {ID: 5, Name: "pg", DBType: "postgres"}}, nil
	}
	rec, body := h.call(t, http.MethodGet, "/connections", h.handler.Connections, "", "")
	items := body["items"].([]any)
	if rec.Code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["name"] != "app" {
		t.Fatalf("status=%d body=%v", rec.Code, body)
	}
}

// Index listing feeds the "unique only for moves" choice and must respect scope.
func TestDataArchiveMetadataIndexes(t *testing.T) {
	h := newArchiveHarness(t, true)
	expectArchiveTableOnly(h.dbs[1], "app", "orders")
	rec, body := h.callWithParam(t, "/connections/1/indexes?database=app&table=orders", h.handler.Indexes, "connectionID", "1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%v", rec.Code, body)
	}
	if items := body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["unique"] != true {
		t.Fatalf("indexes=%v", body["items"])
	}
	h.allowed[1] = false
	if rec, body := h.callWithParam(t, "/connections/1/indexes?database=app&table=orders", h.handler.Indexes, "connectionID", "1"); rec.Code != http.StatusForbidden || body["code"] != "source_scope_denied" {
		t.Fatalf("out of scope status=%d body=%v", rec.Code, body)
	}
	if rec, _ := h.callWithParam(t, "/connections/1/indexes?database=app", h.handler.Indexes, "connectionID", "1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing table status=%d", rec.Code)
	}
}
