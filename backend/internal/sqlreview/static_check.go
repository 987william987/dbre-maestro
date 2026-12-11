package sqlreview

import (
	"fmt"
	"strings"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
	pg_query "github.com/pganalyze/pg_query_go/v6"
	tidbparser "github.com/pingcap/tidb/pkg/parser"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

var mysqlReservedWords = func() map[string]struct{} {
	words := make(map[string]struct{})
	for _, keyword := range tidbparser.Keywords {
		if keyword.Reserved {
			words[keyword.Word] = struct{}{}
		}
	}
	return words
}()

var statementRootKeywords = map[string]struct{}{
	"ALTER":    {},
	"CREATE":   {},
	"DELETE":   {},
	"DROP":     {},
	"INSERT":   {},
	"MERGE":    {},
	"REPLACE":  {},
	"TRUNCATE": {},
	"UPDATE":   {},
}

// CheckDMLNoWhere returns an error if an UPDATE or DELETE statement lacks a WHERE clause.
// This is a string-heuristic check; DDL and other statement types are skipped.
func CheckDMLNoWhere(sqlStr string) error {
	upper := strings.ToUpper(strings.TrimSpace(sqlStr))
	if !strings.HasPrefix(upper, "UPDATE") && !strings.HasPrefix(upper, "DELETE") {
		return nil
	}
	// Accept both " WHERE " and trailing "WHERE" (unlikely but safe)
	if strings.Contains(upper, " WHERE ") || strings.HasSuffix(upper, " WHERE") {
		return nil
	}
	return issueErr("dml_no_where", "UPDATE/DELETE 缺少 WHERE 條件", nil)
}

// CheckDDLTableComment returns an error if a CREATE TABLE statement lacks a COMMENT clause.
func CheckDDLTableComment(sqlStr string) error {
	upper := strings.ToUpper(strings.TrimSpace(sqlStr))
	if !strings.Contains(upper, "CREATE") || !strings.Contains(upper, "TABLE") {
		return nil
	}
	if strings.Contains(upper, "COMMENT") {
		return nil
	}
	return issueErr("ddl_no_comment", "CREATE TABLE 缺少表備注 (COMMENT)", nil)
}

// CheckRequireUTF8MB4 returns an error if a CREATE TABLE statement does not
// specify utf8mb4 as the character set.
func CheckRequireUTF8MB4(sqlStr string) error {
	upper := strings.ToUpper(strings.TrimSpace(sqlStr))
	isTable := strings.Contains(upper, "CREATE") && strings.Contains(upper, "TABLE")
	if !isTable {
		return nil
	}
	if strings.Contains(upper, "UTF8MB4") {
		return nil
	}
	return issueErr("require_utf8mb4", "CREATE TABLE 必須使用 utf8mb4 字符集", nil)
}

// CheckLikelyMissingStatementDelimiter detects multiple top-level statement roots
// inside a single SQL fragment. This usually means a missing semicolon caused
// multiple statements to be concatenated together.
func CheckLikelyMissingStatementDelimiter(sqlStr string) error {
	roots := collectTopLevelStatementRoots(sqlStr)
	if len(roots) <= 1 {
		return nil
	}
	return issueErr("missing_statement_delimiter", "疑似缺少分號，單一語句內檢測到多個頂層指令: "+strings.Join(roots, ", "), map[string]any{"roots": strings.Join(roots, ", ")})
}

// RunStaticChecks runs all enabled static rules against a single SQL statement.
// ruleMap contains the enabled SQL review rule names.
func RunStaticChecks(sqlStr string, ruleMap map[string]bool) []Issue {
	var issues []Issue
	if ruleMap["dml_no_where"] {
		if err := CheckDMLNoWhere(sqlStr); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["ddl_no_comment"] {
		if err := CheckDDLTableComment(sqlStr); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_utf8mb4"] {
		if err := CheckRequireUTF8MB4(sqlStr); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_innodb"] && isCreateTableSQL(sqlStr) && !strings.Contains(strings.ToUpper(sqlStr), "ENGINE") {
		issues = append(issues, newIssue("require_innodb", "CREATE TABLE 必須使用 InnoDB 儲存引擎", nil))
	}
	if ruleMap["require_primary_key"] && isCreateTableSQL(sqlStr) && !strings.Contains(strings.ToUpper(sqlStr), "PRIMARY KEY") {
		issues = append(issues, newIssue("require_primary_key", "CREATE TABLE 必須包含主鍵", nil))
	}
	if ruleMap["prohibit_foreign_key"] && strings.Contains(strings.ToUpper(sqlStr), "FOREIGN KEY") {
		issues = append(issues, newIssue("prohibit_foreign_key", "禁止使用外鍵約束，請由應用層維護一致性", nil))
	}
	objectTypes := map[string]string{
		"prohibit_trigger": "TRIGGER", "prohibit_stored_function": "FUNCTION", "prohibit_event": "EVENT",
	}
	if rule := UnsupportedMySQLObjectRule(sqlStr); rule != "" && ruleMap[rule] {
		issues = append(issues, prohibitedObjectIssue(objectTypes[rule]))
	}
	return issues
}

func prohibitedObjectIssue(object string) Issue {
	return newIssue("prohibit_mysql_object", "禁止建立 MySQL "+object, map[string]any{"object": object})
}

func leadingSQLKeywords(sqlStr string, limit int) string {
	cleaned := stripSQLCommentsAndLiterals(sqlStr)
	fields := strings.Fields(strings.ToUpper(cleaned))
	if len(fields) > limit {
		fields = fields[:limit]
	}
	return strings.Join(fields, " ")
}

// UnsupportedMySQLObjectRule identifies MySQL object types that the TiDB parser
// does not parse but that can still be handled by SQL review policy checks.
func UnsupportedMySQLObjectRule(sqlStr string) string {
	switch leadingSQLKeywords(sqlStr, 2) {
	case "CREATE TRIGGER":
		return "prohibit_trigger"
	case "CREATE FUNCTION":
		return "prohibit_stored_function"
	case "CREATE EVENT":
		return "prohibit_event"
	default:
		return ""
	}
}

func stripSQLCommentsAndLiterals(sqlStr string) string {
	var result strings.Builder
	quote := byte(0)
	lineComment, blockComment := false, false
	for i := 0; i < len(sqlStr); i++ {
		ch := sqlStr[i]
		next := byte(0)
		if i+1 < len(sqlStr) {
			next = sqlStr[i+1]
		}
		switch {
		case lineComment:
			if ch == '\n' {
				lineComment = false
				result.WriteByte(' ')
			}
		case blockComment:
			if ch == '*' && next == '/' {
				blockComment = false
				i++
				result.WriteByte(' ')
			}
		case quote != 0:
			if ch == quote && (i == 0 || sqlStr[i-1] != '\\') {
				quote = 0
			}
			result.WriteByte(' ')
		case ch == '-' && next == '-':
			lineComment = true
			i++
		case ch == '#':
			lineComment = true
		case ch == '/' && next == '*':
			blockComment = true
			i++
		case ch == '\'' || ch == '"':
			quote = ch
			result.WriteByte(' ')
		default:
			result.WriteByte(ch)
		}
	}
	return result.String()
}

func isCreateTableSQL(sqlStr string) bool {
	upper := strings.ToUpper(strings.TrimSpace(sqlStr))
	return strings.HasPrefix(upper, "CREATE TABLE") || strings.HasPrefix(upper, "CREATE TEMPORARY TABLE")
}

func RunStaticChecksParsed(stmt sqlparse.ParsedStatement, ruleMap map[string]bool) []Issue {
	if stmt.AST == nil {
		return RunStaticChecks(stmt.RawSQL, ruleMap)
	}

	switch astNode := stmt.AST.(type) {
	case tidbast.StmtNode:
		return runMySQLStaticChecks(stmt, astNode, ruleMap)
	case *pg_query.Node:
		return runPostgresStaticChecks(astNode, ruleMap)
	default:
		return RunStaticChecks(stmt.RawSQL, ruleMap)
	}
}

func runMySQLStaticChecks(stmt sqlparse.ParsedStatement, astNode tidbast.StmtNode, ruleMap map[string]bool) []Issue {
	var issues []Issue
	if ruleMap["dml_no_where"] {
		if err := checkDMLNoWhereAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["ddl_no_comment"] {
		if err := checkDDLTableCommentAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_utf8mb4"] {
		if err := checkRequireUTF8MB4AST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_innodb"] {
		if err := checkRequireInnoDBAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_primary_key"] {
		if err := checkRequirePrimaryKeyAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["prohibit_foreign_key"] {
		if err := checkProhibitForeignKeyAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["prohibit_stored_procedure"] {
		if _, ok := astNode.(*tidbast.ProcedureInfo); ok {
			issues = append(issues, prohibitedObjectIssue("STORED PROCEDURE"))
		}
	}
	if ruleMap["prohibit_view"] {
		if _, ok := astNode.(*tidbast.CreateViewStmt); ok {
			issues = append(issues, prohibitedObjectIssue("VIEW"))
		}
	}
	if ruleMap["prohibit_reserved_column_name"] {
		if err := checkProhibitReservedColumnNameAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if len(issues) == 0 && stmt.RawSQL != "" {
		return issues
	}
	return issues
}

func runPostgresStaticChecks(astNode *pg_query.Node, ruleMap map[string]bool) []Issue {
	var issues []Issue
	if ruleMap["dml_no_where"] {
		if err := checkDMLNoWherePostgresAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["ddl_no_comment"] {
		if err := checkDDLTableCommentPostgresAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	if ruleMap["require_utf8mb4"] {
		if err := checkRequireUTF8MB4PostgresAST(astNode); err != nil {
			issues = append(issues, IssueFromError(err))
		}
	}
	return issues
}

func checkDMLNoWhereAST(stmt tidbast.StmtNode) error {
	switch s := stmt.(type) {
	case *tidbast.UpdateStmt:
		if s.Where == nil {
			return issueErr("dml_no_where", "UPDATE/DELETE 缺少 WHERE 條件", nil)
		}
	case *tidbast.DeleteStmt:
		if s.Where == nil {
			return issueErr("dml_no_where", "UPDATE/DELETE 缺少 WHERE 條件", nil)
		}
	}
	return nil
}

// checkDMLNoWherePostgresAST reports an UPDATE or DELETE without WHERE, also when it sits in a WITH clause:
// WITH gone AS (DELETE FROM users RETURNING 1) SELECT count(*) FROM gone deletes every row although the
// statement reads as a SELECT. PostgreSQL DML has no EXPLAIN row check and no rollback statements, so this
// rule is the main guard. MERGE is not checked: it always carries an ON condition that limits the rows.
func checkDMLNoWherePostgresAST(node *pg_query.Node) error {
	if postgresUnboundedModification(node) {
		return issueErr("dml_no_where", "UPDATE/DELETE 缺少 WHERE 條件", nil)
	}
	return nil
}

func postgresUnboundedModification(node *pg_query.Node) bool {
	if node == nil {
		return false
	}
	var with *pg_query.WithClause
	switch {
	case node.GetUpdateStmt() != nil:
		if node.GetUpdateStmt().WhereClause == nil {
			return true
		}
		with = node.GetUpdateStmt().GetWithClause()
	case node.GetDeleteStmt() != nil:
		if node.GetDeleteStmt().WhereClause == nil {
			return true
		}
		with = node.GetDeleteStmt().GetWithClause()
	case node.GetInsertStmt() != nil:
		with = node.GetInsertStmt().GetWithClause()
	case node.GetSelectStmt() != nil:
		with = node.GetSelectStmt().GetWithClause()
	case node.GetMergeStmt() != nil:
		with = node.GetMergeStmt().GetWithClause()
	}
	for _, cte := range with.GetCtes() {
		if postgresUnboundedModification(cte.GetCommonTableExpr().GetCtequery()) {
			return true
		}
	}
	return false
}

func checkDDLTableCommentAST(stmt tidbast.StmtNode) error {
	createStmt, ok := stmt.(*tidbast.CreateTableStmt)
	if !ok {
		return nil
	}
	for _, option := range createStmt.Options {
		if option != nil && option.Tp == tidbast.TableOptionComment && strings.TrimSpace(option.StrValue) != "" {
			return nil
		}
	}
	return issueErr("ddl_no_comment", "CREATE TABLE 缺少表備注 (COMMENT)", nil)
}

func checkDDLTableCommentPostgresAST(_ *pg_query.Node) error {
	// PostgreSQL table comments are expressed via separate COMMENT ON statements
	// rather than inline CREATE/ALTER TABLE options, so this MySQL-specific rule
	// is treated as not applicable for PostgreSQL.
	return nil
}

func checkRequireUTF8MB4AST(stmt tidbast.StmtNode) error {
	switch s := stmt.(type) {
	case *tidbast.CreateTableStmt:
		if hasUTF8MB4Option(s.Options) {
			return nil
		}
		return issueErr("require_utf8mb4", "CREATE TABLE 必須使用 utf8mb4 字符集", nil)
	default:
		return nil
	}
}

func checkRequireUTF8MB4PostgresAST(_ *pg_query.Node) error {
	// PostgreSQL does not support per-table utf8mb4 charset declarations.
	return nil
}

func checkRequireInnoDBAST(stmt tidbast.StmtNode) error {
	createStmt, ok := stmt.(*tidbast.CreateTableStmt)
	if !ok {
		return nil
	}
	for _, option := range createStmt.Options {
		if option != nil && option.Tp == tidbast.TableOptionEngine && strings.EqualFold(option.StrValue, "InnoDB") {
			return nil
		}
	}
	return issueErr("require_innodb", "CREATE TABLE 必須使用 InnoDB 儲存引擎", nil)
}

func checkRequirePrimaryKeyAST(stmt tidbast.StmtNode) error {
	createStmt, ok := stmt.(*tidbast.CreateTableStmt)
	if !ok {
		return nil
	}
	for _, constraint := range createStmt.Constraints {
		if constraint != nil && constraint.Tp == tidbast.ConstraintPrimaryKey {
			return nil
		}
	}
	for _, column := range createStmt.Cols {
		for _, option := range column.Options {
			if option != nil && option.Tp == tidbast.ColumnOptionPrimaryKey {
				return nil
			}
		}
	}
	return issueErr("require_primary_key", "CREATE TABLE 必須包含主鍵", nil)
}

func checkProhibitForeignKeyAST(stmt tidbast.StmtNode) error {
	createStmt, ok := stmt.(*tidbast.CreateTableStmt)
	if !ok {
		return nil
	}
	for _, constraint := range createStmt.Constraints {
		if constraint != nil && constraint.Tp == tidbast.ConstraintForeignKey {
			return issueErr("prohibit_foreign_key", "禁止使用外鍵約束，請由應用層維護一致性", nil)
		}
	}
	return nil
}

func checkProhibitReservedColumnNameAST(stmt tidbast.StmtNode) error {
	createStmt, ok := stmt.(*tidbast.CreateTableStmt)
	if !ok {
		return nil
	}
	for _, column := range createStmt.Cols {
		name := strings.ToUpper(column.Name.Name.O)
		if _, reserved := mysqlReservedWords[name]; reserved {
			return issueErr("prohibit_reserved_column_name", fmt.Sprintf("禁止使用 MySQL 保留字 %q 作為欄位名稱", column.Name.Name.O), map[string]any{"column": column.Name.Name.O})
		}
	}
	return nil
}

func hasUTF8MB4Option(options []*tidbast.TableOption) bool {
	for _, option := range options {
		if option == nil {
			continue
		}
		switch option.Tp {
		case tidbast.TableOptionCharset, tidbast.TableOptionCollate:
			if strings.Contains(strings.ToUpper(option.StrValue), "UTF8MB4") {
				return true
			}
		}
	}
	return false
}

func collectTopLevelStatementRoots(sqlStr string) []string {
	roots := make([]string, 0, 2)
	var token strings.Builder
	depth := 0
	quote := byte(0)
	inLineComment := false
	inBlockComment := false

	flushToken := func() {
		if token.Len() == 0 || depth != 0 {
			token.Reset()
			return
		}
		word := strings.ToUpper(token.String())
		token.Reset()
		if _, ok := statementRootKeywords[word]; !ok {
			return
		}
		roots = append(roots, word)
	}

	for i := 0; i < len(sqlStr); i++ {
		ch := sqlStr[i]
		next := byte(0)
		if i+1 < len(sqlStr) {
			next = sqlStr[i+1]
		}

		switch {
		case inLineComment:
			if ch == '\n' {
				inLineComment = false
			}
			continue
		case inBlockComment:
			if ch == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		case quote != 0:
			if ch == quote {
				escaped := i > 0 && sqlStr[i-1] == '\\'
				if !escaped {
					quote = 0
				}
			}
			continue
		case ch == '-' && next == '-':
			flushToken()
			inLineComment = true
			i++
			continue
		case ch == '#':
			flushToken()
			inLineComment = true
			continue
		case ch == '/' && next == '*':
			flushToken()
			inBlockComment = true
			i++
			continue
		case ch == '\'' || ch == '"' || ch == '`':
			flushToken()
			quote = ch
			continue
		case ch == '(':
			flushToken()
			depth++
			continue
		case ch == ')':
			flushToken()
			if depth > 0 {
				depth--
			}
			continue
		}

		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_' {
			token.WriteByte(ch)
			continue
		}
		flushToken()
	}

	flushToken()
	return roots
}
