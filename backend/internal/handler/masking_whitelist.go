package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

type MaskingWhitelistHandler struct {
	dbConns   *repository.DBConnectionRepo
	whitelist *repository.MaskingWhitelistRepo
	audit     *repository.AuditRepo
	metadata  *MetadataHandler
}

func NewMaskingWhitelistHandler(dbConns *repository.DBConnectionRepo, whitelist *repository.MaskingWhitelistRepo, audit *repository.AuditRepo) *MaskingWhitelistHandler {
	return &MaskingWhitelistHandler{
		dbConns:   dbConns,
		whitelist: whitelist,
		audit:     audit,
		metadata:  NewMetadataHandler(dbConns, nil),
	}
}

// GET /masking-whitelist
func (h *MaskingWhitelistHandler) List(w http.ResponseWriter, r *http.Request) {
	entries, err := h.whitelist.List(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list failed")
		return
	}
	if entries == nil {
		entries = []model.MaskingWhitelist{}
	}
	jsonOK(w, map[string]any{"whitelist": entries})
}

// GET /masking-whitelist/connections
func (h *MaskingWhitelistHandler) ListConnections(w http.ResponseWriter, r *http.Request) {
	connections, err := h.dbConns.List(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list masking connections failed")
		return
	}
	jsonOK(w, map[string]any{"connections": connections})
}

// GET /masking-whitelist/connections/{id}/metadata
func (h *MaskingWhitelistHandler) ListMetadata(w http.ResponseWriter, r *http.Request) {
	connID, conn, resolvedConn, password, ok := h.resolveMySQLConnection(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	selectedDatabase := strings.TrimSpace(r.URL.Query().Get("database"))
	selectedSchema := strings.TrimSpace(r.URL.Query().Get("schema"))
	response, err := h.metadata.loadMetadata(ctx, resolvedConn, password, selectedDatabase, selectedSchema)
	if err != nil {
		writeMetadataQueryError(w, "masking_whitelist_metadata", conn, selectedDatabase, "", "", err)
		return
	}
	_ = connID
	jsonOK(w, response)
}

// GET /masking-whitelist/connections/{id}/metadata/{schema}/{table}/columns
func (h *MaskingWhitelistHandler) ListColumns(w http.ResponseWriter, r *http.Request) {
	_, conn, resolvedConn, password, ok := h.resolveMySQLConnection(w, r)
	if !ok {
		return
	}

	schema := chi.URLParam(r, "schema")
	table := chi.URLParam(r, "table")
	if schema == "" || table == "" {
		jsonErr(w, http.StatusBadRequest, "schema and table are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	selectedDatabase := strings.TrimSpace(r.URL.Query().Get("database"))
	columns, resolvedDatabase, err := h.metadata.loadColumns(ctx, resolvedConn, password, selectedDatabase, schema, table)
	if err != nil {
		writeMetadataQueryError(w, "masking_whitelist_columns", conn, selectedDatabase, schema, table, err)
		return
	}

	jsonOK(w, map[string]any{
		"database": resolvedDatabase,
		"schema":   schema,
		"table":    table,
		"columns":  columns,
	})
}

func (h *MaskingWhitelistHandler) Create(w http.ResponseWriter, r *http.Request) {
	req, ok := parseMaskingWhitelistPayload(w, r)
	if !ok {
		return
	}
	if !h.validateMySQLConnection(w, r, req.DBConnectionID) {
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	entry := &model.MaskingWhitelist{
		DBConnectionID: req.DBConnectionID,
		DatabaseName:   req.DatabaseName,
		SchemaName:     req.SchemaName,
		TableName:      req.TableName,
		ColumnName:     req.ColumnName,
		Enabled:        true,
		CreatedBy:      userID,
	}

	created, err := h.whitelist.Create(r.Context(), entry)
	if err != nil {
		if repository.IsDuplicate(err) {
			jsonErr(w, http.StatusConflict, "A whitelist entry for the same connection, database, schema, table and column already exists. Edit the existing entry instead.")
			return
		}
		jsonErr(w, http.StatusInternalServerError, "create failed")
		return
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "setting_change",
		ResourceType: "masking_whitelist",
		ResourceID:   &created.ID,
		Details:      map[string]string{"database": created.DatabaseName, "table": created.TableName, "column": created.ColumnName},
	})

	jsonCreated(w, created)
}

// PATCH /masking-whitelist/{id}
func (h *MaskingWhitelistHandler) Patch(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid id")
		return
	}

	existing, err := h.whitelist.GetByID(r.Context(), id)
	if err != nil || existing == nil {
		jsonErr(w, http.StatusNotFound, "whitelist entry not found")
		return
	}

	var req struct {
		DBConnectionID *uint64 `json:"db_connection_id"`
		DatabaseName   *string `json:"database_name"`
		SchemaName     *string `json:"schema_name"`
		TableName      *string `json:"table_name"`
		ColumnName     *string `json:"column_name"`
		Enabled        *bool   `json:"enabled"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.DBConnectionID == nil && req.DatabaseName == nil && req.SchemaName == nil && req.TableName == nil && req.ColumnName == nil && req.Enabled != nil {
		updated, err := h.whitelist.SetEnabled(r.Context(), id, *req.Enabled)
		if err != nil {
			if repository.IsDuplicate(err) {
				jsonErr(w, http.StatusConflict, "Another whitelist entry already covers the same connection, database, schema, table and column. Change the target, or edit that entry.")
				return
			}
			jsonErr(w, http.StatusInternalServerError, "patch failed")
			return
		}

		userID := middleware.UserIDFromCtx(r.Context())
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID:      &userID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "setting_change",
			ResourceType: "masking_whitelist",
			ResourceID:   &id,
			Details:      map[string]string{"database": updated.DatabaseName, "table": updated.TableName, "column": updated.ColumnName, "action": "toggle"},
		})

		jsonOK(w, updated)
		return
	}

	if req.DBConnectionID == nil || req.DatabaseName == nil || req.TableName == nil || req.ColumnName == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id, database_name, table_name, and column_name are required")
		return
	}
	dbConnectionID := *req.DBConnectionID
	databaseName := strings.TrimSpace(*req.DatabaseName)
	schemaName := ""
	if req.SchemaName != nil {
		schemaName = strings.TrimSpace(*req.SchemaName)
	}
	tableName := strings.TrimSpace(*req.TableName)
	columnName := strings.TrimSpace(*req.ColumnName)
	if dbConnectionID == 0 || databaseName == "" || tableName == "" || columnName == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id, database_name, table_name, and column_name are required")
		return
	}
	if !h.validateMySQLConnection(w, r, dbConnectionID) {
		return
	}

	existing.DBConnectionID = dbConnectionID
	existing.DatabaseName = databaseName
	existing.SchemaName = schemaName
	existing.TableName = tableName
	existing.ColumnName = columnName
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}

	updated, err := h.whitelist.Patch(r.Context(), existing)
	if err != nil {
		if repository.IsDuplicate(err) {
			jsonErr(w, http.StatusConflict, "Another whitelist entry already covers the same connection, database, schema, table and column. Change the target, or edit that entry.")
			return
		}
		jsonErr(w, http.StatusInternalServerError, "patch failed")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "setting_change",
		ResourceType: "masking_whitelist",
		ResourceID:   &id,
		Details:      map[string]string{"database": updated.DatabaseName, "table": updated.TableName, "column": updated.ColumnName, "action": "update"},
	})

	jsonOK(w, updated)
}

// DELETE /masking-whitelist/{id}
func (h *MaskingWhitelistHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid id")
		return
	}

	existing, err := h.whitelist.GetByID(r.Context(), id)
	if err != nil || existing == nil {
		jsonErr(w, http.StatusNotFound, "whitelist entry not found")
		return
	}

	if err := h.whitelist.Delete(r.Context(), id); err != nil {
		jsonErr(w, http.StatusInternalServerError, "delete failed")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "setting_change",
		ResourceType: "masking_whitelist",
		ResourceID:   &id,
		Details:      map[string]string{"action": "delete"},
	})

	w.WriteHeader(http.StatusNoContent)
}

func parseMaskingWhitelistPayload(w http.ResponseWriter, r *http.Request) (*struct {
	DBConnectionID uint64 `json:"db_connection_id"`
	DatabaseName   string `json:"database_name"`
	SchemaName     string `json:"schema_name"`
	TableName      string `json:"table_name"`
	ColumnName     string `json:"column_name"`
}, bool) {
	var req struct {
		DBConnectionID uint64 `json:"db_connection_id"`
		DatabaseName   string `json:"database_name"`
		SchemaName     string `json:"schema_name"`
		TableName      string `json:"table_name"`
		ColumnName     string `json:"column_name"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	req.DatabaseName = strings.TrimSpace(req.DatabaseName)
	req.SchemaName = strings.TrimSpace(req.SchemaName)
	req.TableName = strings.TrimSpace(req.TableName)
	req.ColumnName = strings.TrimSpace(req.ColumnName)
	if req.DBConnectionID == 0 || req.DatabaseName == "" || req.TableName == "" || req.ColumnName == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id, database_name, table_name, and column_name are required")
		return nil, false
	}
	return &req, true
}

func (h *MaskingWhitelistHandler) validateMySQLConnection(w http.ResponseWriter, r *http.Request, connID uint64) bool {
	conn, err := h.dbConns.GetByID(r.Context(), connID)
	if err != nil || conn == nil {
		jsonErr(w, http.StatusNotFound, "db connection not found")
		return false
	}
	if !supportsSQLMasking(conn) {
		jsonErr(w, http.StatusUnprocessableEntity, "only mysql and postgresql connections support masking whitelist")
		return false
	}
	return true
}

func (h *MaskingWhitelistHandler) resolveMySQLConnection(w http.ResponseWriter, r *http.Request) (uint64, *model.DBConnection, *model.DBConnection, string, bool) {
	connID, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid id")
		return 0, nil, nil, "", false
	}

	conn, err := h.dbConns.GetByID(r.Context(), connID)
	if err != nil || conn == nil {
		jsonErr(w, http.StatusNotFound, "connection not found")
		return 0, nil, nil, "", false
	}
	if !supportsSQLMasking(conn) {
		jsonErr(w, http.StatusUnprocessableEntity, "only mysql and postgresql connections support masking whitelist")
		return 0, nil, nil, "", false
	}

	resolvedConn, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadonly)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal error")
		return 0, nil, nil, "", false
	}
	return connID, conn, resolvedConn, password, true
}
