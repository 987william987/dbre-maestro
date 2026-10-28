package dataarchive

import (
	"fmt"
	"strings"

	tidbparser "github.com/pingcap/tidb/pkg/parser"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
	tidbformat "github.com/pingcap/tidb/pkg/parser/format"
	_ "github.com/pingcap/tidb/pkg/parser/test_driver"
)

const maxWhereBytes = 4096

// Stable error codes returned to the API for rejected WHERE conditions.
const (
	WhereEmpty             = "where_empty"
	WhereTooLong           = "where_too_long"
	WhereComment           = "where_comment"
	WhereSyntax            = "where_syntax"
	WhereExtraClause       = "where_extra_clause"
	WhereNoColumn          = "where_no_column"
	WhereUnknownColumn     = "where_unknown_column"
	WhereForeignTable      = "where_foreign_table"
	WhereSubquery          = "where_subquery"
	WhereAggregate         = "where_aggregate"
	WhereVariable          = "where_variable"
	WhereForbiddenFunction = "where_forbidden_function"
)

type ValidationError struct {
	Code    string
	Message string
}

func (e *ValidationError) Error() string { return e.Code + ": " + e.Message }

func whereError(code, format string, args ...any) error {
	return &ValidationError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Functions that block, sleep, take locks or read server files have no place
// in a row filter that pt-archiver re-evaluates for every batch.
var forbiddenWhereFunctions = map[string]struct{}{
	"sleep": {}, "benchmark": {}, "get_lock": {}, "release_lock": {}, "release_all_locks": {},
	"is_free_lock": {}, "is_used_lock": {}, "load_file": {}, "master_pos_wait": {}, "source_pos_wait": {},
	"wait_for_executed_gtid_set": {}, "wait_until_sql_thread_after_gtids": {},
}

// NormalizeWhere validates a user-supplied archive condition against the source
// table and returns the AST-restored condition. The returned text is what gets
// stored and handed to pt-archiver, so what was validated is exactly what runs:
// pt-archiver splices the condition into its own SQL as `WHERE (<expr>)`.
//
// columns holds the source table's column names (any case).
func NormalizeWhere(expr, table string, columns []string) (string, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return "", whereError(WhereEmpty, "condition is required")
	}
	if len(expr) > maxWhereBytes {
		return "", whereError(WhereTooLong, "condition exceeds %d bytes", maxWhereBytes)
	}
	if containsSQLComment(expr) {
		return "", whereError(WhereComment, "comments are not allowed")
	}
	wrapped := "SELECT 1 FROM `" + strings.ReplaceAll(table, "`", "``") + "` WHERE (" + expr + ")"
	stmts, _, err := tidbparser.New().Parse(wrapped, "", "")
	if err != nil {
		return "", whereError(WhereSyntax, "condition is not valid SQL")
	}
	if len(stmts) != 1 {
		return "", whereError(WhereExtraClause, "condition must not contain extra statements")
	}
	sel, ok := stmts[0].(*tidbast.SelectStmt)
	// A condition like `a) ORDER BY id LIMIT (1` still parses once wrapped; only a
	// bare WHERE is acceptable.
	if !ok || sel.Where == nil || sel.GroupBy != nil || sel.Having != nil || sel.OrderBy != nil || sel.Limit != nil ||
		sel.WindowSpecs != nil || sel.LockInfo != nil || sel.With != nil || sel.Distinct || len(sel.Fields.Fields) != 1 {
		return "", whereError(WhereExtraClause, "condition must be a plain WHERE expression")
	}

	known := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		known[strings.ToLower(column)] = struct{}{}
	}
	checker := &whereChecker{table: strings.ToLower(table), columns: known}
	sel.Where.Accept(checker)
	if checker.err != nil {
		return "", checker.err
	}
	if !checker.sawColumn {
		return "", whereError(WhereNoColumn, "condition must reference at least one column of %s", table)
	}

	// Drop the parentheses added by the wrapper; pt-archiver adds its own.
	condition := sel.Where
	if paren, ok := condition.(*tidbast.ParenthesesExpr); ok {
		condition = paren.Expr
	}
	var sb strings.Builder
	if err := condition.Restore(tidbformat.NewRestoreCtx(tidbformat.DefaultRestoreFlags, &sb)); err != nil {
		return "", whereError(WhereSyntax, "condition cannot be normalized")
	}
	return sb.String(), nil
}

type whereChecker struct {
	table     string
	columns   map[string]struct{}
	sawColumn bool
	err       error
}

func (c *whereChecker) Enter(node tidbast.Node) (tidbast.Node, bool) {
	if c.err != nil {
		return node, true
	}
	switch n := node.(type) {
	case *tidbast.SubqueryExpr, *tidbast.ExistsSubqueryExpr, *tidbast.CompareSubqueryExpr:
		c.err = whereError(WhereSubquery, "subqueries are not allowed")
	case *tidbast.AggregateFuncExpr, *tidbast.WindowFuncExpr:
		c.err = whereError(WhereAggregate, "aggregate and window functions are not allowed")
	case *tidbast.VariableExpr, tidbast.ParamMarkerExpr:
		c.err = whereError(WhereVariable, "variables and placeholders are not allowed")
	case *tidbast.FuncCallExpr:
		if _, forbidden := forbiddenWhereFunctions[n.FnName.L]; forbidden {
			c.err = whereError(WhereForbiddenFunction, "function %s is not allowed", n.FnName.O)
		}
	case *tidbast.ColumnName:
		if n.Table.L != "" && n.Table.L != c.table {
			c.err = whereError(WhereForeignTable, "column %s.%s does not belong to %s", n.Table.O, n.Name.O, c.table)
			break
		}
		if n.Schema.L != "" {
			c.err = whereError(WhereForeignTable, "schema-qualified column %s is not allowed", n.Name.O)
			break
		}
		if _, ok := c.columns[n.Name.L]; !ok {
			c.err = whereError(WhereUnknownColumn, "column %s does not exist in %s", n.Name.O, c.table)
			break
		}
		c.sawColumn = true
	}
	return node, c.err != nil
}

func (c *whereChecker) Leave(node tidbast.Node) (tidbast.Node, bool) { return node, c.err == nil }

// containsSQLComment reports a comment start (--, #, /*) outside quoted text.
// Comments are rejected so the stored condition reads exactly as it runs,
// including MySQL executable comments (/*! ... */) that the parser would honour.
func containsSQLComment(s string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && quote != '`' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch {
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
		case ch == '#':
			return true
		case ch == '-' && i+1 < len(s) && s[i+1] == '-':
			return true
		case ch == '/' && i+1 < len(s) && s[i+1] == '*':
			return true
		}
	}
	return false
}
