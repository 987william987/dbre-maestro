package sqlreview

import (
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
)

// PostgresBlockingDDLRule reports PostgreSQL DDL that holds a strong table lock for as long as it works, with
// the usual way to avoid it. On a table in use, such a statement blocks writes (some also reads) for the
// whole run, and everything queued behind it.
const PostgresBlockingDDLRule = "pg_blocking_ddl"

// PostgresTableKey identifies a table for PostgresBlockingDDLIssues: schema-qualified when the SQL is.
func PostgresTableKey(relation *pg_query.RangeVar) string {
	if relation == nil {
		return ""
	}
	if schema := strings.TrimSpace(relation.GetSchemaname()); schema != "" {
		return strings.ToLower(schema + "." + relation.GetRelname())
	}
	return strings.ToLower(relation.GetRelname())
}

// PostgresCreatedTable returns the key of the table a statement creates ("" for other statements). A table
// created earlier in the same ticket is empty and unused, so nothing on it is reported. IF NOT EXISTS does not
// count: the table may already exist, and be large.
func PostgresCreatedTable(node *pg_query.Node) string {
	switch {
	case node.GetCreateStmt() != nil:
		if node.GetCreateStmt().GetIfNotExists() {
			return ""
		}
		return PostgresTableKey(node.GetCreateStmt().GetRelation())
	case node.GetCreateTableAsStmt() != nil:
		if node.GetCreateTableAsStmt().GetIfNotExists() {
			return ""
		}
		return PostgresTableKey(node.GetCreateTableAsStmt().GetInto().GetRel())
	}
	return ""
}

// PostgresBlockingDDLIssues checks one statement. createdInTicket holds the tables created by earlier
// statements of the same ticket.
func PostgresBlockingDDLIssues(node *pg_query.Node, createdInTicket map[string]bool) []Issue {
	if node == nil {
		return nil
	}
	var issues []Issue
	add := func(kind, text string, params map[string]any) {
		issues = append(issues, newIssue(PostgresBlockingDDLRule+"."+kind, text, params))
	}
	switch {
	case node.GetIndexStmt() != nil:
		index := node.GetIndexStmt()
		table := index.GetRelation().GetRelname()
		if !index.Concurrent && !createdInTicket[PostgresTableKey(index.GetRelation())] {
			add("create_index", "CREATE INDEX 沒有加 CONCURRENTLY，建索引期間會擋住表 "+table+" 的寫入；請改用 CREATE INDEX CONCURRENTLY", map[string]any{"table": table})
		}
	case node.GetReindexStmt() != nil:
		concurrent := false
		for _, param := range node.GetReindexStmt().Params {
			if strings.EqualFold(param.GetDefElem().GetDefname(), "concurrently") {
				concurrent = true
			}
		}
		if !concurrent {
			add("reindex", "REINDEX 沒有加 CONCURRENTLY，重建期間會擋住寫入與使用該索引的查詢；請改用 REINDEX ... CONCURRENTLY", nil)
		}
	case node.GetRefreshMatViewStmt() != nil:
		refresh := node.GetRefreshMatViewStmt()
		if !refresh.Concurrent && !refresh.SkipData {
			view := refresh.GetRelation().GetRelname()
			add("refresh_matview", "REFRESH MATERIALIZED VIEW 沒有加 CONCURRENTLY，刷新期間無法查詢 "+view+"；有唯一索引時請改用 REFRESH MATERIALIZED VIEW CONCURRENTLY", map[string]any{"view": view})
		}
	case node.GetAlterTableStmt() != nil:
		alter := node.GetAlterTableStmt()
		if alter.GetObjtype() != pg_query.ObjectType_OBJECT_TABLE || createdInTicket[PostgresTableKey(alter.GetRelation())] {
			return nil
		}
		table := alter.GetRelation().GetRelname()
		for _, cmdNode := range alter.Cmds {
			cmd := cmdNode.GetAlterTableCmd()
			switch cmd.GetSubtype() {
			case pg_query.AlterTableType_AT_AlterColumnType:
				add("alter_column_type", "ALTER COLUMN "+cmd.GetName()+" TYPE 多數情況會重寫整張表 "+table+"，期間讀寫都被擋住；請確認表的大小，或改用新增欄位、回填、再切換的方式",
					map[string]any{"table": table, "column": cmd.GetName()})
			case pg_query.AlterTableType_AT_SetNotNull:
				add("set_not_null", "SET NOT NULL 會在擋住讀寫的情況下掃描整張表 "+table+"；大表請先加 CHECK ("+cmd.GetName()+" IS NOT NULL) NOT VALID 並 VALIDATE CONSTRAINT，再 SET NOT NULL",
					map[string]any{"table": table, "column": cmd.GetName()})
			case pg_query.AlterTableType_AT_AddConstraint:
				constraint := cmd.GetDef().GetConstraint()
				validating := constraint.GetContype() == pg_query.ConstrType_CONSTR_FOREIGN || constraint.GetContype() == pg_query.ConstrType_CONSTR_CHECK
				// PRIMARY KEY / UNIQUE without USING INDEX builds its index under ACCESS EXCLUSIVE.
				if (constraint.GetContype() == pg_query.ConstrType_CONSTR_PRIMARY || constraint.GetContype() == pg_query.ConstrType_CONSTR_UNIQUE) && constraint.GetIndexname() == "" {
					kind := "UNIQUE"
					if constraint.GetContype() == pg_query.ConstrType_CONSTR_PRIMARY {
						kind = "PRIMARY KEY"
					}
					add("add_unique_index", "新增 "+kind+" 會在擋住讀寫的情況下為表 "+table+" 建立索引；請先 CREATE UNIQUE INDEX CONCURRENTLY，再用 ALTER TABLE ... ADD CONSTRAINT ... "+kind+" USING INDEX 掛上",
						map[string]any{"table": table, "kind": kind})
				}
				if validating && !constraint.GetSkipValidation() {
					name := constraint.GetConname()
					add("add_constraint", "新增約束 "+name+" 沒有加 NOT VALID，會在持有鎖的情況下檢查表 "+table+" 的所有資料；請先以 NOT VALID 新增，再用 VALIDATE CONSTRAINT 驗證",
						map[string]any{"table": table, "constraint": name})
				}
			}
		}
	}
	return issues
}
