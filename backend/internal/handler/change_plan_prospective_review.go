package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

var changePlanShadowSchemaPattern = regexp.MustCompile(`(?i)shadow_[a-z0-9_]+_[0-9]+`)

type changePlanProspectiveStatus string

const (
	changePlanProspectiveSkipped   changePlanProspectiveStatus = "real_review_required"
	changePlanProspectiveValidated changePlanProspectiveStatus = "validated"
)

type changePlanProspectiveResult struct {
	Status             changePlanProspectiveStatus
	ScanRowsConfidence changePlanScanRowsConfidence
}

func changePlanStatementStartLines(sqlText string, statements []sqlparse.ParsedStatement) []int {
	lines := make([]int, len(statements))
	cursor := 0
	for index, statement := range statements {
		raw := strings.TrimSpace(statement.RawSQL)
		offset := strings.Index(sqlText[cursor:], raw)
		if offset < 0 {
			lines[index] = 1
			continue
		}
		cursor += offset
		statementOffset := cursor
		if fields := strings.Fields(statement.NormalizedSQL); len(fields) > 0 {
			if keywordOffset := strings.Index(strings.ToLower(raw), strings.ToLower(fields[0])); keywordOffset >= 0 {
				statementOffset += keywordOffset
			}
		}
		lines[index] = 1 + strings.Count(sqlText[:statementOffset], "\n")
		cursor += len(raw)
	}
	return lines
}

func formatChangePlanProspectiveError(err error, input changePlanReviewStatement, source changePlanPreviewSource) string {
	location := fmt.Sprintf("Line %d (statement %d)", source.startLine, source.statementSeq)
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) && (mysqlErr.Number == 1051 || mysqlErr.Number == 1146) {
		dependencies := collectMySQLStatementDependencies(input.Statement, input.DatabaseName)
		if len(dependencies) > 0 {
			database := changePlanShadowSchemaPattern.ReplaceAllString(dependencies[0].database, input.DatabaseName)
			return fmt.Sprintf("%s: table %s.%s does not exist", location, database, dependencies[0].table)
		}
	}
	message := sanitizeMySQLShadowValidationError(err)
	message = changePlanShadowSchemaPattern.ReplaceAllString(message, input.DatabaseName)
	return location + ": " + message
}

type changePlanProspectiveError struct {
	StatementIndex int
	Err            error
}

func (e *changePlanProspectiveError) Error() string { return e.Err.Error() }
func (e *changePlanProspectiveError) Unwrap() error { return e.Err }

type mysqlProspectiveWorkspace interface {
	ApplyDDL(context.Context, sqlparse.ParsedStatement) error
	ValidateDML(context.Context, sqlparse.ParsedStatement) error
	Close()
}

type mysqlProspectiveWorkspaceFactory interface {
	Create(context.Context, uint64, string, []changePlanReviewStatement) (mysqlProspectiveWorkspace, error)
}

func runMySQLProspectiveReview(ctx context.Context, statements []changePlanReviewStatement, plans []changePlanStatementReviewPlan, factory mysqlProspectiveWorkspaceFactory) ([]changePlanProspectiveResult, error) {
	if len(statements) != len(plans) {
		return nil, fmt.Errorf("prospective review input length mismatch")
	}
	workspaces := make(map[string]mysqlProspectiveWorkspace)
	defer func() {
		for _, workspace := range workspaces {
			workspace.Close()
		}
	}()
	results := make([]changePlanProspectiveResult, 0, len(statements))
	for index, input := range statements {
		plan := plans[index]
		if plan.Mode == changePlanReviewBlocked {
			return nil, &changePlanProspectiveError{StatementIndex: index, Err: fmt.Errorf("statement is blocked: %s", plan.ReasonCode)}
		}
		if isChangePlanDML(input.Statement.Kind) && plan.Mode == changePlanReviewReal {
			results = append(results, changePlanProspectiveResult{Status: changePlanProspectiveSkipped, ScanRowsConfidence: changePlanScanRowsTrusted})
			continue
		}
		key := changePlanWorkspaceKey(input.ConnectionID, input.DatabaseName)
		workspace := workspaces[key]
		if workspace == nil {
			var err error
			workspace, err = factory.Create(ctx, input.ConnectionID, input.DatabaseName, statementsForProspectiveTarget(statements, plans, input.ConnectionID, input.DatabaseName))
			if err != nil {
				return nil, &changePlanProspectiveError{StatementIndex: index, Err: fmt.Errorf("prepare prospective workspace: %w", err)}
			}
			workspaces[key] = workspace
		}
		var err error
		if isChangePlanDML(input.Statement.Kind) {
			err = workspace.ValidateDML(ctx, input.Statement)
		} else {
			err = workspace.ApplyDDL(ctx, input.Statement)
		}
		if err != nil {
			return nil, &changePlanProspectiveError{StatementIndex: index, Err: err}
		}
		confidence := changePlanScanRowsNA
		if isChangePlanDML(input.Statement.Kind) {
			confidence = changePlanScanRowsUntrusted
		}
		results = append(results, changePlanProspectiveResult{Status: changePlanProspectiveValidated, ScanRowsConfidence: confidence})
	}
	return results, nil
}

func changePlanWorkspaceKey(connectionID uint64, database string) string {
	return fmt.Sprintf("%d\x00%s", connectionID, strings.ToLower(strings.TrimSpace(database)))
}

func statementsForProspectiveTarget(statements []changePlanReviewStatement, plans []changePlanStatementReviewPlan, connectionID uint64, database string) []changePlanReviewStatement {
	result := make([]changePlanReviewStatement, 0)
	for index, statement := range statements {
		if plans[index].Mode == changePlanReviewReal {
			continue
		}
		if statement.ConnectionID == connectionID && strings.EqualFold(statement.DatabaseName, database) {
			result = append(result, statement)
		}
	}
	return result
}

type ticketMySQLProspectiveWorkspaceFactory struct{ handler *TicketHandler }

func (f ticketMySQLProspectiveWorkspaceFactory) Create(ctx context.Context, connectionID uint64, database string, statements []changePlanReviewStatement) (mysqlProspectiveWorkspace, error) {
	readonlyDB, readonlyCleanup, _, err := f.handler.openShadowValidationReadonlyDB(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	metaDB := f.handler.shadowValidationDB
	if metaDB == nil {
		metaDB = f.handler.tickets.DB()
	}
	cloneTables, err := mysqlProspectiveCloneTables(statements, database)
	if err != nil {
		readonlyCleanup()
		return nil, err
	}
	shadowSession, shadowCleanup, err := cloneMySQLDatabaseTablesToShadow(ctx, readonlyDB, metaDB, database, cloneTables, nil, false, &mysqlShadowValidationTimings{})
	if err != nil {
		readonlyCleanup()
		return nil, err
	}
	return &ticketMySQLProspectiveWorkspace{metaDB: metaDB, shadowSession: shadowSession, shadowDatabase: shadowSession.database, cleanup: func() { shadowCleanup(); readonlyCleanup() }}, nil
}

func mysqlProspectiveCloneTables(statements []changePlanReviewStatement, database string) ([]mysqlShadowCloneTable, error) {
	items := make([]mysqlShadowCloneTable, 0)
	for _, input := range statements {
		for _, dependency := range collectMySQLStatementDependencies(input.Statement, database) {
			items = append(items, mysqlShadowCloneTable{database: dependency.database, table: dependency.table, required: false})
		}
		ddlTables, err := mysqlDDLShadowCloneTables(input.Statement, database)
		if err != nil {
			return nil, err
		}
		for _, table := range ddlTables {
			table.required = false
			items = append(items, table)
		}
	}
	return items, nil
}

type ticketMySQLProspectiveWorkspace struct {
	metaDB         *sqlx.DB
	shadowSession  *mysqlShadowSession
	shadowDatabase string
	cleanup        func()
}

func (w *ticketMySQLProspectiveWorkspace) ApplyDDL(ctx context.Context, statement sqlparse.ParsedStatement) error {
	rewritten, _, _, err := rewriteMySQLDDLForShadow(statement, w.shadowDatabase)
	if err != nil {
		return err
	}
	return w.shadowSession.exec(ctx, rewritten)
}

func (w *ticketMySQLProspectiveWorkspace) ValidateDML(ctx context.Context, statement sqlparse.ParsedStatement) error {
	rewritten, err := rewriteMySQLDMLForShadow(statement, w.shadowDatabase)
	if err != nil {
		return err
	}
	return executeShadowExplain(ctx, w.metaDB, w.shadowDatabase, rewritten)
}

func (w *ticketMySQLProspectiveWorkspace) Close() {
	if w.cleanup != nil {
		w.cleanup()
		w.cleanup = nil
	}
}

type mysqlCTENameCollector map[string]struct{}

func (v mysqlCTENameCollector) Enter(node tidbast.Node) (tidbast.Node, bool) {
	if cte, ok := node.(*tidbast.CommonTableExpression); ok {
		v[strings.ToLower(cte.Name.O)] = struct{}{}
	}
	return node, false
}
func (v mysqlCTENameCollector) Leave(node tidbast.Node) (tidbast.Node, bool) { return node, true }

type mysqlShadowTableRewriter struct {
	shadowDatabase string
	cteNames       map[string]struct{}
}

func (v *mysqlShadowTableRewriter) Enter(node tidbast.Node) (tidbast.Node, bool) {
	if table, ok := node.(*tidbast.TableName); ok {
		if table.Schema.O == "" {
			if _, isCTE := v.cteNames[strings.ToLower(table.Name.O)]; isCTE {
				return node, false
			}
		}
		table.Schema = tidbast.NewCIStr(v.shadowDatabase)
	}
	return node, false
}
func (v *mysqlShadowTableRewriter) Leave(node tidbast.Node) (tidbast.Node, bool) { return node, true }

func rewriteMySQLDMLForShadow(statement sqlparse.ParsedStatement, shadowDatabase string) (string, error) {
	node, ok := statement.AST.(tidbast.StmtNode)
	if !ok || node == nil || !isChangePlanDML(statement.Kind) {
		return "", fmt.Errorf("mysql dml AST is unavailable")
	}
	cteNames := make(mysqlCTENameCollector)
	node.Accept(cteNames)
	node.Accept(&mysqlShadowTableRewriter{shadowDatabase: shadowDatabase, cteNames: cteNames})
	rewritten := restoreMySQLNode(node)
	if rewritten == "" {
		return "", fmt.Errorf("rewrite MySQL DML for shadow failed")
	}
	return rewritten, nil
}

func executeShadowExplain(ctx context.Context, metaDB *sqlx.DB, shadowDatabase, sqlText string) error {
	conn, err := metaDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var originalDatabase sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&originalDatabase); err != nil {
		return err
	}
	defer func() {
		if originalDatabase.Valid && strings.TrimSpace(originalDatabase.String) != "" {
			_, _ = conn.ExecContext(context.Background(), "USE "+quoteMySQLIdentifier(originalDatabase.String))
		}
	}()
	if _, err := conn.ExecContext(ctx, "USE "+quoteMySQLIdentifier(shadowDatabase)); err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, "EXPLAIN "+sqlText)
	if err != nil {
		return err
	}
	return rows.Close()
}
