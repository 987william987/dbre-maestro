package handler

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
	mysqlDriver "github.com/go-sql-driver/mysql"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

type fakeMySQLProspectiveWorkspace struct {
	events       []string
	errOn        string
	closed       bool
	shadowSchema string
	findings     ddlStandardFindings
	table        *reviewTableMetadata
}

func (w *fakeMySQLProspectiveWorkspace) ApplyDDL(ctx context.Context, statement sqlparse.ParsedStatement, _ reviewRuleConfig) (ddlStandardFindings, *reviewTableMetadata, error) {
	if err := ctx.Err(); err != nil {
		return ddlStandardFindings{}, nil, err
	}
	w.events = append(w.events, "ddl:"+statement.RawSQL)
	if w.errOn == statement.RawSQL {
		return ddlStandardFindings{}, nil, errors.New("ddl failed")
	}
	if node, ok := statement.AST.(tidbast.Node); ok && w.shadowSchema != "" {
		// Mirror the real workspace, which rewrites table names in the shared AST to the shadow schema.
		collector := &mysqlShadowNameCollector{}
		node.Accept(collector)
		_ = pointMySQLTablesAtShadow(ctx, collector.tables, nil, "", &mysqlShadowSession{database: w.shadowSchema})
	}
	return w.findings, w.table, nil
}
func (w *fakeMySQLProspectiveWorkspace) ValidateDML(ctx context.Context, statement sqlparse.ParsedStatement) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.events = append(w.events, "dml:"+statement.RawSQL)
	if w.errOn == statement.RawSQL {
		return errors.New("dml failed")
	}
	return nil
}
func (w *fakeMySQLProspectiveWorkspace) Close() { w.closed = true }

type fakeMySQLProspectiveFactory struct {
	workspaces   map[string]*fakeMySQLProspectiveWorkspace
	created      []string
	errOn        string
	shadowSchema string
	findings     ddlStandardFindings
	table        *reviewTableMetadata
}

func (f *fakeMySQLProspectiveFactory) Create(_ context.Context, connectionID uint64, database string, _ []changePlanReviewStatement) (mysqlProspectiveWorkspace, error) {
	key := changePlanWorkspaceKey(connectionID, database)
	f.created = append(f.created, key)
	w := &fakeMySQLProspectiveWorkspace{errOn: f.errOn, shadowSchema: f.shadowSchema, findings: f.findings, table: f.table}
	f.workspaces[key] = w
	return w, nil
}

func TestRunMySQLProspectiveReviewPreservesOrderAndSkipsRealDML(t *testing.T) {
	statements := mysqlChangePlanStatements(t, 7, "app", "UPDATE existing SET active=1; CREATE TABLE new_items(id BIGINT); INSERT INTO new_items VALUES(1)")
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	factory := &fakeMySQLProspectiveFactory{workspaces: make(map[string]*fakeMySQLProspectiveWorkspace)}
	results, err := runMySQLProspectiveReview(context.Background(), statements, plans, factory, reviewRuleConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Status != changePlanProspectiveSkipped || results[0].ScanRowsConfidence != changePlanScanRowsTrusted {
		t.Fatalf("real DML result = %+v", results[0])
	}
	if results[2].ScanRowsConfidence != changePlanScanRowsUntrusted {
		t.Fatalf("prospective DML result = %+v", results[2])
	}
	w := factory.workspaces[changePlanWorkspaceKey(7, "app")]
	want := []string{"ddl:CREATE TABLE new_items(id BIGINT);", "dml:INSERT INTO new_items VALUES(1)"}
	if !reflect.DeepEqual(w.events, want) {
		t.Fatalf("events = %#v, want %#v", w.events, want)
	}
	if !w.closed {
		t.Fatal("workspace was not cleaned up")
	}
}

func TestRunMySQLProspectiveReviewIsolatesTargetsAndCleansUpOnFailure(t *testing.T) {
	left := mysqlChangePlanStatements(t, 7, "app", "CREATE TABLE left_items(id BIGINT)")
	right := mysqlChangePlanStatements(t, 8, "other", "CREATE TABLE right_items(id BIGINT)")
	statements := append(left, right...)
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	factory := &fakeMySQLProspectiveFactory{workspaces: make(map[string]*fakeMySQLProspectiveWorkspace), errOn: right[0].Statement.RawSQL}
	if _, err := runMySQLProspectiveReview(context.Background(), statements, plans, factory, reviewRuleConfig{}); err == nil {
		t.Fatal("expected workspace execution failure")
	}
	if len(factory.created) != 2 {
		t.Fatalf("created %d workspaces, want 2", len(factory.created))
	}
	for key, workspace := range factory.workspaces {
		if !workspace.closed {
			t.Errorf("workspace %q was not cleaned up", key)
		}
	}
}

func TestRunMySQLProspectiveReviewStopsAndCleansUpWhenContextIsCancelled(t *testing.T) {
	statements := mysqlChangePlanStatements(t, 7, "app", "CREATE TABLE items(id BIGINT)")
	plans, err := analyzeMySQLChangePlanReview(statements)
	if err != nil {
		t.Fatal(err)
	}
	factory := &fakeMySQLProspectiveFactory{workspaces: make(map[string]*fakeMySQLProspectiveWorkspace)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runMySQLProspectiveReview(ctx, statements, plans, factory, reviewRuleConfig{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	workspace := factory.workspaces[changePlanWorkspaceKey(7, "app")]
	if workspace == nil || !workspace.closed {
		t.Fatal("cancelled workspace was not cleaned up")
	}
	if len(workspace.events) != 0 {
		t.Fatalf("cancelled workspace executed statements: %#v", workspace.events)
	}
}

func TestRewriteMySQLDMLForShadowRewritesPhysicalTablesButNotCTEName(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "WITH selected AS (SELECT id FROM users) UPDATE accounts JOIN selected ON selected.id=accounts.id SET accounts.active=1")
	if err != nil {
		t.Fatal(err)
	}
	rewritten, err := rewriteMySQLDMLForSession(context.Background(), parsed.Statements[0], "app", &mysqlShadowSession{database: "shadow_app"})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"`shadow_app`.`users`", "`shadow_app`.`accounts`", "JOIN `selected`"} {
		if !strings.Contains(rewritten, expected) {
			t.Errorf("rewritten SQL %q does not contain %q", rewritten, expected)
		}
	}
	if strings.Contains(rewritten, "`shadow_app`.`selected`") {
		t.Fatalf("CTE name was rewritten as a physical table: %s", rewritten)
	}
}

func TestChangePlanProspectiveErrorUsesOriginalStatementLocationAndObject(t *testing.T) {
	sqlText := "-- existing write\nINSERT INTO test VALUES (1);\n\n-- missing object\nDROP TABLE smoke_test;"
	statements := mysqlChangePlanStatements(t, 7, "william_test", sqlText)
	lines := changePlanStatementStartLines(sqlText, []sqlparse.ParsedStatement{statements[0].Statement, statements[1].Statement})
	if !reflect.DeepEqual(lines, []int{2, 5}) {
		t.Fatalf("statement lines = %v, want [2 5]", lines)
	}
	err := &changePlanProspectiveError{StatementIndex: 1, Err: &mysqlDriver.MySQLError{Number: 1051, Message: "Unknown table 'shadow_william_test_123.smoke_test'"}}
	got := formatChangePlanProspectiveError(err, statements[1], changePlanPreviewSource{blockPosition: 1, statementSeq: 2, startLine: lines[1]})
	want := "Line 5 (statement 2): table william_test.smoke_test does not exist"
	if got != want {
		t.Fatalf("formatted error = %q, want %q", got, want)
	}
	if strings.Contains(got, "shadow_") {
		t.Fatalf("formatted error leaked shadow schema: %q", got)
	}
}

func TestChangePlanProspectiveErrorRedactsShadowSchemaFromMutatedAST(t *testing.T) {
	input := mysqlChangePlanStatements(t, 7, "william_test", "DROP TABLE smoke_test")[0]
	drop := input.Statement.AST.(*tidbast.DropTableStmt)
	drop.Tables[0].Schema = tidbast.NewCIStr("shadow_william_test_1791465775124")
	err := &changePlanProspectiveError{StatementIndex: 0, Err: &mysqlDriver.MySQLError{Number: 1051, Message: "Unknown table 'shadow_william_test_1791465775124.smoke_test'"}}

	got := formatChangePlanProspectiveError(err, input, changePlanPreviewSource{blockPosition: 1, statementSeq: 6, startLine: 18})
	if got != "Line 18 (statement 6): table william_test.smoke_test does not exist" {
		t.Fatalf("formatted error = %q", got)
	}
}

func TestChangePlanProspectiveErrorRedactsShadowSchemaForOtherMySQLErrors(t *testing.T) {
	input := mysqlChangePlanStatements(t, 7, "william_test", "UPDATE test SET missing_column = 1")[0]
	err := &changePlanProspectiveError{StatementIndex: 0, Err: &mysqlDriver.MySQLError{Number: 1054, Message: "Unknown column 'shadow_william_test_123.test.missing_column' in 'field list'"}}
	got := formatChangePlanProspectiveError(err, input, changePlanPreviewSource{blockPosition: 2, statementSeq: 4, startLine: 12})
	if strings.Contains(got, "shadow_") {
		t.Fatalf("formatted error leaked shadow schema: %q", got)
	}
	for _, want := range []string{"Line 12 (statement 4)", "william_test.test.missing_column"} {
		if !strings.Contains(got, want) {
			t.Fatalf("formatted error %q does not contain %q", got, want)
		}
	}
}

func TestChangePlanProspectiveErrorUsesOnlyOriginalStatementNumber(t *testing.T) {
	input := mysqlChangePlanStatements(t, 7, "william_test", "CREATE TABLE change_plan_test (id INT)")[0]
	factory := &fakeMySQLProspectiveFactory{workspaces: make(map[string]*fakeMySQLProspectiveWorkspace), errOn: input.Statement.RawSQL}
	plans, err := analyzeMySQLChangePlanReview([]changePlanReviewStatement{input})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runMySQLProspectiveReview(context.Background(), []changePlanReviewStatement{input}, plans, factory, reviewRuleConfig{})
	if err == nil {
		t.Fatal("expected prospective review failure")
	}

	got := formatChangePlanProspectiveError(err, input, changePlanPreviewSource{blockPosition: 1, statementSeq: 3, startLine: 8})
	if got != "Line 8 (statement 3): ddl failed" {
		t.Fatalf("formatted error = %q", got)
	}
	if strings.Contains(got, "prospective review statement 1") {
		t.Fatalf("formatted error leaked internal statement number: %q", got)
	}
}
