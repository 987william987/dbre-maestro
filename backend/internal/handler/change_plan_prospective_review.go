package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	mysqlDriver "github.com/go-sql-driver/mysql"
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
	// Findings are the shadow-table rule results (DDL algorithm, index rules) from the shared
	// executeMySQLShadowTableDDL, the same evaluation ordinary DDL tickets get.
	Findings ddlStandardFindings
	// Table is the target table's metadata the DDL rules used; without a snapshot it carries the row and size
	// estimate read from the target, which the preview shows instead of blanks.
	Table *reviewTableMetadata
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
	ApplyDDL(context.Context, sqlparse.ParsedStatement, reviewRuleConfig) (ddlStandardFindings, *reviewTableMetadata, error)
	ValidateDML(context.Context, sqlparse.ParsedStatement) error
	Close()
}

type mysqlProspectiveWorkspaceFactory interface {
	Create(context.Context, uint64, string, []changePlanReviewStatement) (mysqlProspectiveWorkspace, error)
}

func runMySQLProspectiveReview(ctx context.Context, statements []changePlanReviewStatement, plans []changePlanStatementReviewPlan, factory mysqlProspectiveWorkspaceFactory, rules reviewRuleConfig) ([]changePlanProspectiveResult, error) {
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
		var findings ddlStandardFindings
		var table *reviewTableMetadata
		if isChangePlanDML(input.Statement.Kind) {
			err = workspace.ValidateDML(ctx, input.Statement)
		} else {
			findings, table, err = workspace.ApplyDDL(ctx, input.Statement, rules)
		}
		if err != nil {
			return nil, &changePlanProspectiveError{StatementIndex: index, Err: err}
		}
		confidence := changePlanScanRowsNA
		if isChangePlanDML(input.Statement.Kind) {
			confidence = changePlanScanRowsUntrusted
		}
		results = append(results, changePlanProspectiveResult{Status: changePlanProspectiveValidated, ScanRowsConfidence: confidence, Findings: findings, Table: table})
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
	shadowSession, shadowCleanup, err := cloneMySQLDatabaseTablesToShadow(ctx, readonlyDB, metaDB, database, cloneTables, nil, true, &mysqlShadowValidationTimings{})
	if err != nil {
		readonlyCleanup()
		return nil, err
	}
	return &ticketMySQLProspectiveWorkspace{handler: f.handler, connectionID: connectionID, readonlyDB: readonlyDB, shadowSession: shadowSession, cleanup: func() { shadowCleanup(); readonlyCleanup() }}, nil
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
	handler       *TicketHandler
	connectionID  uint64
	readonlyDB    *sql.DB
	shadowSession *mysqlShadowSession
	cleanup       func()
}

// ApplyDDL and ValidateDML resolve each table to the shadow of the database it names; unqualified
// tables belong to the block's database. Both run on the session with that database's shadow as
// default, matching how the block executes for real.
// Table DDL runs through the same executeMySQLShadowTableDDL as ordinary DDL tickets, so the algorithm and
// index rules apply to Change Plan items too; only the shadow state differs (it accumulates across blocks).
func (w *ticketMySQLProspectiveWorkspace) ApplyDDL(ctx context.Context, statement sqlparse.ParsedStatement, rules reviewRuleConfig) (ddlStandardFindings, *reviewTableMetadata, error) {
	var findings ddlStandardFindings
	session := w.shadowSession
	if !isMySQLTableScopedDDL(statement) {
		rewritten, _, _, err := rewriteMySQLDDLForShadow(statement, session.database)
		if err != nil {
			return findings, nil, err
		}
		if err := session.use(ctx, session.database); err != nil {
			return findings, nil, err
		}
		return findings, nil, session.exec(ctx, rewritten)
	}
	// Capture the real target and its metadata before the rewrite points the AST at the shadow schema.
	var sourceTable reviewTableTarget
	if targets := mysqlReviewTableTargets(statement, session.sourceDatabase); len(targets) > 0 {
		sourceTable = targets[0]
	}
	var metadata *reviewTableMetadata
	handler := w.handler
	if handler == nil {
		handler = &TicketHandler{}
	}
	if tables := handler.loadReviewTableMetadata(ctx, w.connectionID, sqlparse.DialectMySQL, []sqlparse.ParsedStatement{statement}, session.sourceDatabase)[statement.Seq]; len(tables) > 0 {
		metadata = &tables[0]
	}
	rewritten, err := rewriteMySQLTableDDLForSession(ctx, statement, session.sourceDatabase, session)
	if err != nil {
		return findings, nil, err
	}
	if err := session.use(ctx, session.database); err != nil {
		return findings, nil, err
	}
	err = handler.executeMySQLShadowTableDDL(ctx, w.readonlyDB, session, statement, rewritten, sourceTable, metadata, rules, &findings)
	return findings, metadata, err
}

func (w *ticketMySQLProspectiveWorkspace) ValidateDML(ctx context.Context, statement sqlparse.ParsedStatement) error {
	session := w.shadowSession
	rewritten, err := rewriteMySQLDMLForSession(ctx, statement, session.sourceDatabase, session)
	if err != nil {
		return err
	}
	if err := session.use(ctx, session.database); err != nil {
		return err
	}
	return session.explain(ctx, rewritten)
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

// mysqlShadowNameCollector gathers the physical table names of a DML statement (CTE names are not
// tables) and the columns written as db.table.column, whose database must follow the table.
type mysqlShadowNameCollector struct {
	cteNames map[string]struct{}
	tables   []*tidbast.TableName
	columns  []*tidbast.ColumnName
}

func (v *mysqlShadowNameCollector) Enter(node tidbast.Node) (tidbast.Node, bool) {
	switch name := node.(type) {
	case *tidbast.TableName:
		if name.Schema.O == "" {
			if _, isCTE := v.cteNames[strings.ToLower(name.Name.O)]; isCTE {
				return node, false
			}
		}
		v.tables = append(v.tables, name)
	case *tidbast.ColumnName:
		if name.Schema.O != "" {
			v.columns = append(v.columns, name)
		}
	}
	return node, false
}
func (v *mysqlShadowNameCollector) Leave(node tidbast.Node) (tidbast.Node, bool) { return node, true }

func rewriteMySQLDMLForSession(ctx context.Context, statement sqlparse.ParsedStatement, selectedDatabase string, session *mysqlShadowSession) (string, error) {
	node, ok := statement.AST.(tidbast.StmtNode)
	if !ok || node == nil || !isChangePlanDML(statement.Kind) {
		return "", fmt.Errorf("mysql dml AST is unavailable")
	}
	cteNames := make(mysqlCTENameCollector)
	node.Accept(cteNames)
	collector := &mysqlShadowNameCollector{cteNames: cteNames}
	node.Accept(collector)
	if err := pointMySQLTablesAtShadow(ctx, collector.tables, collector.columns, selectedDatabase, session); err != nil {
		return "", err
	}
	rewritten := restoreMySQLNode(node)
	if rewritten == "" {
		return "", fmt.Errorf("rewrite MySQL DML for shadow failed")
	}
	return rewritten, nil
}
