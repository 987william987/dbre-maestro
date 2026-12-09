package sqlparse

import (
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
)

func parsePostgres(sql string) (*ParseResult, error) {
	rawStatements, err := pg_query.SplitWithParser(sql, true)
	if err != nil {
		return nil, &SyntaxError{StatementSeq: estimateStatementSeq(sql), Message: err.Error()}
	}

	result := &ParseResult{Statements: make([]ParsedStatement, 0, len(rawStatements))}
	for index, raw := range rawStatements {
		tree, err := pg_query.Parse(raw)
		if err != nil {
			return nil, &SyntaxError{StatementSeq: index + 1, Message: err.Error()}
		}
		if len(tree.Stmts) == 0 {
			continue
		}

		normalized, err := pg_query.Deparse(tree)
		if err != nil {
			normalized = strings.TrimSpace(raw)
		}
		stmtNode := tree.Stmts[0].Stmt
		result.Statements = append(result.Statements, ParsedStatement{
			Seq:           index + 1,
			RawSQL:        strings.TrimSpace(raw),
			NormalizedSQL: strings.TrimSpace(normalized),
			Kind:          classifyPostgresStatement(stmtNode),
			AST:           stmtNode,
		})
	}
	return result, nil
}

// classifyPostgresStatement maps a PostgreSQL statement to the kind tickets are checked against.
//
// DDL is an explicit list of statements that define, change or remove schema objects (tables, indexes,
// views, sequences, types, functions, triggers, policies, extensions, schemas, comments), plus REINDEX and
// REFRESH MATERIALIZED VIEW, which repair or rebuild such objects. Everything else stays unknown and is
// refused by tickets: roles and privileges (GRANT, CREATE ROLE...), databases and tablespaces, server
// settings (SET, ALTER SYSTEM), maintenance (VACUUM, ANALYZE, CLUSTER), procedural code (DO, CALL), COPY
// and transaction control. A list, not a name pattern, so a new statement type is refused until it is
// looked at.
func classifyPostgresStatement(node *pg_query.Node) StatementKind {
	switch {
	case node == nil:
		return StatementKindUnknown
	case node.GetSelectStmt() != nil:
		// WITH gone AS (DELETE ... RETURNING *) SELECT ... changes data although it reads as a SELECT.
		if kind := postgresModifyingCTEKind(node.GetSelectStmt().GetWithClause()); kind != StatementKindUnknown {
			return kind
		}
		return StatementKindSelect
	case node.GetExplainStmt() != nil:
		return StatementKindExplain
	case node.GetInsertStmt() != nil:
		return StatementKindInsert
	case node.GetUpdateStmt() != nil:
		return StatementKindUpdate
	case node.GetDeleteStmt() != nil:
		return StatementKindDelete
	case node.GetMergeStmt() != nil:
		return StatementKindMerge
	case node.GetTruncateStmt() != nil:
		return StatementKindTruncate
	case node.GetDropStmt() != nil:
		// DROP TABLE / INDEX / VIEW / SEQUENCE / TYPE / FUNCTION / TRIGGER / POLICY / SCHEMA / EXTENSION ...
		return StatementKindDrop

	case node.GetCreateStmt() != nil, // CREATE TABLE, including PARTITION OF
		node.GetCreateTableAsStmt() != nil, // CREATE TABLE AS, CREATE MATERIALIZED VIEW
		node.GetIndexStmt() != nil,         // CREATE [UNIQUE] INDEX [CONCURRENTLY]
		node.GetViewStmt() != nil,
		node.GetCreateSeqStmt() != nil,
		node.GetCreateEnumStmt() != nil,
		node.GetCompositeTypeStmt() != nil,
		node.GetCreateRangeStmt() != nil,
		node.GetDefineStmt() != nil, // CREATE TYPE (base), AGGREGATE, OPERATOR, COLLATION, TEXT SEARCH ...
		node.GetCreateDomainStmt() != nil,
		node.GetCreateExtensionStmt() != nil,
		node.GetCreateSchemaStmt() != nil,
		node.GetCreateFunctionStmt() != nil, // CREATE [OR REPLACE] FUNCTION / PROCEDURE
		node.GetCreateTrigStmt() != nil,
		node.GetCreatePolicyStmt() != nil,
		node.GetCreateStatsStmt() != nil,
		node.GetRuleStmt() != nil:
		return StatementKindCreate

	case node.GetAlterTableStmt() != nil, // ALTER TABLE / INDEX / VIEW / SEQUENCE ... SET, ATTACH PARTITION
		node.GetRenameStmt() != nil, // ALTER ... RENAME [COLUMN | CONSTRAINT] ... TO
		node.GetAlterSeqStmt() != nil,
		node.GetAlterEnumStmt() != nil, // ALTER TYPE ... ADD VALUE
		node.GetAlterTypeStmt() != nil,
		node.GetAlterDomainStmt() != nil,
		node.GetAlterFunctionStmt() != nil,
		node.GetAlterObjectSchemaStmt() != nil, // ALTER ... SET SCHEMA
		node.GetAlterOwnerStmt() != nil,
		node.GetAlterExtensionStmt() != nil,
		node.GetAlterExtensionContentsStmt() != nil,
		node.GetAlterPolicyStmt() != nil,
		node.GetAlterStatsStmt() != nil,
		node.GetCommentStmt() != nil,        // COMMENT ON
		node.GetReindexStmt() != nil,        // REINDEX [CONCURRENTLY]: repairs an invalid index
		node.GetRefreshMatViewStmt() != nil: // REFRESH MATERIALIZED VIEW [CONCURRENTLY]
		return StatementKindAlter

	default:
		return StatementKindUnknown
	}
}

// postgresModifyingCTEKind returns the kind of the first data-modifying CTE of a WITH clause.
func postgresModifyingCTEKind(with *pg_query.WithClause) StatementKind {
	for _, item := range with.GetCtes() {
		query := item.GetCommonTableExpr().GetCtequery()
		switch {
		case query.GetInsertStmt() != nil:
			return StatementKindInsert
		case query.GetUpdateStmt() != nil:
			return StatementKindUpdate
		case query.GetDeleteStmt() != nil:
			return StatementKindDelete
		case query.GetMergeStmt() != nil:
			return StatementKindMerge
		}
	}
	return StatementKindUnknown
}

// PostgresUnsupportedStatementHint says, for a PostgreSQL statement tickets refuse, what it is and what to
// do instead. Empty for statements it does not recognise (or that are not PostgreSQL).
func PostgresUnsupportedStatementHint(ast any) string {
	node, ok := ast.(*pg_query.Node)
	if !ok || node == nil {
		return ""
	}
	switch {
	case node.GetGrantStmt() != nil, node.GetGrantRoleStmt() != nil, node.GetAlterDefaultPrivilegesStmt() != nil,
		node.GetCreateRoleStmt() != nil, node.GetAlterRoleStmt() != nil, node.GetAlterRoleSetStmt() != nil, node.GetDropRoleStmt() != nil,
		node.GetReassignOwnedStmt() != nil, node.GetDropOwnedStmt() != nil:
		return "GRANT, REVOKE and role statements manage privileges, which tickets do not change. Ask a DBA to apply them."
	case node.GetVacuumStmt() != nil, node.GetClusterStmt() != nil:
		return "VACUUM, ANALYZE and CLUSTER are maintenance commands, not schema changes. Ask a DBA to run them in the SQL Editor admin mode. To rebuild an index use REINDEX [CONCURRENTLY], which a DDL ticket accepts."
	case node.GetDoStmt() != nil, node.GetCallStmt() != nil:
		return "DO blocks and CALL run procedural code that cannot be reviewed statement by statement. Write the change as plain SQL statements (INSERT, UPDATE, DELETE, MERGE)."
	case node.GetCopyStmt() != nil:
		return "COPY needs a data stream or a server file, which a ticket cannot provide. Use INSERT statements, or ask a DBA to load the data."
	case node.GetVariableSetStmt() != nil, node.GetVariableShowStmt() != nil:
		return "SET is not run by tickets. Choose the database and schema on the ticket instead of setting search_path, and remove other SET statements."
	case node.GetTransactionStmt() != nil:
		return "Remove BEGIN / COMMIT / ROLLBACK. A DML ticket can run all its statements in one transaction (choose the whole-ticket execution mode); DDL statements run one by one."
	case node.GetCreatedbStmt() != nil, node.GetDropdbStmt() != nil, node.GetAlterDatabaseStmt() != nil, node.GetAlterDatabaseSetStmt() != nil,
		node.GetAlterSystemStmt() != nil, node.GetCreateTableSpaceStmt() != nil, node.GetDropTableSpaceStmt() != nil:
		return "Databases, tablespaces and server settings are managed by DBAs outside tickets. Ask a DBA to apply this."
	case node.GetLockStmt() != nil:
		return "LOCK TABLE only makes sense inside a transaction the ticket does not expose. Remove it; statements take the locks they need."
	}
	return ""
}

// PostgresDDLTraits describes what the platform needs to know to run and review one PostgreSQL DDL statement.
type PostgresDDLTraits struct {
	// Concurrently: the statement was written with CONCURRENTLY. It waits for other transactions without
	// blocking them, so it must not get a lock timeout: timing out a CREATE INDEX CONCURRENTLY leaves an
	// INVALID index behind.
	Concurrently bool
	// CreatesIndexConcurrently, with the index (may be empty when PostgreSQL picks the name) and its table.
	CreatesIndexConcurrently bool
	IndexName                string
	TableSchema              string
	TableName                string
}

// PostgresDDLTraitsOf parses one statement; ok is false when it is not a single PostgreSQL statement.
func PostgresDDLTraitsOf(sql string) (traits PostgresDDLTraits, ok bool) {
	tree, err := pg_query.Parse(sql)
	if err != nil || len(tree.Stmts) != 1 {
		return traits, false
	}
	node := tree.Stmts[0].Stmt
	switch {
	case node.GetIndexStmt() != nil:
		index := node.GetIndexStmt()
		traits.Concurrently = index.Concurrent
		traits.CreatesIndexConcurrently = index.Concurrent
		traits.IndexName = index.Idxname
		traits.TableSchema = index.GetRelation().GetSchemaname()
		traits.TableName = index.GetRelation().GetRelname()
	case node.GetDropStmt() != nil:
		traits.Concurrently = node.GetDropStmt().Concurrent
	case node.GetRefreshMatViewStmt() != nil:
		traits.Concurrently = node.GetRefreshMatViewStmt().Concurrent
	case node.GetReindexStmt() != nil:
		for _, param := range node.GetReindexStmt().Params {
			if strings.EqualFold(param.GetDefElem().GetDefname(), "concurrently") {
				traits.Concurrently = true
			}
		}
	case node.GetAlterTableStmt() != nil:
		for _, cmd := range node.GetAlterTableStmt().Cmds {
			if cmd.GetAlterTableCmd().GetDef().GetPartitionCmd().GetConcurrent() {
				traits.Concurrently = true
			}
		}
	}
	return traits, true
}
