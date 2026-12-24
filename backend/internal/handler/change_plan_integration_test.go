//go:build integration

package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	dbcore "github.com/dbre-maestro/maestro/internal/db"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/dbre-maestro/maestro/internal/sqlreview"
	_ "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
)

func TestChangePlanIntegration(t *testing.T) {
	if os.Getenv("CHANGE_PLAN_INTEGRATION") != "1" {
		t.Skip("run through make test-change-plan-integration")
	}
	dsn := os.Getenv("CHANGE_PLAN_IT_DSN")
	migrations, err := filepath.Abs("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbcore.RunMigrations(dsn, migrations); err != nil {
		t.Fatalf("migrate fixture: %v", err)
	}
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	targetDB, err := sqlx.Connect("mysql", os.Getenv("CHANGE_PLAN_IT_TARGET_DSN"))
	if err != nil {
		t.Fatalf("connect target fixture: %v", err)
	}
	defer targetDB.Close()
	ctx := context.Background()
	if _, err := targetDB.ExecContext(ctx, `CREATE USER IF NOT EXISTS 'maestro_shadow'@'%' IDENTIFIED BY 'change_plan_shadow'; GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, DROP, REFERENCES, ALTER ON `+"`shadow\\_%`"+`.* TO 'maestro_shadow'@'%'; GRANT PROCESS ON *.* TO 'maestro_shadow'@'%'`); err != nil {
		t.Fatalf("configure restricted shadow user: %v", err)
	}
	shadowDB, err := sqlx.Connect("mysql", os.Getenv("CHANGE_PLAN_IT_SHADOW_DSN"))
	if err != nil {
		t.Fatalf("connect restricted shadow fixture: %v", err)
	}
	defer shadowDB.Close()
	verifyHybridReviewAgainstTargetMySQL(t, ctx, targetDB, shadowDB)
	verifyChangePlanDDLSharesShadowRules(t, ctx, targetDB, shadowDB)
	verifyTicketAndChangePlanReviewParity(t, ctx, targetDB, shadowDB)
	verifyCrossDatabaseTicketShadowValidation(t, ctx, targetDB, shadowDB)
	verifyReviewDatabaseMatrixAgainstMySQL(t, ctx, targetDB, shadowDB)
	verifyShadowReviewUnderPoolLimit(t, ctx, targetDB)

	ids := seedChangePlanActors(t, db)
	key := []byte("01234567890123456789012345678901")
	dbConns := repository.NewDBConnectionRepo(db, key)
	database := "app"
	connection, err := dbConns.Create(ctx, &model.DBConnection{Name: "c7-postgres", DBType: "postgres", Host: "unused", Port: 5432, DatabaseName: &database, Username: "unused", SSLMode: "disable", CreatedBy: ids.submitter}, "unused", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO user_db_connections(user_id,db_connection_id,granted_by) VALUES (?,?,?)`, ids.submitter, connection.ID, ids.submitter); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO user_db_connections(user_id,db_connection_id,granted_by) VALUES (?,?,?)`, ids.executor, connection.ID, ids.submitter); err != nil {
		t.Fatal(err)
	}

	tickets := repository.NewTicketRepo(db)
	users := repository.NewUserRepo(db, key)
	audit := repository.NewAuditRepo(db)
	notifications := repository.NewNotificationRepo(db)
	creator := NewTicketHandler(tickets, nil, nil, audit, repository.NewSettingsRepo(db, nil), dbConns, users, repository.NewAuthGroupRepo(db), nil, nil, nil, repository.NewSQLReviewRuleRepo(db), nil, nil, notifications, nil, "")

	direct, err := creator.createDDLOrDMLTicket(ctx, createDDLOrDMLTicketCommand{Title: "direct ddl", SQLContent: "CREATE TABLE public.direct_c7 (id bigint PRIMARY KEY)", TicketType: model.TicketTypeDDL, DBConnectionID: &connection.ID, DatabaseName: database, SubmitterID: ids.submitter, ActorName: "submitter", IPAddress: "integration"})
	if err != nil {
		t.Fatalf("direct create: %v", err)
	}

	plans := repository.NewChangePlanRepo(db)
	input := repository.ChangePlanCreateInput{Title: "C7 release", PreviewHash: "c7-hash", SubmitterID: ids.submitter, Stages: []repository.ChangePlanStageInput{
		{Position: 1, Name: "schema", Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDDL, DBConnectionID: connection.ID, DatabaseName: database, Title: "plan ddl", SQLContent: "CREATE TABLE public.plan_c7 (id bigint PRIMARY KEY)", ReviewSnapshots: []model.ChangePlanReviewSnapshot{{StatementSeq: 1, ReviewedSQLSHA256: strings.Repeat("a", 64), ReviewMode: "prospective", ReviewStatus: "pass", ScanRowsConfidence: "not_applicable"}}}}},
		{Position: 2, Name: "data", Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: connection.ID, DatabaseName: database, Title: "plan dml", SQLContent: "INSERT INTO public.plan_c7 (id) VALUES (1)", ReviewSnapshots: []model.ChangePlanReviewSnapshot{{StatementSeq: 1, SourceBlockPosition: uintPtr(2), SourceStatementSeq: intPtr(4), SourceStartLine: intPtr(12), ReviewedSQLSHA256: strings.Repeat("b", 64), ReviewMode: "prospective", ReviewStatus: "pass", ScanRowsConfidence: "untrusted", RequiresExecutionPrecheck: true}}}}},
	}}
	plan, err := plans.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Stages[0].Items[0].ReviewSnapshotState != model.ChangePlanReviewSnapshotPersisted || len(plan.Stages[0].Items[0].ReviewSnapshots) != 1 || !plan.Stages[1].Items[0].ReviewSnapshots[0].RequiresExecutionPrecheck {
		t.Fatalf("review snapshot round trip failed: %#v", plan.Stages)
	}
	dmlSnapshot := plan.Stages[1].Items[0].ReviewSnapshots[0]
	if dmlSnapshot.SourceBlockPosition == nil || *dmlSnapshot.SourceBlockPosition != 2 || dmlSnapshot.SourceStatementSeq == nil || *dmlSnapshot.SourceStatementSeq != 4 || dmlSnapshot.SourceStartLine == nil || *dmlSnapshot.SourceStartLine != 12 {
		t.Fatalf("review snapshot source locator round trip failed: %#v", dmlSnapshot)
	}
	var snapshotDefault string
	if err := db.Get(&snapshotDefault, `SELECT column_default FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='change_plan_items' AND column_name='review_snapshot_state'`); err != nil || snapshotDefault != "legacy_deferred" {
		t.Fatalf("legacy review snapshot backfill default=%q err=%v", snapshotDefault, err)
	}
	ticketInputs := changePlanIntegrationTicketInputs(t, ctx, creator, plan)
	ok, created, err := plans.SubmitWithTickets(ctx, plan.ID, ids.submitter, "c7-hash", ticketInputs)
	if err != nil || !ok || len(created) != 2 {
		t.Fatalf("submit=%v,%v", ok, err)
	}
	(&ChangePlanHandler{tickets: creator}).afterChangePlanTicketsCommitted(ctx, created, ids.submitter, "submitter", "integration")
	before := plan.Stages[0].Items[0].ReviewSnapshots[0]
	if changed, err := plans.UpdateDraft(ctx, plan.ID, ids.submitter, input); err != nil || changed {
		t.Fatalf("submitted plan update=%v,%v; want false,nil", changed, err)
	}
	after := mustOwnedPlan(t, plans, plan.ID, ids.submitter).Stages[0].Items[0].ReviewSnapshots[0]
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("submitted review snapshot changed: before=%#v after=%#v", before, after)
	}
	verifyConcurrentChangePlanSubmit(t, ctx, plans, input, ids.submitter, creator)
	verifyChangePlanSubmitRollsBackAllTickets(t, ctx, db, plans, input, ids.submitter, creator)

	coordinator := &ChangePlanCoordinator{
		recover: plans.RecoverMaterializing, listActive: plans.ListActive, claim: plans.ClaimItem,
		needsAttention: plans.MarkNeedsAdminAttention, terminalize: plans.Terminalize,
		completeStage: plans.CompleteStage, getTicket: tickets.GetBySourceChangePlanItemID,
		getUser: users.GetByID, getPermissions: users.GetEffectivePermissionKeys, createTicket: creator.createDDLOrDMLTicket,
		buildPreview: func(context.Context, uint64, repository.ChangePlanCreateInput, map[changePlanItemKey]bool) (*changePlanPreviewResult, *changePlanPreviewError) {
			return &changePlanPreviewResult{PreviewHash: "c7-hash"}, nil
		},
		logAudit: audit.Log,
	}
	coordinator.runOnce(ctx)
	current := mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	ddlTicket := mustItemTicket(t, tickets, current.Stages[0].Items[0].ID)
	dmlTicket := mustItemTicketOrNil(t, tickets, current.Stages[1].Items[0].ID)
	if dmlTicket == nil {
		t.Fatal("H5 must materialize dependent DML at submit")
	}
	if err := creator.enforceChangePlanExecutionGate(ctx, dmlTicket, ids.executor); err == nil || !strings.Contains(err.Error(), "not eligible") {
		t.Fatalf("downstream execution gate error=%v", err)
	}
	if started, err := tickets.StartExecution(ctx, dmlTicket.ID, ids.executor, model.TicketExecutionRunModeBatch, nil); err != nil || started {
		t.Fatalf("repository dependency OCC started=%v err=%v", started, err)
	}
	assertWorkflowAndRecipientsEqual(t, db, direct.Ticket.ID, ddlTicket.ID)

	setTicketCompleted(t, db, ddlTicket.ID)
	coordinator.runOnce(ctx)
	coordinator.runOnce(ctx)
	current = mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	dmlTicket = mustItemTicket(t, tickets, current.Stages[1].Items[0].ID)
	precheckWarning := "[warn] estimated rows 50000 exceed threshold 10000"
	creator.executionPrecheckReview = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "warn", Message: &precheckWarning, ScanRows: 50000}}
	}
	if err := creator.enforceChangePlanExecutionGate(ctx, dmlTicket, ids.executor); err != nil {
		t.Fatalf("eligible precheck: %v", err)
	}
	// Warnings do not block execution, but the deferred real-table findings must become the ticket's review.
	precheckReview, err := tickets.ListReviewResults(ctx, dmlTicket.ID)
	if err != nil || len(precheckReview) != 1 || precheckReview[0].Status != "warn" || precheckReview[0].Message == nil || *precheckReview[0].Message != precheckWarning || precheckReview[0].ScanRows != 50000 {
		t.Fatalf("precheck review results = %+v err=%v", precheckReview, err)
	}
	var precheckStatus string
	if err := db.Get(&precheckStatus, `SELECT execution_precheck_status FROM change_plan_items WHERE id=?`, current.Stages[1].Items[0].ID); err != nil || precheckStatus != "passed" {
		t.Fatalf("precheck status=%q err=%v", precheckStatus, err)
	}
	if _, err := db.Exec(`DELETE FROM auth_group_memberships WHERE user_id=? AND auth_group='dba'`, ids.executor); err != nil {
		t.Fatal(err)
	}
	if err := creator.enforceChangePlanExecutionGate(ctx, dmlTicket, ids.executor); err == nil || !strings.Contains(err.Error(), "permission was revoked") {
		t.Fatalf("revoked permission gate=%v", err)
	}
	if _, err := db.Exec(`INSERT INTO auth_group_memberships(user_id,auth_group,granted_by) VALUES (?,'dba',?)`, ids.executor, ids.submitter); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM user_db_connections WHERE user_id=? AND db_connection_id=?`, ids.executor, connection.ID); err != nil {
		t.Fatal(err)
	}
	if err := creator.enforceChangePlanExecutionGate(ctx, dmlTicket, ids.executor); err == nil || !strings.Contains(err.Error(), "scope was revoked") {
		t.Fatalf("revoked scope gate=%v", err)
	}
	if _, err := db.Exec(`INSERT INTO user_db_connections(user_id,db_connection_id,granted_by) VALUES (?,?,?)`, ids.executor, connection.ID, ids.submitter); err != nil {
		t.Fatal(err)
	}
	setTicketCompleted(t, db, dmlTicket.ID)
	coordinator.runOnce(ctx)
	if got := mustOwnedPlan(t, plans, plan.ID, ids.submitter).Status; got != model.ChangePlanStatusCompleted {
		t.Fatalf("plan status=%s, want completed", got)
	}

	verifyChangePlanLifecycle(t, ctx, db, plans, input, ids, creator, coordinator)
	verifyExecutionPrecheckFailureBlocksWithoutExecution(t, ctx, db, plans, input, ids, creator, coordinator)
	verifyLifecycleConstraintMigration(t, db, migrations)
	verifyExecutionPrecheckMigrationRoundTrip(t, db, migrations)
	verifyReviewSnapshotMigrationRoundTrip(t, db, migrations)
}

func verifyLifecycleConstraintMigration(t *testing.T, db *sqlx.DB, migrations string) {
	t.Helper()
	var legacy int
	if err := db.Get(&legacy, `SELECT (SELECT COUNT(*) FROM change_plans WHERE status IN ('blocked','cancelled')) + (SELECT COUNT(*) FROM change_plan_stages WHERE status IN ('blocked','cancelled'))`); err != nil || legacy != 0 {
		t.Fatalf("legacy lifecycle rows=%d err=%v", legacy, err)
	}
	down, err := os.ReadFile(filepath.Join(migrations, "099_change_plan_lifecycle_constraints.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile(filepath.Join(migrations, "099_change_plan_lifecycle_constraints.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("lifecycle constraints down: %v", err)
	}
	var planID uint64
	if err := db.Get(&planID, `SELECT id FROM change_plans ORDER BY id LIMIT 1`); err != nil {
		t.Fatalf("load lifecycle fixture plan: %v", err)
	}
	if _, err := db.Exec(`UPDATE change_plans SET status='blocked',stable_error_code='sql_review_failed' WHERE id=?`, planID); err != nil {
		t.Fatalf("prepare legacy plan: %v", err)
	}
	if _, err := db.Exec(`UPDATE change_plan_stages SET status='blocked' WHERE change_plan_id=?`, planID); err != nil {
		t.Fatalf("prepare legacy stages: %v", err)
	}
	if _, err := db.Exec(string(up)); err != nil {
		t.Fatalf("lifecycle constraints up: %v", err)
	}
	var planStatus string
	if err := db.Get(&planStatus, `SELECT status FROM change_plans WHERE id=?`, planID); err != nil || planStatus != "failed" {
		t.Fatalf("migrated plan status=%q err=%v", planStatus, err)
	}
	var mismatchedStages int
	if err := db.Get(&mismatchedStages, `SELECT COUNT(*) FROM change_plan_stages WHERE change_plan_id=? AND status<>'failed'`, planID); err != nil || mismatchedStages != 0 {
		t.Fatalf("migrated non-failed stages=%d err=%v", mismatchedStages, err)
	}
	var clause string
	if err := db.Get(&clause, `SELECT CHECK_CLAUSE FROM information_schema.check_constraints WHERE constraint_schema=DATABASE() AND constraint_name='chk_change_plans_status'`); err != nil || strings.Contains(clause, "blocked") || strings.Contains(clause, "cancelled") {
		t.Fatalf("final lifecycle constraint=%q err=%v", clause, err)
	}
}

func verifyExecutionPrecheckMigrationRoundTrip(t *testing.T, db *sqlx.DB, migrations string) {
	t.Helper()
	down, err := os.ReadFile(filepath.Join(migrations, "096_change_plan_execution_precheck.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile(filepath.Join(migrations, "096_change_plan_execution_precheck.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("execution precheck migration down: %v", err)
	}
	var count int
	if err := db.Get(&count, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='change_plan_items' AND column_name='execution_precheck_status'`); err != nil || count != 0 {
		t.Fatalf("precheck column remained: count=%d err=%v", count, err)
	}
	if _, err := db.Exec(string(up)); err != nil {
		t.Fatalf("execution precheck migration up: %v", err)
	}
	if err := db.Get(&count, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='change_plan_items' AND column_name='execution_precheck_status'`); err != nil || count != 1 {
		t.Fatalf("precheck column missing: count=%d err=%v", count, err)
	}
}

func verifyExecutionPrecheckFailureBlocksWithoutExecution(t *testing.T, ctx context.Context, db *sqlx.DB, plans *repository.ChangePlanRepo, input repository.ChangePlanCreateInput, ids changePlanActorIDs, creator *TicketHandler, coordinator *ChangePlanCoordinator) {
	t.Helper()
	input.Title = "precheck failure"
	plan, err := plans.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	ok, _, err := plans.SubmitWithTickets(ctx, plan.ID, ids.submitter, input.PreviewHash, changePlanIntegrationTicketInputs(t, ctx, creator, plan))
	if err != nil || !ok {
		t.Fatalf("submit precheck plan=%v,%v", ok, err)
	}
	current := mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	setTicketCompleted(t, db, mustItemTicket(t, repository.NewTicketRepo(db), current.Stages[0].Items[0].ID).ID)
	coordinator.runOnce(ctx)
	current = mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	dmlTicket := mustItemTicket(t, repository.NewTicketRepo(db), current.Stages[1].Items[0].ID)
	message := "scan rows exceeds policy"
	creator.executionPrecheckReview = func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem {
		return []ticketReviewItem{{Seq: 1, Status: "error", Message: &message}}
	}
	err = creator.enforceChangePlanExecutionGate(ctx, dmlTicket, ids.executor)
	if err == nil || !strings.Contains(err.Error(), "block 2, line 12 (statement 4): scan rows exceeds policy") {
		t.Fatalf("precheck failure=%v", err)
	}
	blocked := mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	if blocked.Status != model.ChangePlanStatusFailed || blocked.StableErrorCode == nil || *blocked.StableErrorCode != "execution_precheck_failed" {
		t.Fatalf("blocked plan=%#v", blocked)
	}
	var executions int
	if err := db.Get(&executions, `SELECT COUNT(*) FROM ticket_executions WHERE ticket_id=?`, dmlTicket.ID); err != nil || executions != 0 {
		t.Fatalf("precheck created executions=%d err=%v", executions, err)
	}
}

func verifyChangePlanSubmitRollsBackAllTickets(t *testing.T, ctx context.Context, db *sqlx.DB, plans *repository.ChangePlanRepo, input repository.ChangePlanCreateInput, ownerID uint64, creator *TicketHandler) {
	t.Helper()
	input.Title = "rollback submit"
	plan, err := plans.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	inputs := changePlanIntegrationTicketInputs(t, ctx, creator, plan)
	inputs[1].ItemID = inputs[0].ItemID
	if changed, _, err := plans.SubmitWithTickets(ctx, plan.ID, ownerID, input.PreviewHash, inputs); err == nil || changed {
		t.Fatalf("rollback submit=%v,%v; want false,error", changed, err)
	}
	var count int
	if err := db.Get(&count, `SELECT COUNT(*) FROM tickets WHERE source_change_plan_item_id IN (?,?)`, plan.Stages[0].Items[0].ID, plan.Stages[1].Items[0].ID); err != nil || count != 0 {
		t.Fatalf("partial child tickets remained: count=%d err=%v", count, err)
	}
	if got := mustOwnedPlan(t, plans, plan.ID, ownerID).Status; got != model.ChangePlanStatusDraft {
		t.Fatalf("plan status=%s after rollback", got)
	}
}

func verifyConcurrentChangePlanSubmit(t *testing.T, ctx context.Context, plans *repository.ChangePlanRepo, input repository.ChangePlanCreateInput, ownerID uint64, creator *TicketHandler) {
	t.Helper()
	input.Title = "concurrent submit"
	plan, err := plans.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan bool, 2)
	errs := make(chan error, 2)
	ticketInputs := changePlanIntegrationTicketInputs(t, ctx, creator, plan)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			changed, _, submitErr := plans.SubmitWithTickets(ctx, plan.ID, ownerID, input.PreviewHash, ticketInputs)
			results <- changed
			errs <- submitErr
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for submitErr := range errs {
		if submitErr != nil {
			t.Fatalf("concurrent submit: %v", submitErr)
		}
	}
	successes := 0
	for changed := range results {
		if changed {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent submit successes=%d, want 1", successes)
	}
}

func changePlanIntegrationTicketInputs(t *testing.T, ctx context.Context, creator *TicketHandler, plan *model.ChangePlan) []repository.ChangePlanTicketInput {
	t.Helper()
	inputs := []repository.ChangePlanTicketInput{}
	for _, stage := range plan.Stages {
		for _, item := range stage.Items {
			connectionID, database := item.DBConnectionID, item.DatabaseName
			ticket := model.Ticket{Title: item.Title, Description: item.Description, SQLContent: item.SQLContent, TicketType: item.TicketType, DBConnectionID: &connectionID, DatabaseName: &database, SubmitterID: plan.SubmitterID}
			resolution, err := resolveTicketWorkflow(ctx, creator.settings, creator.users, &ticket)
			if err != nil {
				t.Fatal(err)
			}
			status := model.TicketStatusPendingReview
			if resolution == nil || resolution.ErrorCode != "" {
				status = model.TicketStatusNeedsAdminAttention
			} else if !resolution.ApprovalEnabled {
				status = model.TicketStatusPendingExecution
			}
			inputs = append(inputs, repository.ChangePlanTicketInput{ItemID: item.ID, Ticket: ticket, Workflow: resolution, InitialStatus: status})
		}
	}
	return inputs
}

func verifyReviewSnapshotMigrationRoundTrip(t *testing.T, db *sqlx.DB, migrations string) {
	t.Helper()
	down, err := os.ReadFile(filepath.Join(migrations, "095_change_plan_review_snapshots.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile(filepath.Join(migrations, "095_change_plan_review_snapshots.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(down)); err != nil {
		t.Fatalf("review snapshot migration down: %v", err)
	}
	var count int
	if err := db.Get(&count, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='change_plan_review_snapshots'`); err != nil || count != 0 {
		t.Fatalf("snapshot table remained after down: count=%d err=%v", count, err)
	}
	if _, err := db.Exec(string(up)); err != nil {
		t.Fatalf("review snapshot migration up: %v", err)
	}
	if err := db.Get(&count, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='change_plan_review_snapshots'`); err != nil || count != 1 {
		t.Fatalf("snapshot table missing after up: count=%d err=%v", count, err)
	}
}

type integrationProspectiveFactory struct {
	sourceDB    *sqlx.DB
	shadowDB    *sqlx.DB
	shadowNames []string
}

func (f *integrationProspectiveFactory) Create(ctx context.Context, _ uint64, database string, statements []changePlanReviewStatement) (mysqlProspectiveWorkspace, error) {
	cloneTables, err := mysqlProspectiveCloneTables(statements, database)
	if err != nil {
		return nil, err
	}
	shadowSession, cleanup, err := cloneMySQLDatabaseTablesToShadow(ctx, f.sourceDB.DB, f.shadowDB, database, cloneTables, nil, true, &mysqlShadowValidationTimings{})
	if err != nil {
		return nil, err
	}
	f.shadowNames = append(f.shadowNames, shadowSession.database)
	return &ticketMySQLProspectiveWorkspace{readonlyDB: f.sourceDB.DB, shadowSession: shadowSession, cleanup: cleanup}, nil
}

// Change Plan DDL must get the same shadow rules as an ordinary DDL ticket (algorithm detection and index
// rules): both run executeMySQLShadowTableDDL, only the accumulated shadow state differs.
func verifyChangePlanDDLSharesShadowRules(t *testing.T, ctx context.Context, db, shadowDB *sqlx.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS std_app; CREATE DATABASE std_app"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE std_app.orders (id BIGINT UNSIGNED PRIMARY KEY, amount INT NOT NULL DEFAULT 0, a INT, b INT, KEY idx_ab (a, b))`); err != nil {
		t.Fatal(err)
	}
	statements := mysqlChangePlanStatements(t, 99, "std_app", "ALTER TABLE orders MODIFY amount BIGINT NOT NULL DEFAULT 0; ALTER TABLE orders ADD COLUMN note INT NOT NULL DEFAULT 0; ALTER TABLE orders ADD INDEX idx_a (a)")
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	rules := reviewRuleConfig{
		enabled:   map[string]bool{"ddl_table_rebuild": true, "prohibit_redundant_index": true},
		severity:  map[string]string{"ddl_table_rebuild": "warning", "prohibit_redundant_index": "warning"},
		threshold: map[string]int64{"ddl_table_rebuild": 5_000_000},
	}
	results, err := runMySQLProspectiveReview(ctx, statements, plans, &integrationProspectiveFactory{sourceDB: db, shadowDB: shadowDB}, rules)
	if err != nil {
		t.Fatalf("prospective review: %v", err)
	}
	copyFindings := reviewIssuesText(results[0].Findings.issues)
	if results[0].Findings.status != "warn" || !strings.Contains(copyFindings, "COPY") {
		t.Fatalf("INT->BIGINT findings = %+v, want COPY warning", results[0].Findings)
	}
	if instant := reviewIssuesText(results[1].Findings.issues); results[1].Findings.status != "" || !strings.Contains(instant, "INSTANT") {
		t.Fatalf("ADD COLUMN findings = %+v, want INSTANT note", results[1].Findings)
	}
	if index := reviewIssuesText(results[2].Findings.issues); results[2].Findings.status != "warn" || !strings.Contains(index, "idx_a (a) 與 idx_ab (a, b) 重複或冗餘") {
		t.Fatalf("ADD INDEX findings = %+v, want redundant index warning", results[2].Findings)
	}
}

// Parity guard (docs/explanation/sql-review-architecture.md): the same DDL reviewed as an ordinary ticket and
// as a single-block Change Plan must produce identical rule findings for every statement. A shadow rule
// wired into only one of the two flows fails here.
func verifyTicketAndChangePlanReviewParity(t *testing.T, ctx context.Context, db, shadowDB *sqlx.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS parity_app; CREATE DATABASE parity_app"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE parity_app.orders (id BIGINT UNSIGNED PRIMARY KEY, amount INT NOT NULL DEFAULT 0, name VARCHAR(50) NULL, a INT, b INT, c INT, d INT, e INT, f INT, body TEXT, KEY idx_ab (a, b))`); err != nil {
		t.Fatal(err)
	}
	sqlText := strings.Join([]string{
		"ALTER TABLE orders MODIFY amount BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE orders ADD COLUMN note INT NOT NULL DEFAULT 0",
		"ALTER TABLE orders MODIFY name VARCHAR(50) NOT NULL DEFAULT ''",
		"ALTER TABLE orders ADD INDEX idx_a (a)",
		"ALTER TABLE orders ADD INDEX idx_wide (a, b, c, d, e, f)",
		"ALTER TABLE orders ADD INDEX idx_body (body(30))",
		"CREATE TABLE fresh_items (id BIGINT UNSIGNED PRIMARY KEY, k INT, KEY idx_k (k), KEY idx_k2 (k))",
	}, ";\n")
	rules := reviewRuleConfig{enabled: map[string]bool{}, severity: map[string]string{}, threshold: map[string]int64{"ddl_table_rebuild": 5_000_000}}
	for _, name := range append([]string{"ddl_table_rebuild"}, mysqlShadowIndexRuleNames...) {
		rules.enabled[name], rules.severity[name] = true, "warning"
	}
	type outcome struct {
		status string
		issues model.ReviewIssues
	}

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sqlText)
	if err != nil {
		t.Fatal(err)
	}
	cloneTables, existenceErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(ctx, db.DB, parsed.Statements, "parity_app")
	if err != nil {
		t.Fatal(err)
	}
	state := &mysqlTableShadowState{}
	ticketOutcomes := make([]outcome, 0, len(parsed.Statements))
	for _, stmt := range parsed.Statements {
		target, _, prepErr, execErr := (&TicketHandler{}).prepareMySQLShadowValidation(ctx, db.DB, shadowDB, stmt, "parity_app", cloneTables, schemaInfo, nil, existenceErrors[stmt.Seq], state, nil, nil, rules)
		if prepErr != nil || execErr != nil {
			t.Fatalf("ticket statement %d: prep=%v exec=%v", stmt.Seq, prepErr, execErr)
		}
		ticketOutcomes = append(ticketOutcomes, outcome{target.findings.status, target.findings.issues})
	}
	if state.cleanup != nil {
		state.cleanup()
	}

	statements := mysqlChangePlanStatements(t, 99, "parity_app", sqlText)
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	results, err := runMySQLProspectiveReview(ctx, statements, plans, &integrationProspectiveFactory{sourceDB: db, shadowDB: shadowDB}, rules)
	if err != nil {
		t.Fatalf("change plan review: %v", err)
	}
	if len(results) != len(ticketOutcomes) {
		t.Fatalf("change plan results = %d, ticket outcomes = %d", len(results), len(ticketOutcomes))
	}
	for index, result := range results {
		got := outcome{result.Findings.status, result.Findings.issues}
		if !reflect.DeepEqual(got, ticketOutcomes[index]) {
			t.Fatalf("statement %d diverges:\n ticket      = %+v\n change plan = %+v", index+1, ticketOutcomes[index], got)
		}
	}
	// Guard against both sides silently producing nothing.
	if ticketOutcomes[0].status != "warn" || ticketOutcomes[3].status != "warn" || len(ticketOutcomes[6].issues) == 0 {
		t.Fatalf("parity fixture produced no findings: %+v", ticketOutcomes)
	}
}

func verifyHybridReviewAgainstTargetMySQL(t *testing.T, ctx context.Context, db, shadowDB *sqlx.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS app; DROP DATABASE IF EXISTS reporting; CREATE DATABASE app; CREATE DATABASE reporting"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE app.users (id BIGINT PRIMARY KEY, active TINYINT NOT NULL DEFAULT 0);
		CREATE TABLE app.profiles (id BIGINT PRIMARY KEY, user_id BIGINT NOT NULL);
		CREATE TABLE app.source_items (id BIGINT PRIMARY KEY);
		CREATE TABLE app.target_items (id BIGINT PRIMARY KEY)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := shadowDB.ExecContext(ctx, "UPDATE app.users SET active=1 WHERE id=1"); err == nil {
		t.Fatal("restricted shadow user unexpectedly updated the source schema")
	}

	realOnly := mysqlChangePlanStatements(t, 99, "app", "UPDATE users SET active=1 WHERE id=1")
	realPlans, err := analyzeMySQLChangePlanReview(realOnly)
	if err != nil || len(realPlans) != 1 || realPlans[0].Mode != changePlanReviewReal || realPlans[0].ScanRowsConfidence != changePlanScanRowsTrusted {
		t.Fatalf("DML-only review classification=%+v err=%v", realPlans, err)
	}

	blocked := mysqlChangePlanStatements(t, 99, "app", "DROP TABLE users; UPDATE users SET active=1; RENAME TABLE profiles TO user_profiles; DELETE FROM profiles WHERE id=1")
	blockedPlans, err := analyzeMySQLChangePlanReview(blocked)
	if err != nil || blockedPlans[1].Mode != changePlanReviewBlocked || blockedPlans[3].Mode != changePlanReviewBlocked {
		t.Fatalf("DROP/RENAME review classification=%+v err=%v", blockedPlans, err)
	}

	statements := mysqlChangePlanStatements(t, 99, "app", "CREATE TABLE new_items(id BIGINT PRIMARY KEY); INSERT INTO new_items VALUES(1); ALTER TABLE users ADD COLUMN marker INT; UPDATE users SET marker=1 WHERE id=1; ALTER TABLE source_items ADD INDEX idx_id(id); INSERT INTO target_items SELECT * FROM source_items; ALTER TABLE profiles ADD INDEX idx_user(user_id); UPDATE users JOIN profiles ON profiles.user_id=users.id SET users.active=1")
	statements = append(statements, mysqlChangePlanStatements(t, 100, "reporting", "CREATE TABLE audit_queue(id BIGINT PRIMARY KEY); INSERT INTO audit_queue VALUES(1)")...)
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	factory := &integrationProspectiveFactory{sourceDB: db, shadowDB: shadowDB}
	results, err := runMySQLProspectiveReview(ctx, statements, plans, factory, reviewRuleConfig{})
	if err != nil {
		t.Fatalf("prospective shadow review: %v", err)
	}
	if len(results) != 10 || results[1].ScanRowsConfidence != changePlanScanRowsUntrusted || results[3].ScanRowsConfidence != changePlanScanRowsUntrusted || results[5].ScanRowsConfidence != changePlanScanRowsUntrusted || results[7].ScanRowsConfidence != changePlanScanRowsUntrusted || results[9].ScanRowsConfidence != changePlanScanRowsUntrusted {
		t.Fatalf("unexpected prospective results: %+v", results)
	}
	var sourceNewTables, sourceMarkerColumns int
	if err := db.Get(&sourceNewTables, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='app' AND table_name='new_items'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Get(&sourceMarkerColumns, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='app' AND table_name='users' AND column_name='marker'`); err != nil {
		t.Fatal(err)
	}
	remainingShadowDatabases := 0
	for _, shadowName := range factory.shadowNames {
		var count int
		if err := db.Get(&count, `SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name=?`, shadowName); err != nil {
			t.Fatal(err)
		}
		remainingShadowDatabases += count
	}
	if len(factory.shadowNames) != 2 || sourceNewTables != 0 || sourceMarkerColumns != 0 || remainingShadowDatabases != 0 {
		t.Fatalf("prospective review isolation/cleanup failed: workspaces=%d source_table=%d source_column=%d shadow=%d", len(factory.shadowNames), sourceNewTables, sourceMarkerColumns, remainingShadowDatabases)
	}
}

type changePlanActorIDs struct{ submitter, reviewer, executor uint64 }

func seedChangePlanActors(t *testing.T, db *sqlx.DB) changePlanActorIDs {
	t.Helper()
	ids := changePlanActorIDs{}
	for _, actor := range []struct {
		name, group string
		dest        *uint64
	}{{"submitter", "admin", &ids.submitter}, {"reviewer", "data_owner", &ids.reviewer}, {"executor", "dba", &ids.executor}} {
		result, err := db.Exec(`INSERT INTO users(username,email,password,is_setup) VALUES (?,?,?,1)`, actor.name, actor.name+"@example.test", "unused")
		if err != nil {
			t.Fatal(err)
		}
		id, _ := result.LastInsertId()
		*actor.dest = uint64(id)
		if _, err := db.Exec(`INSERT INTO auth_group_memberships(user_id,auth_group,granted_by) VALUES (?,?,?)`, id, actor.group, ids.submitter); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func mustOwnedPlan(t *testing.T, repo *repository.ChangePlanRepo, id, owner uint64) *model.ChangePlan {
	t.Helper()
	plan, err := repo.GetOwnedByID(context.Background(), id, owner)
	if err != nil || plan == nil {
		t.Fatalf("load plan: %#v %v", plan, err)
	}
	return plan
}
func mustItemTicket(t *testing.T, repo *repository.TicketRepo, itemID uint64) *model.Ticket {
	t.Helper()
	ticket := mustItemTicketOrNil(t, repo, itemID)
	if ticket == nil {
		t.Fatalf("item %d has no ticket", itemID)
	}
	return ticket
}
func mustItemTicketOrNil(t *testing.T, repo *repository.TicketRepo, itemID uint64) *model.Ticket {
	t.Helper()
	ticket, err := repo.GetBySourceChangePlanItemID(context.Background(), itemID)
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}
func setTicketCompleted(t *testing.T, db *sqlx.DB, id uint64) {
	t.Helper()
	if _, err := db.Exec(`UPDATE tickets SET status='completed' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
}

func assertWorkflowAndRecipientsEqual(t *testing.T, db *sqlx.DB, directID, planID uint64) {
	t.Helper()
	load := func(id uint64) (string, string, []uint64) {
		var approval, executors string
		if err := db.QueryRow(`SELECT approval_user_ids,executor_user_ids FROM ticket_workflow_snapshots WHERE ticket_id=?`, id).Scan(&approval, &executors); err != nil {
			t.Fatal(err)
		}
		var recipients []uint64
		if err := db.Select(&recipients, `SELECT user_id FROM notifications WHERE resource_type='ticket' AND resource_id=? ORDER BY user_id`, id); err != nil {
			t.Fatal(err)
		}
		return approval, executors, recipients
	}
	a1, e1, r1 := load(directID)
	a2, e2, r2 := load(planID)
	var aa1, aa2, ee1, ee2 []uint64
	_ = json.Unmarshal([]byte(a1), &aa1)
	_ = json.Unmarshal([]byte(a2), &aa2)
	_ = json.Unmarshal([]byte(e1), &ee1)
	_ = json.Unmarshal([]byte(e2), &ee2)
	sort.Slice(aa1, func(i, j int) bool { return aa1[i] < aa1[j] })
	sort.Slice(aa2, func(i, j int) bool { return aa2[i] < aa2[j] })
	sort.Slice(ee1, func(i, j int) bool { return ee1[i] < ee1[j] })
	sort.Slice(ee2, func(i, j int) bool { return ee2[i] < ee2[j] })
	if !reflect.DeepEqual(aa1, aa2) || !reflect.DeepEqual(ee1, ee2) || !reflect.DeepEqual(r1, r2) {
		t.Fatalf("workflow/recipients differ: direct=%v/%v/%v plan=%v/%v/%v", aa1, e1, r1, aa2, e2, r2)
	}
}

func verifyChangePlanLifecycle(t *testing.T, ctx context.Context, db *sqlx.DB, plans *repository.ChangePlanRepo, input repository.ChangePlanCreateInput, ids changePlanActorIDs, creator *TicketHandler, coordinator *ChangePlanCoordinator) {
	t.Helper()
	input.Title = "lifecycle failure"
	input.Stages = append(input.Stages, repository.ChangePlanStageInput{Position: 3, Name: "cleanup", Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: input.Stages[0].Items[0].DBConnectionID, DatabaseName: "app", Title: "cleanup", SQLContent: "DELETE FROM public.plan_c7 WHERE id=1", ReviewSnapshots: input.Stages[1].Items[0].ReviewSnapshots}}})
	input.Stages = append(input.Stages, repository.ChangePlanStageInput{Position: 4, Name: "finalize", Items: []repository.ChangePlanItemInput{{Position: 1, TicketType: model.TicketTypeDML, DBConnectionID: input.Stages[0].Items[0].DBConnectionID, DatabaseName: "app", Title: "finalize", SQLContent: "UPDATE public.plan_c7 SET id=id", ReviewSnapshots: input.Stages[1].Items[0].ReviewSnapshots}}})
	plan, err := plans.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	ok, created, err := plans.SubmitWithTickets(ctx, plan.ID, ids.submitter, input.PreviewHash, changePlanIntegrationTicketInputs(t, ctx, creator, plan))
	if err != nil || !ok || len(created) != 4 {
		t.Fatalf("submit lifecycle plan: %v %v", ok, err)
	}
	plan = mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	ticketRepo := repository.NewTicketRepo(db)
	first, second, third, fourth := created[0], created[1], created[2], created[3]
	setTicketCompleted(t, db, first.ID)
	coordinator.runOnce(ctx)
	if _, err := db.Exec(`UPDATE tickets SET status='failed' WHERE id=?`, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE tickets SET status='approved' WHERE id=?`, fourth.ID); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); coordinator.runOnce(ctx) }()
	}
	wg.Wait()
	failed := mustOwnedPlan(t, plans, plan.ID, ids.submitter)
	thirdStatus := mustItemTicket(t, ticketRepo, *third.SourceChangePlanItemID).Status
	fourthStatus := mustItemTicket(t, ticketRepo, *fourth.SourceChangePlanItemID).Status
	if failed.Status != model.ChangePlanStatusFailed || thirdStatus != model.TicketStatusWithdrawn || fourthStatus != model.TicketStatusRejected {
		t.Fatalf("failure convergence plan=%s third=%s fourth=%s", failed.Status, thirdStatus, fourthStatus)
	}
	var terminalAudits int
	if err := db.Get(&terminalAudits, `SELECT COUNT(*) FROM audit_logs WHERE action_type='change_plan_failed' AND resource_id=?`, plan.ID); err != nil || terminalAudits != 1 {
		t.Fatalf("terminal audit count=%d err=%v", terminalAudits, err)
	}
	remaining := append([]repository.ChangePlanStageInput(nil), input.Stages[1:]...)
	for i := range remaining {
		remaining[i].Position = uint(i + 1)
	}
	continuation, err := plans.Create(ctx, repository.ChangePlanCreateInput{Title: "continuation", PreviewHash: "continuation-hash", SubmitterID: ids.submitter, SourceChangePlanID: &plan.ID, Stages: remaining})
	if err != nil || len(continuation.Stages) != 3 || continuation.SourceChangePlanID == nil || *continuation.SourceChangePlanID != plan.ID || mustOwnedPlan(t, plans, plan.ID, ids.submitter).Status != model.ChangePlanStatusFailed {
		t.Fatalf("continuation relation=%#v err=%v", continuation, err)
	}

	retryPlan, err := plans.Create(ctx, repository.ChangePlanCreateInput{Title: "admin retry", PreviewHash: input.PreviewHash, SubmitterID: ids.submitter, Stages: input.Stages})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, err := plans.SubmitWithTickets(ctx, retryPlan.ID, ids.submitter, input.PreviewHash, changePlanIntegrationTicketInputs(t, ctx, creator, retryPlan)); err != nil || !ok {
		t.Fatalf("submit retry plan: %v %v", ok, err)
	}
	retryPlan = mustOwnedPlan(t, plans, retryPlan.ID, ids.submitter)
	if err := plans.MarkNeedsAdminAttention(ctx, retryPlan.ID, retryPlan.Stages[0].ID, retryPlan.Stages[0].Items[0].ID, "materialization_failed", "temporary"); err != nil {
		t.Fatal(err)
	}
	if ok, err := plans.RetryNeedsAdminAttention(ctx, retryPlan.ID, retryPlan.Stages[0].ID); err != nil || !ok || mustOwnedPlan(t, plans, retryPlan.ID, ids.submitter).Status != model.ChangePlanStatusActive {
		t.Fatalf("admin retry=%v err=%v", ok, err)
	}

	withdrawPlan, err := plans.Create(ctx, repository.ChangePlanCreateInput{Title: "executing conflict", PreviewHash: input.PreviewHash, SubmitterID: ids.submitter, Stages: input.Stages})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, err := plans.SubmitWithTickets(ctx, withdrawPlan.ID, ids.submitter, input.PreviewHash, changePlanIntegrationTicketInputs(t, ctx, creator, withdrawPlan)); err != nil || !ok {
		t.Fatalf("submit withdraw plan: %v %v", ok, err)
	}
	withdrawPlan = mustOwnedPlan(t, plans, withdrawPlan.ID, ids.submitter)
	executing := mustItemTicket(t, ticketRepo, withdrawPlan.Stages[0].Items[0].ID)
	if _, err := db.Exec(`UPDATE tickets SET status='executing' WHERE id=?`, executing.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.Terminalize(ctx, repository.ChangePlanTerminalizeInput{PlanID: withdrawPlan.ID, TargetStatus: model.ChangePlanStatusWithdrawn}); !errors.Is(err, repository.ErrChangePlanExecutingChild) {
		t.Fatalf("withdraw executing error=%v", err)
	}
	if got := mustOwnedPlan(t, plans, withdrawPlan.ID, ids.submitter).Status; got != model.ChangePlanStatusActive {
		t.Fatalf("withdraw conflict changed plan=%s", got)
	}
}

// A ticket selects one database but may rename tables in several. Same-named tables from different
// databases used to collide in a single shadow database, failing every statement of the review.
func verifyCrossDatabaseTicketShadowValidation(t *testing.T, ctx context.Context, targetDB, shadowDB *sqlx.DB) {
	t.Helper()
	for _, statement := range []string{
		"DROP DATABASE IF EXISTS xdb_one",
		"DROP DATABASE IF EXISTS xdb_two",
		"CREATE DATABASE xdb_one",
		"CREATE DATABASE xdb_two",
		"CREATE TABLE xdb_one.t_account (id BIGINT PRIMARY KEY, eth_address VARCHAR(64) NOT NULL)",
		"CREATE TABLE xdb_two.t_account (id BIGINT PRIMARY KEY, user_id BIGINT NOT NULL, KEY idx_user (user_id))",
		"CREATE TABLE xdb_one.t_only (id BIGINT PRIMARY KEY)",
		"CREATE TABLE xdb_two.t_extra (id BIGINT PRIMARY KEY)",
	} {
		if _, err := targetDB.ExecContext(ctx, statement); err != nil {
			t.Fatalf("prepare cross-database fixture %q: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		_, _ = targetDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS xdb_one")
		_, _ = targetDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS xdb_two")
	})

	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, strings.Join([]string{
		"RENAME TABLE t_account TO t_account_bak",
		"RENAME TABLE xdb_two.t_account TO xdb_two.t_account_bak",
		"RENAME TABLE t_only TO xdb_two.t_only_moved",
		"RENAME TABLE xdb_two.t_extra TO xdb_one.t_account_bak",
	}, ";\n"))
	if err != nil {
		t.Fatal(err)
	}
	cloneTables, existenceErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(ctx, targetDB.DB, parsed.Statements, "xdb_one")
	if err != nil {
		t.Fatalf("collect clone tables: %v", err)
	}
	handler := &TicketHandler{}
	state := &mysqlTableShadowState{}
	for _, stmt := range parsed.Statements {
		_, _, prepErr, execErr := handler.prepareMySQLShadowValidation(ctx, targetDB.DB, shadowDB, stmt, "xdb_one", cloneTables, schemaInfo, nil, existenceErrors[stmt.Seq], state, nil, nil, reviewRuleConfig{})
		if prepErr != nil {
			t.Fatalf("statement %d prepare error = %v, want cross-database clone to succeed", stmt.Seq, prepErr)
		}
		// The last statement moves a table from xdb_two onto xdb_one.t_account_bak, which statement 1 already created.
		if stmt.Seq == len(parsed.Statements) {
			if execErr == nil || !strings.Contains(execErr.Error(), "1050") {
				t.Fatalf("statement %d exec error = %v, want table-exists conflict in xdb_one's shadow", stmt.Seq, execErr)
			}
			continue
		}
		if execErr != nil {
			t.Fatalf("statement %d exec error = %v, want success", stmt.Seq, execErr)
		}
	}
	if state.session == nil || len(state.session.created) != 2 {
		t.Fatalf("shadow databases = %+v, want one per source database", state.session)
	}
	state.cleanup()

	var remaining int
	if err := shadowDB.GetContext(ctx, &remaining, `SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE 'shadow\\_%'`); err != nil {
		t.Fatal(err)
	}
	var sourceTables int
	if err := targetDB.GetContext(ctx, &sourceTables, `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA IN ('xdb_one','xdb_two') AND TABLE_NAME IN ('t_account','t_only','t_extra')`); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 || sourceTables != 4 {
		t.Fatalf("remaining shadow databases = %d, untouched source tables = %d; want 0 and 4", remaining, sourceTables)
	}
}

// verifyReviewDatabaseMatrixAgainstMySQL covers how reviews pick databases, on the xdb_one / xdb_two
// fixture: unqualified names belong to the selected database (ticket) or block database (change plan),
// tickets may name and reference other databases, and change plan blocks stay within their database.
func verifyReviewDatabaseMatrixAgainstMySQL(t *testing.T, ctx context.Context, targetDB, shadowDB *sqlx.DB) {
	t.Helper()
	runTicketDDL := func(sqlText string) *mysqlTableShadowState {
		t.Helper()
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sqlText)
		if err != nil {
			t.Fatal(err)
		}
		cloneTables, existenceErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(ctx, targetDB.DB, parsed.Statements, "xdb_one")
		if err != nil {
			t.Fatalf("%q: collect clone tables: %v", sqlText, err)
		}
		state := &mysqlTableShadowState{}
		for _, stmt := range parsed.Statements {
			_, _, prepErr, execErr := (&TicketHandler{}).prepareMySQLShadowValidation(ctx, targetDB.DB, shadowDB, stmt, "xdb_one", cloneTables, schemaInfo, nil, existenceErrors[stmt.Seq], state, nil, nil, reviewRuleConfig{})
			if prepErr != nil || execErr != nil {
				if state.cleanup != nil {
					state.cleanup()
				}
				t.Fatalf("ticket DDL %q: prepare = %v, execute = %v", stmt.RawSQL, prepErr, execErr)
			}
		}
		return state
	}
	shadowHasColumn := func(database, table, column string) bool {
		t.Helper()
		var count int
		if err := shadowDB.GetContext(ctx, &count, `SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND COLUMN_NAME = ?`, database, table, column); err != nil {
			t.Fatal(err)
		}
		return count == 1
	}

	// Ticket DDL 1-3: shadow validation per source database.
	state := runTicketDDL("ALTER TABLE t_only ADD COLUMN note INT")
	if !shadowHasColumn(state.session.database, "t_only", "note") || len(state.session.created) != 1 {
		t.Fatalf("ticket DDL 1: unqualified table must change xdb_one's shadow only; shadows = %v", state.session.created)
	}
	state.cleanup()
	state = runTicketDDL("RENAME TABLE xdb_two.t_extra TO xdb_two.t_extra_bak; ALTER TABLE xdb_two.t_account ADD COLUMN z INT")
	if len(state.session.created) != 2 || !shadowHasColumn(state.session.shadows["xdb_two"], "t_account", "z") {
		t.Fatalf("ticket DDL 2: xdb_two tables must change in xdb_two's shadow; shadows = %v", state.session.created)
	}
	state.cleanup()
	state = runTicketDDL("CREATE TABLE t_like_two LIKE xdb_two.t_account; CREATE TABLE t_child (aid BIGINT, FOREIGN KEY (aid) REFERENCES xdb_two.t_account(id))")
	if !shadowHasColumn(state.session.database, "t_like_two", "user_id") || shadowHasColumn(state.session.database, "t_like_two", "eth_address") {
		t.Fatal("ticket DDL 3: LIKE xdb_two.t_account must copy xdb_two's definition, not xdb_one's same-named table")
	}
	state.cleanup()

	// Ticket DML 4-6: EXPLAIN on the target with the selected database as default, as openTicketSQLDB does.
	explainDB, err := sql.Open("mysql", strings.Replace(os.Getenv("CHANGE_PLAN_IT_TARGET_DSN"), ")/?", ")/xdb_one?", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer explainDB.Close()
	for _, statement := range []string{
		"UPDATE t_only SET id = id WHERE id = 1",                                       // 4
		"DELETE FROM t_only WHERE id = 1",                                              // 4
		"INSERT INTO xdb_two.t_extra VALUES (9)",                                       // 5
		"DELETE FROM xdb_two.t_account WHERE id = 1",                                   // 5
		"INSERT INTO xdb_two.t_extra SELECT id FROM t_only",                            // 6
		"UPDATE xdb_two.t_account a JOIN t_only o ON o.id = a.id SET a.user_id = o.id", // 6
	} {
		if _, err := sqlreview.CheckExplainWithStats(ctx, explainDB, statement, 1000); err != nil {
			t.Fatalf("ticket DML %q: %v", statement, err)
		}
	}
	if _, err := sqlreview.CheckExplainWithStats(ctx, explainDB, "INSERT INTO t_extra VALUES (1)", 1000); err == nil {
		t.Fatal("ticket DML: unqualified t_extra must resolve to xdb_one, where it does not exist")
	}

	// Change plan: blocks stay within their database; same-named tables in two blocks do not interfere.
	runChangePlan := func(blocks [][2]string) ([]changePlanStatementReviewPlan, []changePlanProspectiveResult, error) {
		t.Helper()
		statements := make([]changePlanReviewStatement, 0)
		for _, block := range blocks {
			statements = append(statements, mysqlChangePlanStatements(t, 1, block[0], block[1])...)
		}
		plans, err := analyzeMySQLChangePlanReview(statements)
		if err != nil {
			t.Fatal(err)
		}
		for index, plan := range plans {
			if plan.Mode == changePlanReviewBlocked {
				return plans, nil, fmt.Errorf("statement %d blocked: %s", index+1, plan.ReasonCode)
			}
		}
		results, err := runMySQLProspectiveReview(ctx, statements, plans, &integrationProspectiveFactory{sourceDB: targetDB, shadowDB: shadowDB}, reviewRuleConfig{})
		return plans, results, err
	}
	// Single block 1, 4 and 7: the DML after the DDL only validates against the changed shadow (note exists only there).
	_, results, err := runChangePlan([][2]string{{"xdb_one", "ALTER TABLE t_only ADD COLUMN note INT; UPDATE t_only SET note = 1; CREATE TABLE t_copy LIKE t_account; UPDATE t_account SET eth_address = ''"}})
	if err != nil || len(results) != 4 || results[1].Status != changePlanProspectiveValidated || results[3].Status != changePlanProspectiveSkipped {
		t.Fatalf("change plan single block: results = %+v, err = %v", results, err)
	}
	// Single block 2, 3, 5 and 6: naming or referencing another database is blocked before any shadow work.
	for _, statement := range []string{
		"ALTER TABLE xdb_two.t_extra ADD COLUMN x INT",
		"CREATE TABLE t_copy LIKE xdb_two.t_account",
		"CREATE TABLE t_child (aid BIGINT, FOREIGN KEY (aid) REFERENCES xdb_two.t_account(id))",
		"INSERT INTO xdb_two.t_extra VALUES (1)",
		"INSERT INTO t_only SELECT id FROM xdb_two.t_extra",
	} {
		if _, _, err := runChangePlan([][2]string{{"xdb_one", statement}}); err == nil || !strings.Contains(err.Error(), "cross_database_dependency_unsupported") {
			t.Fatalf("change plan %q: err = %v, want cross_database_dependency_unsupported", statement, err)
		}
	}
	// Multiple blocks: each block's t_account changes in its own database's shadow.
	_, results, err = runChangePlan([][2]string{
		{"xdb_one", "ALTER TABLE t_account ADD COLUMN a1 INT; UPDATE t_account SET a1 = 1"},
		{"xdb_two", "ALTER TABLE t_account ADD COLUMN a2 INT; UPDATE t_account SET a2 = 2"},
	})
	if err != nil || len(results) != 4 {
		t.Fatalf("change plan multi block: results = %+v, err = %v", results, err)
	}
	_, _, err = runChangePlan([][2]string{
		{"xdb_one", "ALTER TABLE t_account ADD COLUMN a1 INT"},
		{"xdb_two", "ALTER TABLE t_account ADD COLUMN a2 INT; UPDATE t_account SET a1 = 1"},
	})
	if err == nil || !strings.Contains(err.Error(), "a1") {
		t.Fatalf("change plan multi block: xdb_two must not see xdb_one's a1 column; err = %v", err)
	}
	if _, _, err := runChangePlan([][2]string{{"xdb_one", "ALTER TABLE t_account ADD COLUMN a1 INT"}, {"xdb_two", "UPDATE xdb_one.t_account SET a1 = 1"}}); err == nil || !strings.Contains(err.Error(), "cross_database_dependency_unsupported") {
		t.Fatalf("change plan multi block: cross-block DML err = %v, want cross_database_dependency_unsupported", err)
	}

	var remaining int
	if err := shadowDB.GetContext(ctx, &remaining, `SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE 'shadow\\_%'`); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("remaining shadow databases = %d, want 0", remaining)
	}
}

// verifyShadowReviewUnderPoolLimit runs reviews against a shadow pool capped like
// DB_POOL_SHADOW_META_MAX_OPEN (as low as 1). A review must never need more shadow connections
// than the cap at once, or it waits on itself until the request is cancelled.
func verifyShadowReviewUnderPoolLimit(t *testing.T, ctx context.Context, targetDB *sqlx.DB) {
	t.Helper()
	if _, err := targetDB.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS xdb_three"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS xdb_three.t_account (id BIGINT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = targetDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS xdb_three") })

	limitedShadowDB := func(t *testing.T, maxOpen int) *sqlx.DB {
		t.Helper()
		db, err := sqlx.Connect("mysql", os.Getenv("CHANGE_PLAN_IT_SHADOW_DSN"))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(maxOpen)
		db.SetMaxIdleConns(maxOpen)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	changePlan := func(shadow *sqlx.DB, blocks [][2]string) error {
		statements := make([]changePlanReviewStatement, 0)
		for _, block := range blocks {
			statements = append(statements, mysqlChangePlanStatements(t, 1, block[0], block[1])...)
		}
		plans, err := analyzeMySQLChangePlanReview(statements)
		if err != nil {
			return err
		}
		reviewCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		startedAt := time.Now()
		if _, err := runMySQLProspectiveReview(reviewCtx, statements, plans, &integrationProspectiveFactory{sourceDB: targetDB, shadowDB: shadow}, reviewRuleConfig{}); err != nil {
			return fmt.Errorf("%d blocks: review failed after %v: %w", len(blocks), time.Since(startedAt).Round(time.Millisecond), err)
		}
		return nil
	}
	ticketMixedDDL := func(shadow *sqlx.DB) error {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "ALTER TABLE t_only ADD COLUMN note INT;\nCREATE DATABASE xdb_created_by_ticket")
		if err != nil {
			return err
		}
		reviewCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cloneTables, existenceErrors, schemaInfo, err := mysqlDDLShadowCloneTablesForValidStatements(reviewCtx, targetDB.DB, parsed.Statements, "xdb_one")
		if err != nil {
			return err
		}
		state := &mysqlTableShadowState{}
		defer func() {
			if state.cleanup != nil {
				state.cleanup()
			}
		}()
		startedAt := time.Now()
		for _, stmt := range parsed.Statements {
			_, _, prepErr, execErr := (&TicketHandler{}).prepareMySQLShadowValidation(reviewCtx, targetDB.DB, shadow, stmt, "xdb_one", cloneTables, schemaInfo, nil, existenceErrors[stmt.Seq], state, nil, nil, reviewRuleConfig{})
			if prepErr != nil || execErr != nil {
				return fmt.Errorf("%q failed after %v: prepare = %v, execute = %v", stmt.RawSQL, time.Since(startedAt).Round(time.Millisecond), prepErr, execErr)
			}
		}
		return nil
	}
	mustPass := func(t *testing.T, maxOpen int, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("max_open=%d: %v", maxOpen, err)
		}
	}

	oneBlock := [][2]string{{"xdb_one", "ALTER TABLE t_account ADD COLUMN a1 INT"}}
	twoBlocks := [][2]string{{"xdb_one", "ALTER TABLE t_account ADD COLUMN a1 INT"}, {"xdb_two", "ALTER TABLE t_account ADD COLUMN a2 INT"}}
	threeBlocks := append(append([][2]string{}, twoBlocks...), [2]string{"xdb_three", "ALTER TABLE t_account ADD COLUMN a3 INT"})
	t.Run("max_open=1 change plan 1 block (control)", func(t *testing.T) { mustPass(t, 1, changePlan(limitedShadowDB(t, 1), oneBlock)) })
	t.Run("max_open=1 change plan 2 blocks", func(t *testing.T) { mustPass(t, 1, changePlan(limitedShadowDB(t, 1), twoBlocks)) })
	t.Run("max_open=1 change plan 3 blocks", func(t *testing.T) { mustPass(t, 1, changePlan(limitedShadowDB(t, 1), threeBlocks)) })
	t.Run("max_open=1 ticket table DDL with CREATE DATABASE", func(t *testing.T) { mustPass(t, 1, ticketMixedDDL(limitedShadowDB(t, 1))) })
	t.Run("max_open=2 change plan 2 blocks", func(t *testing.T) { mustPass(t, 2, changePlan(limitedShadowDB(t, 2), twoBlocks)) })
	t.Run("max_open=2 change plan 3 blocks", func(t *testing.T) { mustPass(t, 2, changePlan(limitedShadowDB(t, 2), threeBlocks)) })
	t.Run("max_open=2 ticket table DDL with CREATE DATABASE", func(t *testing.T) { mustPass(t, 2, ticketMixedDDL(limitedShadowDB(t, 2))) })
	// Many users review at once: every review shares the capped pool and must still finish.
	for _, maxOpen := range []int{1, 2} {
		maxOpen := maxOpen
		t.Run(fmt.Sprintf("max_open=%d six concurrent reviews", maxOpen), func(t *testing.T) {
			shadow := limitedShadowDB(t, maxOpen)
			errs := make(chan error, 6)
			var wg sync.WaitGroup
			for index := 0; index < 6; index++ {
				wg.Add(1)
				go func(index int) {
					defer wg.Done()
					if index%2 == 0 {
						errs <- changePlan(shadow, threeBlocks)
					} else {
						errs <- ticketMixedDDL(shadow)
					}
				}(index)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				mustPass(t, maxOpen, err)
			}
		})
	}
}

func reviewIssuesText(issues model.ReviewIssues) string {
	if message := issues.Message(); message != nil {
		return *message
	}
	return ""
}
