package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/tableschema"
	"github.com/go-chi/chi/v5"
)

// Metadata endpoints for the task form. They mirror Table Schema's but are
// gated by data_archive.read, so archive users need no table schema permission.

// GET /dba-tools/data-archive/connections
func (h *DataArchiveHandler) Connections(w http.ResponseWriter, r *http.Request) {
	connections, err := h.listConnections(r.Context(), middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load accessible connections failed")
		return
	}
	items := make([]map[string]any, 0, len(connections))
	for _, connection := range connections {
		if strings.EqualFold(connection.DBType, "mysql") {
			items = append(items, map[string]any{"id": connection.ID, "name": connection.Name})
		}
	}
	jsonOK(w, map[string]any{"items": items})
}

func (h *DataArchiveHandler) openPathConnection(w http.ResponseWriter, r *http.Request) (*scopedArchiveConnection, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "connectionID"), 10, 64)
	if err != nil || id == 0 {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "invalid connection id")
		return nil, false
	}
	return h.openScoped(w, r, id, "source")
}

// GET /dba-tools/data-archive/connections/{connectionID}/databases
func (h *DataArchiveHandler) Databases(w http.ResponseWriter, r *http.Request) {
	connection, ok := h.openPathConnection(w, r)
	if !ok {
		return
	}
	defer h.closeDB(connection.db)
	items, err := tableschema.ListDatabases(r.Context(), connection.db)
	if err != nil {
		dataArchiveError(w, http.StatusBadGateway, "metadata_query_failed", "read MySQL databases failed")
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

// GET /dba-tools/data-archive/connections/{connectionID}/tables?database=
func (h *DataArchiveHandler) Tables(w http.ResponseWriter, r *http.Request) {
	database := strings.TrimSpace(r.URL.Query().Get("database"))
	if database == "" {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "database is required")
		return
	}
	connection, ok := h.openPathConnection(w, r)
	if !ok {
		return
	}
	defer h.closeDB(connection.db)
	tables, err := tableschema.ListTables(r.Context(), connection.db, database)
	if err != nil {
		var stable *tableschema.StableError
		if errors.As(err, &stable) {
			// The database name itself is not valid (too long, control characters): the request's fault.
			dataArchiveError(w, http.StatusBadRequest, string(stable.Code), stable.Message)
			return
		}
		dataArchiveError(w, http.StatusBadGateway, "metadata_query_failed", "read MySQL tables failed")
		return
	}
	items := make([]string, 0, len(tables))
	for _, table := range tables {
		items = append(items, table.Name)
	}
	jsonOK(w, map[string]any{"items": items})
}

// GET /dba-tools/data-archive/connections/{connectionID}/indexes?database=&table=
// Lists the table's indexes so the form can offer only unique ones for moves.
func (h *DataArchiveHandler) Indexes(w http.ResponseWriter, r *http.Request) {
	database, table := strings.TrimSpace(r.URL.Query().Get("database")), strings.TrimSpace(r.URL.Query().Get("table"))
	if database == "" || table == "" {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "database and table are required")
		return
	}
	connection, ok := h.openPathConnection(w, r)
	if !ok {
		return
	}
	defer h.closeDB(connection.db)
	info, err := dataarchive.InspectTable(r.Context(), connection.db, database, table)
	if err != nil {
		dataArchiveError(w, http.StatusBadGateway, "metadata_query_failed", "read table indexes failed")
		return
	}
	if info == nil {
		dataArchiveError(w, http.StatusNotFound, dataarchive.SourceNotFound, "table does not exist")
		return
	}
	jsonOK(w, map[string]any{"items": info.Indexes, "columns": info.ColumnNames()})
}
