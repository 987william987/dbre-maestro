package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/go-chi/chi/v5"
)

type fakeChangePlanStore struct {
	created      bool
	input        repository.ChangePlanCreateInput
	plan         *model.ChangePlan
	submit       bool
	ticketInputs []repository.ChangePlanTicketInput
	filter       repository.ChangePlanListFilter
	retried      bool
	terminalized bool
	terminalErr  error
}

func (f *fakeChangePlanStore) Create(_ context.Context, input repository.ChangePlanCreateInput) (*model.ChangePlan, error) {
	// Mirror the real repository so a handler producing input it would reject fails here too.
	if err := repository.ValidateChangePlanCreateInput(input); err != nil {
		return nil, err
	}
	f.created = true
	f.input = input
	return f.plan, nil
}
func (f *fakeChangePlanStore) GetOwnedByID(context.Context, uint64, uint64) (*model.ChangePlan, error) {
	return f.plan, nil
}
func (f *fakeChangePlanStore) GetByID(context.Context, uint64) (*model.ChangePlan, error) {
	return f.plan, nil
}
func (f *fakeChangePlanStore) List(_ context.Context, filter repository.ChangePlanListFilter, _, _ uint) ([]model.ChangePlan, uint64, error) {
	f.filter = filter
	return nil, 0, nil
}
func (f *fakeChangePlanStore) UpdateDraft(context.Context, uint64, uint64, repository.ChangePlanCreateInput) (bool, error) {
	return false, nil
}
func (f *fakeChangePlanStore) Submit(context.Context, uint64, uint64, string) (bool, error) {
	return f.submit, nil
}

func (f *fakeChangePlanStore) SubmitWithTickets(_ context.Context, _, _ uint64, _ string, inputs []repository.ChangePlanTicketInput) (bool, []model.Ticket, error) {
	f.ticketInputs = inputs
	return f.submit, nil, nil
}
func (f *fakeChangePlanStore) RetryNeedsAdminAttention(context.Context, uint64, uint64) (bool, error) {
	f.retried = true
	if f.plan != nil {
		f.plan.Status = model.ChangePlanStatusActive
	}
	return true, nil
}
func (f *fakeChangePlanStore) Terminalize(_ context.Context, input repository.ChangePlanTerminalizeInput) (*repository.ChangePlanTerminalizeResult, error) {
	f.terminalized = true
	if f.terminalErr != nil {
		return nil, f.terminalErr
	}
	if f.plan != nil {
		f.plan.Status = input.TargetStatus
	}
	return &repository.ChangePlanTerminalizeResult{PlanID: input.PlanID, TargetStatus: input.TargetStatus}, nil
}

func changePlanTestRequest(method, body string) *http.Request {
	req := httptest.NewRequest(method, "/change-plans", strings.NewReader(body))
	return req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, uint64(7)))
}

func withChangePlanID(req *http.Request, id string) *http.Request {
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", id)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
}

func TestChangePlanCreateRejectsUnsupportedTypeBeforeScopeOrPersistence(t *testing.T) {
	store := &fakeChangePlanStore{}
	scopeCalls := 0
	h := &ChangePlanHandler{plans: store, canAccess: func(context.Context, uint64, uint64) (bool, error) { scopeCalls++; return true, nil }}
	rec := httptest.NewRecorder()
	h.Create(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","stages":[{"position":1,"items":[{"position":1,"ticket_type":"redis_command","db_connection_id":2,"database_name":"app","title":"change","sql_content":"SET a b"}]}]}`))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "unsupported_change_plan_ticket_type") || store.created || scopeCalls != 0 {
		t.Fatalf("response=%d %s created=%v scope_calls=%d", rec.Code, rec.Body.String(), store.created, scopeCalls)
	}
}

func TestChangePlanPreviewAndCreateRejectStagesThatDoNotMapToOneChildTicket(t *testing.T) {
	tests := []struct {
		name   string
		method string
		body   string
	}{
		{name: "preview rejects empty stage", method: "preview", body: `{"title":"release","stages":[{"position":1,"items":[]}]}`},
		{name: "preview rejects multiple items", method: "preview", body: `{"title":"release","stages":[{"position":1,"items":[{"position":1,"ticket_type":"ddl","db_connection_id":2,"database_name":"app","title":"first","sql_content":"CREATE TABLE a(id int)"},{"position":2,"ticket_type":"dml","db_connection_id":2,"database_name":"app","title":"second","sql_content":"INSERT INTO a VALUES (1)"}]}]}`},
		{name: "create rejects empty stage", method: "create", body: `{"title":"release","stages":[{"position":1,"items":[]}]}`},
		{name: "create rejects multiple items", method: "create", body: `{"title":"release","stages":[{"position":1,"items":[{"position":1,"ticket_type":"ddl","db_connection_id":2,"database_name":"app","title":"first","sql_content":"CREATE TABLE a(id int)"},{"position":2,"ticket_type":"dml","db_connection_id":2,"database_name":"app","title":"second","sql_content":"INSERT INTO a VALUES (1)"}]}]}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeChangePlanStore{}
			scopeCalls := 0
			h := &ChangePlanHandler{plans: store, canAccess: func(context.Context, uint64, uint64) (bool, error) {
				scopeCalls++
				return true, nil
			}}
			rec := httptest.NewRecorder()
			if tt.method == "preview" {
				h.Preview(rec, changePlanTestRequest(http.MethodPost, tt.body))
			} else {
				h.Create(rec, changePlanTestRequest(http.MethodPost, tt.body))
			}
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_stage_order") || store.created || scopeCalls != 0 {
				t.Fatalf("response=%d %s created=%v scope_calls=%d", rec.Code, rec.Body.String(), store.created, scopeCalls)
			}
		})
	}
}

func TestChangePlanCreateStopsBeforePersistenceWhenScopeDenied(t *testing.T) {
	store := &fakeChangePlanStore{}
	h := &ChangePlanHandler{plans: store, canAccess: func(context.Context, uint64, uint64) (bool, error) { return false, nil }}
	rec := httptest.NewRecorder()
	h.Create(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","stages":[{"position":1,"items":[{"position":1,"ticket_type":"ddl","db_connection_id":2,"database_name":"app","title":"change","sql_content":"CREATE TABLE t(id int)"}]}]}`))
	if rec.Code != http.StatusForbidden || store.created {
		t.Fatalf("response=%d %s created=%v", rec.Code, rec.Body.String(), store.created)
	}
}

func TestChangePlanDetailDoesNotRevealAnotherUsersPlan(t *testing.T) {
	h := &ChangePlanHandler{plans: &fakeChangePlanStore{plan: nil}}
	rec := httptest.NewRecorder()
	h.Get(rec, withChangePlanID(changePlanTestRequest(http.MethodGet, ""), "9"))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "change_plan_not_found") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanListUsesOrdinaryTicketFullQueueBoundary(t *testing.T) {
	store := &fakeChangePlanStore{}
	h := &ChangePlanHandler{plans: store, canViewFull: func(context.Context, uint64) (bool, error) { return true, nil }}
	rec := httptest.NewRecorder()
	h.List(rec, changePlanTestRequest(http.MethodGet, ""))
	if rec.Code != http.StatusOK || store.filter.OwnerID != nil {
		t.Fatalf("response=%d owner=%v; full queue viewer must not be owner-scoped", rec.Code, store.filter.OwnerID)
	}

	h.canViewFull = func(context.Context, uint64) (bool, error) { return false, nil }
	rec = httptest.NewRecorder()
	h.List(rec, changePlanTestRequest(http.MethodGet, ""))
	if store.filter.OwnerID == nil || *store.filter.OwnerID != 7 {
		t.Fatalf("owner=%v; ordinary viewer must be scoped to self", store.filter.OwnerID)
	}
}

func TestChangePlanContinuationExcludesCompletedCurrentItemsAndKeepsRemainingStages(t *testing.T) {
	position := uint(2)
	completed := model.TicketStatusCompleted
	failed := model.TicketStatusFailed
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, PlanNo: "CP-009", Title: "release", Status: model.ChangePlanStatusFailed, CurrentStagePosition: &position, Stages: []model.ChangePlanStage{
		{Position: 1, Items: []model.ChangePlanItem{{SQLContent: "CREATE TABLE done(id int)"}}},
		{Position: 2, Items: []model.ChangePlanItem{{DBConnectionID: 2, DatabaseName: "app", SQLContent: "ALTER TABLE done ADD COLUMN name varchar(30)", ChildTicketStatus: &completed}, {DBConnectionID: 2, DatabaseName: "app", SQLContent: "INSERT INTO missing VALUES (1)", ChildTicketStatus: &failed}}},
		{Position: 3, Items: []model.ChangePlanItem{{DBConnectionID: 3, DatabaseName: "reporting", SQLContent: "INSERT INTO audit VALUES (1)"}}},
	}}}
	h := &ChangePlanHandler{plans: store}
	rec := httptest.NewRecorder()
	h.Continuation(rec, withChangePlanID(changePlanTestRequest(http.MethodGet, ""), "9"))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "ALTER TABLE done") || !strings.Contains(rec.Body.String(), "INSERT INTO missing") || !strings.Contains(rec.Body.String(), "INSERT INTO audit") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanWithdrawTerminalizesOnlyTheOwnedPlan(t *testing.T) {
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, SubmitterID: 7, Status: model.ChangePlanStatusActive}}
	h := &ChangePlanHandler{plans: store}
	rec := httptest.NewRecorder()
	h.Withdraw(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, ""), "9"))
	if rec.Code != http.StatusOK || !store.terminalized || store.plan.Status != model.ChangePlanStatusWithdrawn {
		t.Fatalf("response=%d %s terminalized=%v", rec.Code, rec.Body.String(), store.terminalized)
	}
}

func TestChangePlanWithdrawReturnsConflictWhenAChildIsExecuting(t *testing.T) {
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, SubmitterID: 7, Status: model.ChangePlanStatusActive}, terminalErr: repository.ErrChangePlanExecutingChild}
	h := &ChangePlanHandler{plans: store}
	rec := httptest.NewRecorder()
	h.Withdraw(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, ""), "9"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "invalid_change_plan_transition") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanRetryRequiresAdminOrDBAAndResolvedBlocker(t *testing.T) {
	position := uint(1)
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, SubmitterID: 7, Status: model.ChangePlanStatusNeedsAdminAttention, CurrentStagePosition: &position, Stages: []model.ChangePlanStage{{ID: 4, Position: 1, Items: []model.ChangePlanItem{{DBConnectionID: 3}}}}}}
	h := &ChangePlanHandler{plans: store, canViewFull: func(context.Context, uint64) (bool, error) { return false, nil }}
	rec := httptest.NewRecorder()
	h.Retry(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, ""), "9"))
	if rec.Code != http.StatusForbidden || store.retried {
		t.Fatalf("response=%d retried=%v", rec.Code, store.retried)
	}

	h.canViewFull = func(context.Context, uint64) (bool, error) { return true, nil }
	h.getUser = func(context.Context, uint64) (*model.User, error) { return &model.User{ID: 7, IsActive: true}, nil }
	h.getPermissions = func(context.Context, uint64) ([]string, error) { return []string{"tickets.apply"}, nil }
	h.canAccess = func(context.Context, uint64, uint64) (bool, error) { return true, nil }
	rec = httptest.NewRecorder()
	h.Retry(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, ""), "9"))
	if rec.Code != http.StatusOK || !store.retried {
		t.Fatalf("response=%d %s retried=%v", rec.Code, rec.Body.String(), store.retried)
	}
}

func TestChangePlanSubmitIsIdempotentForSameActivePreview(t *testing.T) {
	hash := "abc"
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, Status: model.ChangePlanStatusActive, PreviewHash: &hash}}
	h := &ChangePlanHandler{plans: store}
	rec := httptest.NewRecorder()
	h.Submit(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, `{"preview_hash":"abc"}`), "9"))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanCreationFlagBlocksNewMutationsButKeepsExistingPlanReads(t *testing.T) {
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, Status: model.ChangePlanStatusDraft}}
	h := &ChangePlanHandler{plans: store, creationEnabled: func(context.Context) (bool, error) { return false, nil }}

	for name, call := range map[string]func(*httptest.ResponseRecorder){
		"create": func(rec *httptest.ResponseRecorder) { h.Create(rec, changePlanTestRequest(http.MethodPost, `{}`)) },
		"update": func(rec *httptest.ResponseRecorder) {
			h.Update(rec, withChangePlanID(changePlanTestRequest(http.MethodPatch, `{}`), "9"))
		},
		"submit": func(rec *httptest.ResponseRecorder) {
			h.Submit(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, `{"preview_hash":"abc"}`), "9"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			call(rec)
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "change_plan_creation_disabled") {
				t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
			}
		})
	}

	preview := httptest.NewRecorder()
	h.Preview(preview, changePlanTestRequest(http.MethodPost, `{}`))
	if preview.Code == http.StatusServiceUnavailable || strings.Contains(preview.Body.String(), "change_plan_creation_disabled") {
		t.Fatalf("shadow preview must remain available: response=%d %s", preview.Code, preview.Body.String())
	}

	rec := httptest.NewRecorder()
	h.Get(rec, withChangePlanID(changePlanTestRequest(http.MethodGet, ""), "9"))
	if rec.Code != http.StatusOK {
		t.Fatalf("existing plan read response=%d %s", rec.Code, rec.Body.String())
	}
}

// The toggle lives in platform settings, so flipping it must take effect on the
// next request without restarting the service.
func TestChangePlanCreationFlagIsReadPerRequest(t *testing.T) {
	enabled := false
	h := &ChangePlanHandler{plans: &fakeChangePlanStore{}, creationEnabled: func(context.Context) (bool, error) { return enabled, nil }}

	rec := httptest.NewRecorder()
	h.Create(rec, changePlanTestRequest(http.MethodPost, `{}`))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled response=%d %s", rec.Code, rec.Body.String())
	}

	enabled = true
	rec = httptest.NewRecorder()
	h.Create(rec, changePlanTestRequest(http.MethodPost, `{}`))
	if rec.Code == http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "change_plan_creation_disabled") {
		t.Fatalf("enabled setting still rejected create: response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanCreationFlagAllowsIdempotentSubmitResponseForActivePlan(t *testing.T) {
	hash := "abc"
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9, Status: model.ChangePlanStatusActive, PreviewHash: &hash}}
	h := &ChangePlanHandler{plans: store, creationEnabled: func(context.Context) (bool, error) { return false, nil }}
	rec := httptest.NewRecorder()
	h.Submit(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, `{"preview_hash":"abc"}`), "9"))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanSubmitMaterializesEveryItemInOneRepositoryCall(t *testing.T) {
	store := &fakeChangePlanStore{submit: true}
	h, _ := hybridPreviewTestHandler(store)
	h.tickets = &TicketHandler{}
	rows, size := int64(585), int64(6442450944)
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "pass", ScanRows: 12, Tables: []ticketReviewTableMetadata{{DatabaseName: "app", TableName: "events", RowCount: &rows, DataSizeBytes: &size}}}}
	}
	rawSQL := "INSERT INTO events VALUES ('william')"
	input := repository.ChangePlanCreateInput{Title: "release", SubmitterID: 7, Stages: []repository.ChangePlanStageInput{{Position: 1, Name: "data", Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: 2, DatabaseName: "app", Title: "dml", SQLContent: rawSQL}}}}}
	preview, previewErr := h.buildPreview(context.Background(), 7, input)
	if previewErr != nil {
		t.Fatal(previewErr)
	}
	// Preview, snapshot and child ticket must share the ticket review vocabulary (pass / warn / error);
	// three vocabularies used to need conversions at every hand-off.
	if status := preview.Stages[0].Items[0].Statements[0].Status; status != "pass" {
		t.Fatalf("preview statement status=%q, want pass", status)
	}
	hash := preview.PreviewHash
	store.plan = &model.ChangePlan{ID: 9, Title: input.Title, SubmitterID: 7, Status: model.ChangePlanStatusDraft, PreviewHash: &hash, Stages: []model.ChangePlanStage{{ID: 10, Position: 1, Name: "data", Items: []model.ChangePlanItem{{ID: 11, Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: 2, DatabaseName: "app", Title: "dml", SQLContent: rawSQL}}}}}
	rec := httptest.NewRecorder()
	h.Submit(rec, withChangePlanID(changePlanTestRequest(http.MethodPost, `{"preview_hash":"`+hash+`"}`), "9"))
	if rec.Code != http.StatusOK || len(store.ticketInputs) != 1 || store.ticketInputs[0].ItemID != 11 {
		t.Fatalf("response=%d %s inputs=%#v", rec.Code, rec.Body.String(), store.ticketInputs)
	}
	if tables := store.ticketInputs[0].ReviewResults[0].Tables; len(tables) != 1 || tables[0].RowCount == nil || *tables[0].RowCount != rows || tables[0].DataSizeBytes == nil || *tables[0].DataSizeBytes != size {
		t.Fatalf("child ticket review metadata=%#v", tables)
	}
	review := store.ticketInputs[0].ReviewResults[0]
	if review.SQLStmt != rawSQL {
		t.Fatalf("child ticket review SQL=%q, want original SQL %q", review.SQLStmt, rawSQL)
	}
	if review.Status != "pass" {
		t.Fatalf("child ticket review status=%q, want ticket review contract status pass", review.Status)
	}
}

func previewTestHandler(store changePlanStore) *ChangePlanHandler {
	return &ChangePlanHandler{
		plans:     store,
		canAccess: func(context.Context, uint64, uint64) (bool, error) { return true, nil },
		getConnection: func(context.Context, uint64) (*model.DBConnection, error) {
			return &model.DBConnection{ID: 2, DBType: "mysql"}, nil
		},
	}
}

func hybridPreviewTestHandler(store changePlanStore) (*ChangePlanHandler, *fakeMySQLProspectiveFactory) {
	h := previewTestHandler(store)
	factory := &fakeMySQLProspectiveFactory{workspaces: make(map[string]*fakeMySQLProspectiveWorkspace)}
	h.prospective = factory
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "pass", ScanRows: 12}}
	}
	return h, factory
}

// Change Plan DDL runs the same shadow rules as ordinary DDL tickets; their findings must reach the preview
// statement (and therefore the child ticket's review results), not be computed and then dropped.
func TestChangePlanPreviewIncludesShadowDDLFindings(t *testing.T) {
	h, factory := hybridPreviewTestHandler(&fakeChangePlanStore{})
	factory.findings = ddlStandardFindings{status: "warn", issues: model.ReviewIssues{{Level: "warn", Code: "ddl_table_rebuild.copy", Text: "原生預計執行方式：COPY"}}}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"ALTER TABLE t MODIFY amount BIGINT"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"warn"`) || !strings.Contains(rec.Body.String(), `原生預計執行方式：COPY`) || !strings.Contains(rec.Body.String(), `"full_review_status":"passed"`) {
		t.Fatalf("shadow DDL finding missing from preview: %s", rec.Body.String())
	}

	factory.findings = ddlStandardFindings{status: "error", issues: model.ReviewIssues{{Level: "error", Text: "blocked by DBA"}}}
	rec = httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"ALTER TABLE t MODIFY amount BIGINT"}`))
	if !strings.Contains(rec.Body.String(), `"full_review_status":"failed"`) {
		t.Fatalf("error finding must fail the preview: %s", rec.Body.String())
	}
}

// Without a metadata snapshot the preview table showed blanks while the DDL rule message quoted the row
// estimate read from the target; the preview must show that same estimate.
func TestChangePlanPreviewShowsLiveTableStatsWithoutSnapshot(t *testing.T) {
	h, factory := hybridPreviewTestHandler(&fakeChangePlanStore{})
	h.reviewTables = func(context.Context, uint64, string, sqlparse.ParsedStatement) []ticketReviewTableMetadata {
		return []ticketReviewTableMetadata{{DatabaseName: "app", TableName: "t"}}
	}
	rows, size := int64(20086), int64(2637824)
	factory.table = &reviewTableMetadata{databaseName: "app", tableName: "t", rowCount: &rows, dataSizeBytes: &size}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"ALTER TABLE t MODIFY name VARCHAR(50) NOT NULL"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"row_count":20086`) || !strings.Contains(rec.Body.String(), `"data_size_bytes":2637824`) {
		t.Fatalf("live table stats missing from preview: %s", rec.Body.String())
	}
}

func TestChangePlanHybridPreviewReturnsReviewConfidence(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"CREATE TABLE t(id INT); INSERT INTO t VALUES(1)"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"full_review_status":"passed"`) || !strings.Contains(rec.Body.String(), `"review_mode":"prospective"`) || !strings.Contains(rec.Body.String(), `"scan_rows_confidence":"untrusted"`) || !strings.Contains(rec.Body.String(), `"scan_rows":null`) || !strings.Contains(rec.Body.String(), `"raw_sql":"CREATE TABLE t(id INT);"`) {
		t.Fatalf("hybrid review fields missing: %s", rec.Body.String())
	}
}

func TestChangePlanHybridPreviewReturnsRealSchemaTableMetadata(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	rows, size := int64(585), int64(6442450944)
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "pass", ScanRows: 12, Tables: []ticketReviewTableMetadata{{DatabaseName: "app", TableName: "events", RowCount: &rows, DataSizeBytes: &size}}}}
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"INSERT INTO events VALUES(1)"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"table_name":"events"`) || !strings.Contains(rec.Body.String(), `"row_count":585`) || !strings.Contains(rec.Body.String(), `"data_size_bytes":6442450944`) {
		t.Fatalf("real-schema table metadata missing: %d %s", rec.Code, rec.Body.String())
	}
}

// DDL is validated on a shadow workspace that rewrites the statement AST to the shadow schema, but reviewers
// still need the real table's size (e.g. before dropping a 795 GB table), so the lookup must target the real schema.
func TestChangePlanHybridPreviewReturnsTableMetadataForProspectiveDDL(t *testing.T) {
	h, factory := hybridPreviewTestHandler(&fakeChangePlanStore{})
	factory.shadowSchema = "maestro_shadow_app"
	rows, size := int64(11871140101), int64(854579609600)
	var lookups []string
	h.reviewTables = func(_ context.Context, connectionID uint64, database string, stmt sqlparse.ParsedStatement) []ticketReviewTableMetadata {
		var tables []ticketReviewTableMetadata
		for _, target := range mysqlReviewTableTargets(stmt, database) {
			lookups = append(lookups, fmt.Sprintf("%d:%s.%s", connectionID, target.schema, target.table))
			if target.schema == "app" && target.table == "t_index_price_bak" {
				tables = append(tables, ticketReviewTableMetadata{DatabaseName: target.database, SchemaName: target.schema, TableName: target.table, RowCount: &rows, DataSizeBytes: &size})
			}
		}
		return tables
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"DROP TABLE t_index_price_bak"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"review_mode":"prospective"`) || !strings.Contains(rec.Body.String(), `"row_count":11871140101`) || !strings.Contains(rec.Body.String(), `"data_size_bytes":854579609600`) {
		t.Fatalf("prospective DDL table metadata missing (lookups=%v): %d %s", lookups, rec.Code, rec.Body.String())
	}
	if len(lookups) != 1 || lookups[0] != "2:app.t_index_price_bak" {
		t.Fatalf("table metadata lookups=%v, want the real schema app.t_index_price_bak on connection 2", lookups)
	}
}

func TestChangePlanHybridPreviewBlocksDroppedObjectAtOriginalBlock(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"DROP TABLE t"},{"position":2,"db_connection_id":2,"database_name":"app","sql_content":"UPDATE t SET id=2"}]}`))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"code":"referenced_object_dropped"`) || !strings.Contains(rec.Body.String(), `"block_position":2`) {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanHybridPreviewAttributesProspectiveFailureToOriginalBlock(t *testing.T) {
	h, factory := hybridPreviewTestHandler(&fakeChangePlanStore{})
	factory.errOn = "CREATE TABLE b(id INT)"
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE a(id INT)"},{"position":2,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE b(id INT)"}]}`))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"code":"prospective_review_failed"`) || !strings.Contains(rec.Body.String(), `"block_position":2`) {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanHybridPreviewHashChangesWithReviewConfiguration(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	severity := "warning"
	h.listRules = func(context.Context) ([]model.SQLReviewRule, error) {
		return []model.SQLReviewRule{{RuleName: "future_rule", Severity: severity, Enabled: true}}, nil
	}
	preview := func() string {
		rec := httptest.NewRecorder()
		h.Preview(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody("CREATE TABLE t(id INT)", "")))
		if rec.Code != http.StatusOK {
			t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
		}
		var body struct {
			PreviewHash string `json:"preview_hash"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.PreviewHash
	}
	first := preview()
	severity = "error"
	if second := preview(); first == second {
		t.Fatal("preview hash did not change with review configuration")
	}
}

// A DML that does not depend on the plan's DDL gets the ordinary ticket review; its warnings (for example
// high_row_count, a warning by default) used to be dropped because only errors were copied over.
func TestChangePlanPreviewKeepsRealDMLWarnings(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	warning := "[warn] estimated rows 50000 exceed threshold 10000"
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "pass"}, {Seq: 1, Status: "warn", Message: &warning, ScanRows: 50000}}
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"UPDATE users SET active=1 WHERE id > 0"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"warn"`) || !strings.Contains(rec.Body.String(), "estimated rows 50000 exceed threshold 10000") || !strings.Contains(rec.Body.String(), `"full_review_status":"passed"`) {
		t.Fatalf("real DML warning missing: %d %s", rec.Code, rec.Body.String())
	}
}

// Routing layer (docs/explanation/sql-review-architecture.md): a DML that does not depend on the plan's DDL
// goes through the ordinary ticket review on the real table; a DML that depends on it is checked in the
// prospective shadow only, with scan-row rules deferred to the execution precheck (its rows are untrusted).
func TestChangePlanPreviewRoutesDMLByDependency(t *testing.T) {
	h, _ := hybridPreviewTestHandler(&fakeChangePlanStore{})
	var reviewed []string
	h.reviewSQL = func(_ context.Context, _ uint64, ticketType model.TicketType, sqlContent string, _ *string) []ticketReviewItem {
		if ticketType != model.TicketTypeDML {
			t.Fatalf("real review ticket type = %s, want dml", ticketType)
		}
		reviewed = append(reviewed, sqlContent)
		return []ticketReviewItem{{Seq: 1, Status: "pass", ScanRows: 3}}
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"CREATE TABLE new_items(id INT); INSERT INTO new_items VALUES(1); UPDATE users SET active=1 WHERE id=1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	if len(reviewed) != 1 || !strings.Contains(reviewed[0], "UPDATE users") {
		t.Fatalf("ordinary review ran for %v, want only the independent UPDATE", reviewed)
	}
	var body struct {
		Stages []struct {
			Items []struct {
				Statements []changePlanPreviewStatement `json:"statements"`
			} `json:"items"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byKind := map[string]changePlanPreviewStatement{}
	for _, stage := range body.Stages {
		for _, item := range stage.Items {
			for _, statement := range item.Statements {
				byKind[string(statement.Kind)] = statement
			}
		}
	}
	if insert := byKind["insert"]; insert.ScanRowsConfidence != changePlanScanRowsUntrusted || insert.ReviewMode != changePlanReviewProspective {
		t.Fatalf("dependent INSERT = %+v, want prospective with untrusted rows", insert)
	}
	if update := byKind["update"]; update.ScanRowsConfidence != changePlanScanRowsTrusted || update.ReviewMode != changePlanReviewReal || update.ScanRows == nil || *update.ScanRows != 3 {
		t.Fatalf("independent UPDATE = %+v, want real review with trusted rows", update)
	}
}

// Regression: snapshots were once validated against a different vocabulary than previews produced, so a
// plan whose statements carried any warning (most standard rules are warnings) could not be created.
func TestChangePlanWithWarningCanBeCreated(t *testing.T) {
	store := &fakeChangePlanStore{}
	h, factory := hybridPreviewTestHandler(store)
	factory.findings = ddlStandardFindings{status: "warn", issues: model.ReviewIssues{{Level: "warn", Code: "ddl_table_rebuild.copy", Text: "原生預計執行方式：COPY"}}}
	body := `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"ALTER TABLE t MODIFY amount BIGINT"}`
	previewRecorder := httptest.NewRecorder()
	h.Preview(previewRecorder, changePlanTestRequest(http.MethodPost, body))
	var previewBody struct {
		PreviewHash string                            `json:"preview_hash"`
		Stages      []repository.ChangePlanStageInput `json:"stages"`
	}
	if err := json.Unmarshal(previewRecorder.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	createBody, _ := json.Marshal(map[string]any{"title": "release", "preview_hash": previewBody.PreviewHash, "stages": previewBody.Stages})
	recorder := httptest.NewRecorder()
	h.Create(recorder, changePlanTestRequest(http.MethodPost, string(createBody)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", recorder.Code, recorder.Body.String())
	}
	snapshots := store.input.Stages[0].Items[0].ReviewSnapshots
	if len(snapshots) != 1 || snapshots[0].ReviewStatus != "warn" {
		t.Fatalf("snapshots = %#v, want review_status warn", snapshots)
	}
}

func TestChangePlanHybridReviewFailurePreventsCreate(t *testing.T) {
	store := &fakeChangePlanStore{}
	h, _ := hybridPreviewTestHandler(store)
	message := "full table scan is not allowed"
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "error", Message: &message, ScanRows: 5000}}
	}
	previewRecorder := httptest.NewRecorder()
	h.Preview(previewRecorder, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"UPDATE users SET active=1"}`))
	if previewRecorder.Code != http.StatusOK || !strings.Contains(previewRecorder.Body.String(), `"full_review_status":"failed"`) || !strings.Contains(previewRecorder.Body.String(), `"scan_rows":5000`) {
		t.Fatalf("preview response=%d %s", previewRecorder.Code, previewRecorder.Body.String())
	}
	var previewBody struct {
		PreviewHash string                            `json:"preview_hash"`
		Stages      []repository.ChangePlanStageInput `json:"stages"`
	}
	if err := json.Unmarshal(previewRecorder.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"title": "release", "preview_hash": previewBody.PreviewHash, "stages": previewBody.Stages})
	createRecorder := httptest.NewRecorder()
	h.Create(createRecorder, changePlanTestRequest(http.MethodPost, string(body)))
	if createRecorder.Code != http.StatusUnprocessableEntity || !strings.Contains(createRecorder.Body.String(), "sql_review_failed") || store.created {
		t.Fatalf("create response=%d %s created=%v", createRecorder.Code, createRecorder.Body.String(), store.created)
	}
}

func TestChangePlanCreatePersistsServerGeneratedReviewSnapshot(t *testing.T) {
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9}}
	h, _ := hybridPreviewTestHandler(store)
	previewRecorder := httptest.NewRecorder()
	h.Preview(previewRecorder, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"UPDATE users SET active=1"}`))
	if previewRecorder.Code != http.StatusOK {
		t.Fatalf("preview=%d %s", previewRecorder.Code, previewRecorder.Body.String())
	}
	var previewBody struct {
		PreviewHash string                            `json:"preview_hash"`
		Stages      []repository.ChangePlanStageInput `json:"stages"`
	}
	if err := json.Unmarshal(previewRecorder.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"title": "release", "preview_hash": previewBody.PreviewHash, "stages": previewBody.Stages, "review_snapshots": []any{map[string]any{"review_mode": "forged"}}})
	recorder := httptest.NewRecorder()
	h.Create(recorder, changePlanTestRequest(http.MethodPost, string(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", recorder.Code, recorder.Body.String())
	}
	snapshots := store.input.Stages[0].Items[0].ReviewSnapshots
	if len(snapshots) != 1 || snapshots[0].ReviewMode != "real" || snapshots[0].ScanRowsConfidence != "trusted" || snapshots[0].ReviewedSQLSHA256 == "" {
		t.Fatalf("stored snapshots = %#v", snapshots)
	}
}

func validChangePlanBody(sql, previewHash string) string {
	return `{"title":"release","preview_hash":"` + previewHash + `","stages":[{"position":1,"name":"schema","items":[{"position":1,"ticket_type":"ddl","db_connection_id":2,"database_name":"app","title":"change","sql_content":` + strconv.Quote(sql) + `}]}]}`
}

func TestChangePlanPreviewProducesStableHashFromNormalizedSQL(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	preview := func(sql string) map[string]any {
		rec := httptest.NewRecorder()
		h.Preview(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody(sql, "")))
		if rec.Code != http.StatusOK {
			t.Fatalf("preview response=%d %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	first := preview("CREATE TABLE t (id INT)")
	second := preview(" create table t(id int); ")
	if first["preview_hash"] == "" || first["preview_hash"] != second["preview_hash"] {
		t.Fatalf("normalized hashes differ: %v != %v", first["preview_hash"], second["preview_hash"])
	}
	if first["full_review_status"] != "deferred" {
		t.Fatalf("full_review_status=%v, want deferred", first["full_review_status"])
	}
}

func TestChangePlanPreviewRejectsMixedStatementKinds(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody("CREATE TABLE t(id INT); INSERT INTO t VALUES (1)", "")))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "mixed_or_unknown_statement") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanPreviewAttributesInvalidSQLToItsBlock(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE valid_table(id INT)"},{"position":2,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE invalid_table("}]}`))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code          string `json:"code"`
		BlockPosition uint   `json:"block_position"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "mixed_or_unknown_statement" || body.BlockPosition != 2 {
		t.Fatalf("response=%s, want invalid SQL attributed to block 2", rec.Body.String())
	}
}

func TestChangePlanPreviewRejectsSQLTargetingAnotherDatabase(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody("ALTER TABLE other.t ADD COLUMN name VARCHAR(10)", "")))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "SQL target database differs") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanCreateRejectsStalePreviewBeforePersistence(t *testing.T) {
	store := &fakeChangePlanStore{}
	h := previewTestHandler(store)
	rec := httptest.NewRecorder()
	h.Create(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody("CREATE TABLE t(id INT)", "stale")))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "preview_stale") || store.created {
		t.Fatalf("response=%d %s created=%v", rec.Code, rec.Body.String(), store.created)
	}
}

func TestChangePlanPreviewReportsBlockingStaticRuleWithoutFullReview(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	h.listRules = func(context.Context) ([]model.SQLReviewRule, error) {
		return []model.SQLReviewRule{{RuleName: "ddl_no_comment", Severity: "error", Enabled: true}}, nil
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, validChangePlanBody("CREATE TABLE t(id INT)", "")))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"full_review_status":"failed"`) || !strings.Contains(rec.Body.String(), `"status":"error"`) {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
}

func TestChangePlanPreviewSuggestsOrderedStagesFromRawSQL(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":"CREATE TABLE t(id INT); ALTER TABLE t ADD COLUMN name VARCHAR(10); INSERT INTO t VALUES (1, 'a')"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stages []struct {
			Items []struct {
				TicketType model.TicketType `json:"ticket_type"`
				Title      string           `json:"title"`
			} `json:"items"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Stages) != 2 || body.Stages[0].Items[0].TicketType != model.TicketTypeDDL || body.Stages[1].Items[0].TicketType != model.TicketTypeDML {
		t.Fatalf("suggested stages = %#v, want ordered DDL then DML", body.Stages)
	}
	if body.Stages[0].Items[0].Title != "Stage 1" || body.Stages[1].Items[0].Title != "Stage 2" {
		t.Fatalf("suggested titles = %q, %q, want stage sequence titles", body.Stages[0].Items[0].Title, body.Stages[1].Items[0].Title)
	}
}

func TestChangePlanCreatePreservesSubmittedSQLInsteadOfExecutingNormalizedSQL(t *testing.T) {
	store := &fakeChangePlanStore{plan: &model.ChangePlan{ID: 9}}
	h := previewTestHandler(store)
	previewRecorder := httptest.NewRecorder()
	rawSQL := "insert into test values (5, 'william');\nupdate test set name = 'gweagwegiweoghiw' where id = 1"
	h.Preview(previewRecorder, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":`+strconv.Quote(rawSQL)+`}`))
	if previewRecorder.Code != http.StatusOK {
		t.Fatalf("preview response=%d %s", previewRecorder.Code, previewRecorder.Body.String())
	}
	var previewBody struct {
		PreviewHash string                            `json:"preview_hash"`
		Stages      []repository.ChangePlanStageInput `json:"stages"`
	}
	if err := json.Unmarshal(previewRecorder.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	previewedSQL := previewBody.Stages[0].Items[0].SQLContent
	if strings.Contains(previewedSQL, "_UTF8MB4") || !strings.Contains(previewedSQL, "'william'") || !strings.Contains(previewedSQL, "'gweagwegiweoghiw'") {
		t.Fatalf("preview SQL was rewritten: %q", previewedSQL)
	}
	createBody, err := json.Marshal(map[string]any{"title": "release", "preview_hash": previewBody.PreviewHash, "stages": previewBody.Stages})
	if err != nil {
		t.Fatal(err)
	}
	createRecorder := httptest.NewRecorder()
	h.Create(createRecorder, changePlanTestRequest(http.MethodPost, string(createBody)))
	if createRecorder.Code != http.StatusCreated {
		t.Fatalf("create response=%d %s", createRecorder.Code, createRecorder.Body.String())
	}
	storedSQL := store.input.Stages[0].Items[0].SQLContent
	if storedSQL != previewedSQL || strings.Contains(storedSQL, "_UTF8MB4") {
		t.Fatalf("stored SQL=%q, want original preview SQL=%q", storedSQL, previewedSQL)
	}
}

func TestChangePlanPreviewGroupsOnlyContiguousStatementsWithSameTargetAndType(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	h.getConnection = func(_ context.Context, id uint64) (*model.DBConnection, error) {
		return &model.DBConnection{ID: id, DBType: "mysql"}, nil
	}
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE a(id INT); ALTER TABLE a ADD COLUMN name VARCHAR(10)"},{"position":2,"db_connection_id":2,"database_name":"app","sql_content":"INSERT INTO a VALUES (1, 'a')"},{"position":3,"db_connection_id":3,"database_name":"reporting","sql_content":"INSERT INTO audit VALUES (1)"},{"position":4,"db_connection_id":2,"database_name":"app","sql_content":"INSERT INTO a VALUES (2, 'b')"}]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stages []struct {
			Items []repository.ChangePlanItemInput `json:"items"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Stages) != 4 {
		t.Fatalf("stages=%d, want 4 ordered contiguous groups: %s", len(body.Stages), rec.Body.String())
	}
	if got := body.Stages[0].Items[0].SQLContent; !strings.Contains(got, "CREATE TABLE") || !strings.Contains(got, "ALTER TABLE") {
		t.Fatalf("first stage SQL=%q, want contiguous DDL statements merged", got)
	}
	if body.Stages[1].Items[0].DBConnectionID != 2 || body.Stages[2].Items[0].DBConnectionID != 3 || body.Stages[3].Items[0].DBConnectionID != 2 {
		t.Fatalf("target order changed: %#v", body.Stages)
	}
}

func TestChangePlanPreviewDoesNotDuplicateSubmittedStatementDelimiters(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	rawSQL := "INSERT INTO test VALUES (5, 'william'); UPDATE test SET name = 'updated' WHERE id = 1;"
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","default_db_connection_id":2,"default_database_name":"app","sql_content":`+strconv.Quote(rawSQL)+`}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stages []struct {
			Items []repository.ChangePlanItemInput `json:"items"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Stages) != 1 || len(body.Stages[0].Items) != 1 {
		t.Fatalf("stages=%#v, want one merged DML stage", body.Stages)
	}
	if got := body.Stages[0].Items[0].SQLContent; strings.Contains(got, ";;") || got != "INSERT INTO test VALUES (5, 'william');\nUPDATE test SET name = 'updated' WHERE id = 1;" {
		t.Fatalf("merged SQL=%q, want submitted delimiters preserved exactly once", got)
	}
}

func TestChangePlanPreviewSplitsSameConnectionAcrossDatabases(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"INSERT INTO app.t VALUES (1)"},{"position":2,"db_connection_id":2,"database_name":"archive","sql_content":"INSERT INTO archive.t VALUES (1)"}]}`))
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"position":1`) < 2 {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stages []changePlanPreviewStage `json:"stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Stages) != 2 {
		t.Fatalf("stages=%d, want database boundary to create a new stage", len(body.Stages))
	}
}

func TestChangePlanPreviewRejectsNonContiguousSQLBlocks(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":2,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE t(id INT)"}]}`))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invalid_stage_order") {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "block_position") {
		t.Fatalf("response=%s, plan-level ordering error must not be attributed to one block", rec.Body.String())
	}
}

// The preview used to answer "SQL contains an invalid or unknown statement" for any parse failure; it must
// say where (line and column in that block's editor) and why, so the author can fix it.
func TestChangePlanPreviewParseErrorShowsEditorLocation(t *testing.T) {
	h := previewTestHandler(&fakeChangePlanStore{})
	rec := httptest.NewRecorder()
	h.Preview(rec, changePlanTestRequest(http.MethodPost, `{"title":"release","sql_blocks":[{"position":1,"db_connection_id":2,"database_name":"app","sql_content":"CREATE TABLE t(id INT);\n\nINSERT INTO t VALUES\n  (1, NOW ());"}]}`))
	var body struct {
		Code          string `json:"code"`
		Error         string `json:"error"`
		Message       string `json:"message"`
		BlockPosition uint   `json:"block_position"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	text := body.Error + body.Message
	if rec.Code != http.StatusUnprocessableEntity || body.Code != "mixed_or_unknown_statement" || body.BlockPosition != 1 {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"Line 4, column 11 (statement 2)", `Remove the space between NOW and "("`} {
		if !strings.Contains(text, want) {
			t.Fatalf("message %q does not contain %q", text, want)
		}
	}
}

// A running plan is re-checked on every coordinator pass (every 2 seconds, for as long as it waits). That
// re-check must not open the target database: replaying the MySQL statements there loaded the target for
// nothing and failed once a statement had been applied (duplicate column), parking the plan in
// needs_admin_attention. Static review and the preview hash must still cover every item.
func TestChangePlanRunningPreviewNeverOpensTheTarget(t *testing.T) {
	h, factory := hybridPreviewTestHandler(&fakeChangePlanStore{})
	targetReviews := 0
	h.reviewSQL = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		targetReviews++
		return []ticketReviewItem{{Seq: 1, Status: "pass"}}
	}
	item := func(ticketType model.TicketType, sql string) []repository.ChangePlanItemInput {
		return []repository.ChangePlanItemInput{{Position: 1, TicketType: ticketType, DBConnectionID: 2, DatabaseName: "app", Title: "change", SQLContent: sql}}
	}
	input := repository.ChangePlanCreateInput{Title: "release", SubmitterID: 7, Stages: []repository.ChangePlanStageInput{
		{Position: 1, Name: "applied", Items: item(model.TicketTypeDDL, "ALTER TABLE a ADD COLUMN done INT")},
		{Position: 2, Name: "data", Items: item(model.TicketTypeDML, "UPDATE b SET v = 1 WHERE id = 1")},
	}}
	want, previewErr := h.buildPreview(context.Background(), 7, input)
	if previewErr != nil {
		t.Fatal(previewErr)
	}
	if len(factory.created) == 0 || targetReviews == 0 {
		t.Fatalf("the submit-time preview should review on the target: workspaces=%v reviews=%d", factory.created, targetReviews)
	}

	factory.created, factory.errOn, targetReviews = nil, "ALTER TABLE a ADD COLUMN done INT", 0
	preview, previewErr := h.buildRunningPlanPreview(context.Background(), 7, input)
	if previewErr != nil {
		t.Fatalf("running plan re-check failed: %s %s", previewErr.code, previewErr.message)
	}
	if len(factory.created) != 0 || targetReviews != 0 {
		t.Fatalf("running plan re-check opened the target: workspaces=%v reviews=%d", factory.created, targetReviews)
	}
	if preview.PreviewHash != want.PreviewHash {
		t.Fatalf("re-check hash %s differs from the submitted preview %s", preview.PreviewHash, want.PreviewHash)
	}

	input.Stages[1].Items[0].SQLContent = "UPDATE b SET v = 2 WHERE id = 1"
	changed, previewErr := h.buildRunningPlanPreview(context.Background(), 7, input)
	if previewErr != nil || changed.PreviewHash == want.PreviewHash {
		t.Fatalf("edited SQL must change the re-check hash: err=%v", previewErr)
	}
}
