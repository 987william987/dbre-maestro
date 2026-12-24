package handler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/tableschema"
)

type dataArchiveSettingsReader interface {
	Get(context.Context) (*model.PlatformSettings, error)
}

type dataArchiveStore interface {
	GetTask(context.Context, uint64) (*model.DataArchiveTask, error)
	DestOwnedByOtherTask(context.Context, uint64, string, string, uint64) (bool, error)
	CreateTask(context.Context, repository.DataArchiveTaskInput) (*model.DataArchiveTask, error)
	UpdateTask(context.Context, uint64, uint, repository.DataArchiveTaskInput) (*model.DataArchiveTask, error)
	ListTasksScoped(context.Context, []uint64, uint, uint) ([]model.DataArchiveTask, uint64, error)
	SetTaskActive(context.Context, uint64, uint, bool, *time.Time, uint64) (*model.DataArchiveTask, error)
	DeleteTask(context.Context, uint64, uint) error
	ListRunsForTask(context.Context, uint64, uint) ([]model.DataArchiveRun, error)
	UpdateSchemaHashes(context.Context, uint64, string, *string) error
	CreateRun(context.Context, repository.DataArchiveRunInput) (*model.DataArchiveRun, error)
	GetRun(context.Context, uint64) (*model.DataArchiveRun, error)
	ListEvents(context.Context, uint64, uint64, uint) ([]model.DataArchiveRunEvent, error)
	RequestStop(context.Context, uint64, uint64) (bool, error)
	CreateSkippedRun(context.Context, repository.DataArchiveRunInput, string, string) (*model.DataArchiveRun, error)
	ListDueTasks(context.Context, time.Time, uint) ([]model.DataArchiveTask, error)
	ClaimDueTask(context.Context, uint64, time.Time, *time.Time) (bool, error)
}

// DataArchiveHandler serves /api/dba-tools/data-archive.
// See docs/specs/active/20261020-data-archive-spec.md.
type DataArchiveHandler struct {
	settings        dataArchiveSettingsReader
	toolPath        string
	resolver        tableschema.CredentialResolver
	canAccess       func(context.Context, uint64, uint64) (bool, error)
	get             func(context.Context, uint64) (*model.DBConnection, error)
	openReadonly    func(context.Context, tableschema.CredentialResolver, *model.DBConnection) (*sql.DB, error)
	readiness       func(context.Context, string) dataarchive.Readiness
	dryRun          func(context.Context, string, dataarchive.Invocation, dataarchive.Credential, *dataarchive.Credential) ([]string, error)
	previews        *dataarchive.PreviewTokenStore
	store           dataArchiveStore
	listConnections func(context.Context, uint64) ([]model.DBConnection, error)
	closeDB         func(*sql.DB)
	getUser         func(context.Context, uint64) (*model.User, error)
	getPermissions  func(context.Context, uint64) ([]string, error)
	now             func() time.Time
	logAudit        func(context.Context, repository.AuditEntry) error
	broker          *realtime.Broker
}

func NewDataArchiveHandler(settings *repository.SettingsRepo, connections *repository.DBConnectionRepo, users *repository.UserRepo, store *repository.DataArchiveRepo, audit *repository.AuditRepo, broker *realtime.Broker, toolPath string) *DataArchiveHandler {
	return &DataArchiveHandler{
		broker:   broker,
		settings: settings,
		toolPath: toolPath,
		resolver: connections,
		canAccess: func(ctx context.Context, userID, connectionID uint64) (bool, error) {
			return userCanAccessConnection(ctx, users, userID, connectionID)
		},
		get:          connections.GetByID,
		openReadonly: tableschema.OpenReadonly,
		readiness:    dataarchive.ToolReadiness,
		dryRun:       dataarchive.DryRun,
		previews:     dataarchive.NewPreviewTokenStore(),
		store:        store,
		listConnections: func(ctx context.Context, userID uint64) ([]model.DBConnection, error) {
			return listAccessibleConnections(ctx, connections, users, userID)
		},
		logAudit:       audit.Log,
		closeDB:        func(db *sql.DB) { _ = db.Close() },
		getUser:        users.GetByID,
		getPermissions: users.GetEffectivePermissionKeys,
		now:            time.Now,
	}
}

const dataArchivePreviewTimeout = 60 * time.Second

func dataArchiveError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": message})
}

// writeDataArchiveFailure maps validation errors to 422 with their stable code;
// anything else is a database or tool problem the user cannot fix by editing input.
func writeDataArchiveFailure(w http.ResponseWriter, err error, message string) {
	var validation *dataarchive.ValidationError
	if errors.As(err, &validation) {
		dataArchiveError(w, http.StatusUnprocessableEntity, validation.Code, validation.Message)
		return
	}
	if refusal, ok := statementRefusal(err); ok {
		dataArchiveError(w, http.StatusUnprocessableEntity, "statement_rejected", "MySQL rejected the condition: "+refusal+". Fix the WHERE clause and preview again.")
		return
	}
	if status, refusal, ok := targetRefusal(err); ok {
		dataArchiveError(w, status, "metadata_query_failed", refusal)
		return
	}
	if status, code, refusal, ok := connectFailure(nil, model.DBCredentialRoleReadonly, err); ok {
		dataArchiveError(w, status, code, refusal)
		return
	}
	slog.Warn("data archive target query failed", "err", err)
	dataArchiveError(w, http.StatusInternalServerError, "metadata_query_failed", message)
}

// GET /dba-tools/data-archive/readiness
// UseToolReadiness replaces how the handler learns whether pt-archiver is
// usable. The default starts the tool on every call.
func (h *DataArchiveHandler) UseToolReadiness(readiness func(context.Context, string) dataarchive.Readiness) {
	h.readiness = readiness
}

func (h *DataArchiveHandler) Readiness(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return
	}
	jsonOK(w, map[string]any{
		"enabled": settings.DataArchiveEnabled,
		"tool":    h.readiness(r.Context(), h.toolPath),
	})
}

type dataArchiveTarget struct {
	ConnectionID uint64 `json:"connection_id"`
	Database     string `json:"database"`
	Table        string `json:"table"`
	Index        string `json:"index,omitempty"`
}

type dataArchivePreviewRequest struct {
	// TaskID is set when previewing a change to an existing task.
	TaskID  uint64              `json:"task_id,omitempty"`
	Mode    dataarchive.Mode    `json:"mode"`
	Source  dataArchiveTarget   `json:"source"`
	Dest    *dataArchiveTarget  `json:"dest,omitempty"`
	Where   string              `json:"where"`
	Options dataarchive.Options `json:"options"`
}

type dataArchiveDestCheck struct {
	Compatible  bool   `json:"compatible"`
	Empty       bool   `json:"empty"`
	LocalInfile bool   `json:"local_infile"`
	UniqueKey   bool   `json:"unique_key"`
	Version     string `json:"version"`
}

type dataArchivePreviewResponse struct {
	PreviewToken     string                    `json:"preview_token"`
	ExpiresAt        time.Time                 `json:"expires_at"`
	NormalizedWhere  string                    `json:"normalized_where"`
	Options          dataarchive.Options       `json:"options"`
	Explain          dataarchive.ExplainResult `json:"explain"`
	Estimate         dataarchive.ExplainResult `json:"estimate"`
	DryRunStatements []string                  `json:"dry_run_statements"`
	Warnings         []string                  `json:"warnings"`
	SourceVersion    string                    `json:"source_version"`
	DestCheck        *dataArchiveDestCheck     `json:"dest_check,omitempty"`
}

type scopedArchiveConnection struct {
	connection *model.DBConnection
	db         *sql.DB
}

func (h *DataArchiveHandler) openScoped(w http.ResponseWriter, r *http.Request, connectionID uint64, side string) (*scopedArchiveConnection, bool) {
	if connectionID == 0 {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", side+" connection is required")
		return nil, false
	}
	allowed, err := h.canAccess(r.Context(), middleware.UserIDFromCtx(r.Context()), connectionID)
	if err != nil {
		dataArchiveError(w, http.StatusInternalServerError, "scope_check_failed", "database scope check failed")
		return nil, false
	}
	if !allowed {
		dataArchiveError(w, http.StatusForbidden, side+"_scope_denied", "access to the "+side+" connection is not allowed")
		return nil, false
	}
	connection, err := h.get(r.Context(), connectionID)
	if err != nil {
		dataArchiveError(w, http.StatusInternalServerError, "connection_load_failed", "load "+side+" connection failed")
		return nil, false
	}
	if connection == nil || !strings.EqualFold(connection.DBType, "mysql") {
		dataArchiveError(w, http.StatusNotFound, "unsupported_engine", side+" MySQL connection not found")
		return nil, false
	}
	db, err := h.openReadonly(r.Context(), h.resolver, connection)
	if err != nil {
		if status, code, message, ok := connectFailure(connection, model.DBCredentialRoleReadonly, err); ok {
			dataArchiveError(w, status, code, message)
			return nil, false
		}
		if status, message, ok := targetRefusal(err); ok {
			dataArchiveError(w, status, "connection_unavailable", message)
			return nil, false
		}
		slog.Warn("open data archive connection failed", "connection_id", connection.ID, "side", side, "err", err)
		dataArchiveError(w, http.StatusUnprocessableEntity, "connection_unavailable", side+` readonly connection is unavailable: the read-only account of connection "`+connection.Name+`" could not be used. Ask a DBA to check it on the Database Connections page.`)
		return nil, false
	}
	return &scopedArchiveConnection{connection: connection, db: db}, true
}

func (h *DataArchiveHandler) credential(connection *model.DBConnection) (dataarchive.Credential, error) {
	resolved, password, err := h.resolver.ResolveCredential(connection, model.DBCredentialRoleReadwrite)
	if err != nil {
		return dataarchive.Credential{}, &dataarchive.ValidationError{Code: "readwrite_credential_unavailable", Message: "readwrite credential is not configured"}
	}
	return dataarchive.Credential{Host: resolved.Host, Port: uint16(resolved.Port), User: resolved.Username, Password: password}, nil
}

// validatedArchive is an archive definition that passed every preview check.
type validatedArchive struct {
	req          dataArchivePreviewRequest
	where        string
	existing     *model.DataArchiveTask
	source       *scopedArchiveConnection
	dest         *scopedArchiveConnection
	sourceServer dataarchive.ServerInfo
	sourceTable  *dataarchive.TableInfo
	destCheck    *dataArchiveDestCheck
	destTable    *dataarchive.TableInfo
	fingerprint  string
	closers      []func()
}

func (v *validatedArchive) close() {
	for _, closer := range v.closers {
		closer()
	}
}

// validateArchive runs every check shared by preview, create and update. It
// writes the error response itself and returns false on failure. The
// fingerprint it computes is what a preview token is bound to.
func (h *DataArchiveHandler) validateArchive(w http.ResponseWriter, r *http.Request, req dataArchivePreviewRequest) (*validatedArchive, bool) {
	if !req.Mode.Valid() {
		dataArchiveError(w, http.StatusUnprocessableEntity, dataarchive.InvalidMode, "unknown archive mode")
		return nil, false
	}
	if (req.Dest != nil) != req.Mode.IsMove() {
		dataArchiveError(w, http.StatusUnprocessableEntity, dataarchive.InvalidMode, "destination is required for move modes only")
		return nil, false
	}
	if req.Mode == dataarchive.ModeMoveSameInstance && req.Dest.ConnectionID != req.Source.ConnectionID {
		dataArchiveError(w, http.StatusUnprocessableEntity, dataarchive.InvalidMode, "move_same_instance requires the destination on the source connection")
		return nil, false
	}
	if req.Mode == dataarchive.ModeMoveCrossInstance && req.Dest.ConnectionID == req.Source.ConnectionID {
		dataArchiveError(w, http.StatusUnprocessableEntity, dataarchive.InvalidMode, "move_cross_instance requires a different destination connection")
		return nil, false
	}
	req.Options = req.Options.WithDefaults()
	if err := req.Options.Validate(); err != nil {
		writeDataArchiveFailure(w, err, "")
		return nil, false
	}
	ctx := r.Context()
	settings, err := h.settings.Get(ctx)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return nil, false
	}
	if !settings.DataArchiveEnabled {
		dataArchiveError(w, http.StatusConflict, "data_archive_disabled", "data archive is disabled in settings")
		return nil, false
	}
	if !h.readiness(ctx, h.toolPath).Available {
		dataArchiveError(w, http.StatusConflict, "tool_unavailable", "pt-archiver is not available in this image")
		return nil, false
	}

	v := &validatedArchive{req: req}
	ok := false
	defer func() {
		if !ok {
			v.close()
		}
	}()
	if req.TaskID != 0 {
		var found bool
		if v.existing, found = h.scopedTask(w, r, req.TaskID); !found {
			return nil, false
		}
	}
	var opened bool
	if v.source, opened = h.openScoped(w, r, req.Source.ConnectionID, "source"); !opened {
		return nil, false
	}
	v.closers = append(v.closers, func() { h.closeDB(v.source.db) })
	if v.sourceServer, err = dataarchive.InspectServer(ctx, v.source.db); err != nil {
		writeDataArchiveFailure(w, err, "inspect source server failed")
		return nil, false
	}
	if v.sourceTable, err = dataarchive.InspectTable(ctx, v.source.db, req.Source.Database, req.Source.Table); err != nil {
		writeDataArchiveFailure(w, err, "inspect source table failed")
		return nil, false
	}
	if err := dataarchive.CheckSource(v.sourceServer, v.sourceTable); err != nil {
		writeDataArchiveFailure(w, err, "")
		return nil, false
	}
	if err := dataarchive.CheckSourceIndex(req.Mode, v.sourceTable, req.Source.Index); err != nil {
		writeDataArchiveFailure(w, err, "")
		return nil, false
	}
	if v.where, err = dataarchive.NormalizeWhere(req.Where, req.Source.Table, v.sourceTable.ColumnNames()); err != nil {
		writeDataArchiveFailure(w, err, "")
		return nil, false
	}

	destSchemaSHA := ""
	if req.Mode.IsMove() {
		v.dest = v.source
		if req.Mode == dataarchive.ModeMoveCrossInstance {
			if v.dest, opened = h.openScoped(w, r, req.Dest.ConnectionID, "dest"); !opened {
				return nil, false
			}
			v.closers = append(v.closers, func() { h.closeDB(v.dest.db) })
		}
		destServer, err := dataarchive.InspectServer(ctx, v.dest.db)
		if err != nil {
			writeDataArchiveFailure(w, err, "inspect destination server failed")
			return nil, false
		}
		if v.destTable, err = dataarchive.InspectTable(ctx, v.dest.db, req.Dest.Database, req.Dest.Table); err != nil {
			writeDataArchiveFailure(w, err, "inspect destination table failed")
			return nil, false
		}
		empty := false
		if v.destTable != nil {
			if empty, err = dataarchive.TableIsEmpty(ctx, v.dest.db, req.Dest.Database, req.Dest.Table); err != nil {
				writeDataArchiveFailure(w, err, "check destination rows failed")
				return nil, false
			}
		}
		owned, err := h.store.DestOwnedByOtherTask(ctx, req.Dest.ConnectionID, req.Dest.Database, req.Dest.Table, req.TaskID)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "check destination owner failed")
			return nil, false
		}
		if owned {
			dataArchiveError(w, http.StatusUnprocessableEntity, "dest_owned", "destination table already belongs to another archive task")
			return nil, false
		}
		// A task keeps archiving into the rows it already wrote; only a task that
		// takes a destination over (new task or changed destination) needs it empty.
		if err := dataarchive.CheckMoveDest(dataarchive.MoveDestCheck{
			SameServer: req.Mode == dataarchive.ModeMoveSameInstance, Server: destServer,
			Source: v.sourceTable, Dest: v.destTable, DestIsEmpty: empty, RequireEmpty: !keepsDestination(v.existing, req.Dest),
		}); err != nil {
			writeDataArchiveFailure(w, err, "")
			return nil, false
		}
		destSchemaSHA = v.destTable.CreateTableSHA256
		v.destCheck = &dataArchiveDestCheck{Compatible: true, Empty: empty, LocalInfile: destServer.LocalInfile, UniqueKey: v.destTable.HasUniqueKey, Version: destServer.Version}
	}
	v.req = req
	v.fingerprint = dataArchivePreviewFingerprint(req, v.where, v.sourceTable.CreateTableSHA256, destSchemaSHA)
	ok = true
	return v, true
}

// POST /dba-tools/data-archive/preview
func (h *DataArchiveHandler) Preview(w http.ResponseWriter, r *http.Request) {
	var req dataArchivePreviewRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		dataArchiveError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dataArchivePreviewTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	v, ok := h.validateArchive(w, r, req)
	if !ok {
		return
	}
	defer v.close()
	req = v.req

	sourceCredential, err := h.credential(v.source.connection)
	if err != nil {
		writeDataArchiveFailure(w, err, "")
		return
	}
	inv := dataarchive.Invocation{
		Mode:    req.Mode,
		Source:  dataarchive.Endpoint{Host: sourceCredential.Host, Port: sourceCredential.Port, Database: req.Source.Database, Table: req.Source.Table, Index: req.Source.Index},
		Where:   v.where,
		Options: req.Options,
	}
	if req.Mode == dataarchive.ModePurge && req.Source.Index != "" {
		if inv.Columns, err = dataarchive.PurgeColumns(v.sourceTable, req.Source.Index); err != nil {
			writeDataArchiveFailure(w, err, "")
			return
		}
	}
	var destCredential *dataarchive.Credential
	if req.Mode.IsMove() {
		credential, err := h.credential(v.dest.connection)
		if err != nil {
			writeDataArchiveFailure(w, err, "")
			return
		}
		destCredential = &credential
		inv.Dest = &dataarchive.Endpoint{Host: credential.Host, Port: credential.Port, Database: req.Dest.Database, Table: req.Dest.Table}
	}
	response := dataArchivePreviewResponse{NormalizedWhere: v.where, Options: req.Options, SourceVersion: v.sourceServer.Version, Warnings: []string{}, DestCheck: v.destCheck}
	statements, err := h.dryRun(ctx, h.toolPath, inv, sourceCredential, destCredential)
	if err != nil {
		writeDataArchiveFailure(w, err, "pt-archiver dry-run failed")
		return
	}
	response.DryRunStatements = statements
	if response.Explain, err = dataarchive.ExplainSelect(ctx, v.source.db, statements[0]); err != nil {
		writeDataArchiveFailure(w, err, "explain first batch failed")
		return
	}
	if response.Estimate, err = dataarchive.EstimateMatchingRows(ctx, v.source.db, req.Source.Database, req.Source.Table, v.where); err != nil {
		writeDataArchiveFailure(w, err, "estimate matching rows failed")
		return
	}
	if strings.EqualFold(response.Explain.AccessType, "ALL") {
		response.Warnings = append(response.Warnings, "full_table_scan")
	}
	token, expiresAt, err := h.previews.Issue(middleware.UserIDFromCtx(ctx), v.fingerprint)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "issue preview token failed")
		return
	}
	response.PreviewToken, response.ExpiresAt = token, expiresAt
	jsonOK(w, response)
}

// scopedTask loads a task the caller may see: both its connections must be in
// the caller's DB scope. Anything else is reported as not found.
func (h *DataArchiveHandler) scopedTask(w http.ResponseWriter, r *http.Request, id uint64) (*model.DataArchiveTask, bool) {
	task, err := h.store.GetTask(r.Context(), id)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load archive task failed")
		return nil, false
	}
	if task != nil {
		connections := []uint64{task.SourceConnectionID}
		if task.DestConnectionID != nil {
			connections = append(connections, *task.DestConnectionID)
		}
		for _, connectionID := range connections {
			allowed, err := h.canAccess(r.Context(), middleware.UserIDFromCtx(r.Context()), connectionID)
			if err != nil {
				dataArchiveError(w, http.StatusInternalServerError, "scope_check_failed", "database scope check failed")
				return nil, false
			}
			if !allowed {
				task = nil
				break
			}
		}
	}
	if task == nil {
		dataArchiveError(w, http.StatusNotFound, "task_not_found", "archive task not found")
		return nil, false
	}
	return task, true
}

func keepsDestination(task *model.DataArchiveTask, dest *dataArchiveTarget) bool {
	if task == nil || task.DestConnectionID == nil || task.DestDatabase == nil || task.DestTable == nil || dest == nil {
		return false
	}
	return repository.DataArchiveTableKey(*task.DestConnectionID, *task.DestDatabase, *task.DestTable) ==
		repository.DataArchiveTableKey(dest.ConnectionID, dest.Database, dest.Table)
}

// dataArchivePreviewFingerprint binds a preview token to the normalized request
// and both table schemas, so creating a task with anything else is rejected.
func dataArchivePreviewFingerprint(req dataArchivePreviewRequest, where, sourceSchemaSHA, destSchemaSHA string) string {
	req.Where = where
	payload, _ := json.Marshal(struct {
		Request    dataArchivePreviewRequest `json:"request"`
		SourceHash string                    `json:"source_schema_sha256"`
		DestHash   string                    `json:"dest_schema_sha256"`
	}{req, sourceSchemaSHA, destSchemaSHA})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
