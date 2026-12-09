package handler

import (
	"fmt"
	"strings"

	tidbast "github.com/pingcap/tidb/pkg/parser/ast"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

type changePlanReviewMode string

const (
	changePlanReviewReal        changePlanReviewMode = "real"
	changePlanReviewProspective changePlanReviewMode = "prospective"
	changePlanReviewBlocked     changePlanReviewMode = "blocked"
)

type changePlanScanRowsConfidence string

const (
	changePlanScanRowsTrusted   changePlanScanRowsConfidence = "trusted"
	changePlanScanRowsUntrusted changePlanScanRowsConfidence = "untrusted"
	changePlanScanRowsNA        changePlanScanRowsConfidence = "not_applicable"
)

type changePlanReviewStatement struct {
	ConnectionID uint64
	DatabaseName string
	Statement    sqlparse.ParsedStatement
}

type changePlanStatementReviewPlan struct {
	Mode               changePlanReviewMode
	ScanRowsConfidence changePlanScanRowsConfidence
	ReasonCode         string
	Dependencies       []reviewTableTarget
}

type changePlanObjectState string

const (
	changePlanObjectChanged changePlanObjectState = "changed"
	changePlanObjectDropped changePlanObjectState = "dropped"
)

// analyzeMySQLChangePlanReview is a pure ordered-state analysis. Later gates
// use its result to choose the real or prospective review executor.
func analyzeMySQLChangePlanReview(statements []changePlanReviewStatement) ([]changePlanStatementReviewPlan, error) {
	states := make(map[string]changePlanObjectState)
	result := make([]changePlanStatementReviewPlan, 0, len(statements))
	for _, input := range statements {
		plan, err := classifyMySQLChangePlanStatement(input, states)
		if err != nil {
			return nil, err
		}
		result = append(result, plan)
		if plan.Mode != changePlanReviewBlocked {
			applyMySQLChangePlanMutation(input, states)
		}
	}
	return result, nil
}

func classifyMySQLChangePlanStatement(input changePlanReviewStatement, states map[string]changePlanObjectState) (changePlanStatementReviewPlan, error) {
	statement := input.Statement
	if !isChangePlanDML(statement.Kind) {
		if !isChangePlanDDL(statement.Kind) {
			return changePlanStatementReviewPlan{}, fmt.Errorf("unsupported MySQL statement %d", statement.Seq)
		}
		// Each block targets one database; work on another database belongs in its own block, as for DML.
		if mysqlDDLNamesOtherDatabase(statement, input.DatabaseName) {
			return changePlanStatementReviewPlan{Mode: changePlanReviewBlocked, ScanRowsConfidence: changePlanScanRowsNA, ReasonCode: "cross_database_dependency_unsupported"}, nil
		}
		return changePlanStatementReviewPlan{Mode: changePlanReviewProspective, ScanRowsConfidence: changePlanScanRowsNA, ReasonCode: "ddl_changes_prospective_state"}, nil
	}

	dependencies := collectMySQLStatementDependencies(statement, input.DatabaseName)
	if len(dependencies) == 0 {
		return changePlanStatementReviewPlan{}, fmt.Errorf("cannot determine MySQL dependencies for statement %d", statement.Seq)
	}
	plan := changePlanStatementReviewPlan{Mode: changePlanReviewReal, ScanRowsConfidence: changePlanScanRowsTrusted, ReasonCode: "real_schema_representative", Dependencies: dependencies}
	for _, dependency := range dependencies {
		if !strings.EqualFold(dependency.database, input.DatabaseName) {
			plan.Mode = changePlanReviewBlocked
			plan.ScanRowsConfidence = changePlanScanRowsNA
			plan.ReasonCode = "cross_database_dependency_unsupported"
			return plan, nil
		}
		switch states[changePlanObjectKey(input.ConnectionID, dependency)] {
		case changePlanObjectDropped:
			plan.Mode = changePlanReviewBlocked
			plan.ScanRowsConfidence = changePlanScanRowsNA
			plan.ReasonCode = "referenced_object_dropped"
			return plan, nil
		case changePlanObjectChanged:
			plan.Mode = changePlanReviewProspective
			plan.ScanRowsConfidence = changePlanScanRowsUntrusted
			plan.ReasonCode = "upstream_object_changed"
		}
	}
	return plan, nil
}

func applyMySQLChangePlanMutation(input changePlanReviewStatement, states map[string]changePlanObjectState) {
	set := func(table *tidbast.TableName, state changePlanObjectState) {
		if target := mysqlReviewTargetForTable(table, input.DatabaseName); target != nil {
			states[changePlanObjectKey(input.ConnectionID, *target)] = state
		}
	}
	switch node := input.Statement.AST.(type) {
	case *tidbast.CreateTableStmt:
		set(node.Table, changePlanObjectChanged)
	case *tidbast.AlterTableStmt:
		set(node.Table, changePlanObjectChanged)
	case *tidbast.TruncateTableStmt:
		set(node.Table, changePlanObjectChanged)
	case *tidbast.DropTableStmt:
		for _, table := range node.Tables {
			set(table, changePlanObjectDropped)
		}
	case *tidbast.RenameTableStmt:
		for _, pair := range node.TableToTables {
			if pair != nil {
				set(pair.OldTable, changePlanObjectDropped)
				set(pair.NewTable, changePlanObjectChanged)
			}
		}
	}
}

// mysqlDDLNamesOtherDatabase reports whether a table-scoped DDL changes or references (LIKE source,
// foreign key parent) a table qualified with a database other than the block's.
func mysqlDDLNamesOtherDatabase(statement sqlparse.ParsedStatement, database string) bool {
	node, ok := statement.AST.(tidbast.StmtNode)
	if !ok || node == nil {
		return false
	}
	for _, table := range append(mysqlDDLShadowTargetTables(node), mysqlDDLShadowReferenceTables(node)...) {
		if table != nil && table.Schema.O != "" && !strings.EqualFold(table.Schema.O, database) {
			return true
		}
	}
	return false
}

func isChangePlanDML(kind sqlparse.StatementKind) bool {
	return kind == sqlparse.StatementKindInsert || kind == sqlparse.StatementKindUpdate || kind == sqlparse.StatementKindDelete || kind == sqlparse.StatementKindMerge
}

func isChangePlanDDL(kind sqlparse.StatementKind) bool {
	return kind == sqlparse.StatementKindCreate || kind == sqlparse.StatementKindAlter || kind == sqlparse.StatementKindDrop || kind == sqlparse.StatementKindTruncate
}

func changePlanObjectKey(connectionID uint64, table reviewTableTarget) string {
	return fmt.Sprintf("%d\x00%s\x00%s", connectionID, strings.ToLower(table.database), strings.ToLower(table.table))
}

type mysqlDependencyCollector struct {
	database string
	cteNames map[string]struct{}
	tables   []reviewTableTarget
}

func (v *mysqlDependencyCollector) Enter(node tidbast.Node) (tidbast.Node, bool) {
	switch typed := node.(type) {
	case *tidbast.CommonTableExpression:
		v.cteNames[strings.ToLower(typed.Name.O)] = struct{}{}
	case *tidbast.TableName:
		if typed.Schema.O == "" {
			if _, isCTE := v.cteNames[strings.ToLower(typed.Name.O)]; isCTE {
				return node, false
			}
		}
		if target := mysqlReviewTargetForTable(typed, v.database); target != nil {
			v.tables = append(v.tables, *target)
		}
	}
	return node, false
}

func (v *mysqlDependencyCollector) Leave(node tidbast.Node) (tidbast.Node, bool) { return node, true }

func collectMySQLStatementDependencies(statement sqlparse.ParsedStatement, database string) []reviewTableTarget {
	node, ok := statement.AST.(tidbast.Node)
	if !ok || node == nil {
		return nil
	}
	collector := &mysqlDependencyCollector{database: database, cteNames: make(map[string]struct{})}
	node.Accept(collector)
	return dedupeReviewTableTargets(collector.tables)
}
