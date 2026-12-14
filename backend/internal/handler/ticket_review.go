package handler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/dbre-maestro/maestro/internal/sqlpolicy"
	"github.com/dbre-maestro/maestro/internal/sqlreview"
	"github.com/jmoiron/sqlx"
	pg_query "github.com/pganalyze/pg_query_go/v6"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
	tidbformat "github.com/pingcap/tidb/pkg/parser/format"
	"github.com/redis/go-redis/v9"
)

const (
	reviewPhaseParser     = "parser"
	reviewPhaseValidation = "validation"

	validationStagePrepare = "prepare"
	validationStageExecute = "execute"

	validationMethodStaticRule     = "static_rule"
	validationMethodMySQLExplain   = "explain_mysql"
	validationMethodMySQLShadow    = "shadow_mysql"
	validationMethodRedisWhitelist = "redis_whitelist"
	validationMethodTicketPolicy   = "ticket_policy"
)

type mysqlSchemaInfo struct {
	charset   string
	collation string
}

type mysqlShadowCloneTable struct {
	database string
	table    string
	required bool
}

type mysqlTableExistenceExpectation string

const (
	mysqlTableMustExist    mysqlTableExistenceExpectation = "must_exist"
	mysqlTableMustNotExist mysqlTableExistenceExpectation = "must_not_exist"
)

type mysqlDDLTableExistenceCheck struct {
	database    string
	table       string
	expectation mysqlTableExistenceExpectation
	optional    bool
}

type mysqlShadowValidationTimings struct {
	sourceConnection time.Duration
	sourcePoolWait   time.Duration
	sourcePoolOpen   time.Duration
	sourcePoolPing   time.Duration
	sourcePoolHit    bool
	sourcePoolGen    uint64
	sourceMetadata   time.Duration
	existenceChecks  time.Duration
	schemaInfo       time.Duration
	listTables       time.Duration
	shadowCreate     time.Duration
	loadCreateTable  time.Duration
	cloneTables      time.Duration
	executeDDL       time.Duration
	cleanup          time.Duration
}

type reviewTableTarget struct {
	database string
	schema   string
	table    string
}

type reviewTableMetadata struct {
	databaseName  string
	schemaName    string
	tableName     string
	rowCount      *int64
	dataSizeBytes *int64
	// instantRowVersions is the table's InnoDB TOTAL_ROW_VERSIONS from the metadata snapshot, when known.
	instantRowVersions *int
}

func (h *TicketHandler) runTicketSQLReview(ctx context.Context, dbConnID uint64, sqlContent string, databaseName *string) []ticketReviewItem {
	return h.runTicketSQLReviewWithType(ctx, dbConnID, model.TicketTypeDDL, sqlContent, databaseName)
}

func (h *TicketHandler) runTicketSQLReviewWithType(ctx context.Context, dbConnID uint64, ticketType model.TicketType, sqlContent string, databaseName *string) (results []ticketReviewItem) {
	startedAt := time.Now()
	var dialect sqlparse.Dialect
	var statementCount int
	var parseDuration, metadataDuration, ruleLoadDuration, staticDuration, explainDuration, shadowDuration time.Duration
	defer func() {
		errorCount := 0
		warningCount := 0
		for _, result := range results {
			switch result.Status {
			case "error":
				errorCount++
			case "warn", "warning":
				warningCount++
			}
		}
		slog.Info("ticket sql review complete",
			"ticket_type", ticketType,
			"db_connection_id", dbConnID,
			"dialect", dialect,
			"statement_count", statementCount,
			"result_count", len(results),
			"error_count", errorCount,
			"warning_count", warningCount,
			"parse_ms", parseDuration.Milliseconds(),
			"metadata_ms", metadataDuration.Milliseconds(),
			"rule_load_ms", ruleLoadDuration.Milliseconds(),
			"static_validation_ms", staticDuration.Milliseconds(),
			"explain_ms", explainDuration.Milliseconds(),
			"shadow_validation_ms", shadowDuration.Milliseconds(),
			"duration_ms", time.Since(startedAt).Milliseconds(),
		)
	}()

	if ticketType == model.TicketTypeRedisCommand {
		parseStartedAt := time.Now()
		dbIndex, err := parseRedisDatabaseIndex(databaseName)
		parseDuration = time.Since(parseStartedAt)
		if err != nil {
			return []ticketReviewItem{
				buildValidationReviewItem(1, strings.TrimSpace(sqlContent), validationMethodRedisWhitelist, nil, "redis_command", "redis_command", 0, []string{err.Error()}),
			}
		}
		staticStartedAt := time.Now()
		results = h.runRedisCommandTicketReview(sqlContent, dbIndex)
		staticDuration = time.Since(staticStartedAt)
		statementCount = len(results)
		return results
	}

	parseStartedAt := time.Now()
	parsedStatements, parsedDialect, err := h.parseTicketStatements(ctx, dbConnID, sqlContent)
	parseDuration = time.Since(parseStartedAt)
	dialect = parsedDialect
	statementCount = len(parsedStatements)
	if err != nil {
		if dialect == sqlparse.DialectMySQL {
			ruleLoadStartedAt := time.Now()
			if rules, listErr := h.sqlReviewRules.ListForEngine(ctx, model.SQLReviewEngineMySQL); listErr == nil {
				ruleLoadDuration = time.Since(ruleLoadStartedAt)
				ruleMap := make(map[string]bool, len(rules))
				ruleSeverity := make(map[string]string, len(rules))
				for _, rule := range rules {
					ruleMap[rule.RuleName] = rule.Enabled
					ruleSeverity[rule.RuleName] = rule.Severity
				}
				if rule := sqlreview.UnsupportedMySQLObjectRule(sqlContent); rule != "" && ruleMap[rule] {
					staticStartedAt := time.Now()
					issues := sqlreview.RunStaticChecks(sqlContent, map[string]bool{rule: true})
					for index := range issues {
						issues[index] = withReviewSeverity(ruleSeverity[rule], issues[index])
					}
					staticDuration = time.Since(staticStartedAt)
					return []ticketReviewItem{buildValidationReviewItemWithStatus(1, strings.TrimSpace(sqlContent), validationMethodStaticRule, nil, "create", "system", 0, configuredReviewStatus(ruleSeverity[rule]), issues)}
				}
			} else {
				ruleLoadDuration = time.Since(ruleLoadStartedAt)
			}
		}
		return buildSyntaxErrorReviewItems(err, sqlContent)
	}

	results = buildParserReviewItems(parsedStatements)
	metadataStartedAt := time.Now()
	tableMetadataBySeq := h.loadReviewTableMetadata(ctx, dbConnID, dialect, parsedStatements, nullableStringValue(databaseName))
	metadataDuration = time.Since(metadataStartedAt)

	if ticketType == model.TicketTypeDDL || ticketType == model.TicketTypeDML {
		if err := sqlpolicy.CheckTicketStatementKinds(ticketType, parsedStatements); err != nil {
			return applyReviewTableMetadata(append(results, buildTicketKindReviewItems(parsedStatements, err)...), tableMetadataBySeq)
		}
	}

	if ticketType == model.TicketTypeDDL && dialect == sqlparse.DialectPostgres {
		results = append(results, buildPostgresDropDatabaseItems(parsedStatements, nullableStringValue(databaseName))...)
	}

	ruleLoadStartedAt := time.Now()
	rules, err := h.sqlReviewRules.ListForEngine(ctx, reviewRuleEngineForDialect(dialect))
	ruleLoadDuration = time.Since(ruleLoadStartedAt)
	ruleConfig := reviewRuleConfig{enabled: map[string]bool{}, severity: map[string]string{}, threshold: map[string]int64{}}
	if err == nil {
		ruleMap := make(map[string]bool, len(rules))
		ruleSeverity := make(map[string]string, len(rules))
		var rowThreshold int64 = sqlreview.DefaultRowThreshold
		for _, rule := range rules {
			if !rule.Enabled {
				continue
			}
			ruleMap[rule.RuleName] = true
			ruleSeverity[rule.RuleName] = rule.Severity
			if rule.RuleName == "high_row_count" && rule.Threshold != nil {
				rowThreshold = *rule.Threshold
			}
		}
		ruleConfig = newReviewRuleConfig(rules)
		staticStartedAt := time.Now()
		results = append(results, buildStaticValidationItems(parsedStatements, ruleMap, ruleSeverity)...)
		staticDuration = time.Since(staticStartedAt)
		if ticketType == model.TicketTypeDML && dialect == sqlparse.DialectMySQL {
			explainStartedAt := time.Now()
			results = append(results, h.runMySQLDMLExplainValidation(ctx, dbConnID, parsedStatements, databaseName, ruleMap, ruleSeverity, rowThreshold)...)
			explainDuration = time.Since(explainStartedAt)
		}
	}

	if ticketType == model.TicketTypeDDL && dialect == sqlparse.DialectMySQL {
		shadowStartedAt := time.Now()
		results = append(results, h.runMySQLDDLShadowValidation(ctx, dbConnID, parsedStatements, databaseName, tableMetadataBySeq, ruleConfig)...)
		shadowDuration = time.Since(shadowStartedAt)
	}

	return applyReviewTableMetadata(results, tableMetadataBySeq)
}

func (h *TicketHandler) loadReviewTableMetadata(ctx context.Context, dbConnID uint64, dialect sqlparse.Dialect, statements []sqlparse.ParsedStatement, selectedDatabase string) map[int][]reviewTableMetadata {
	if len(statements) == 0 || h.tickets == nil {
		return nil
	}
	type statementTarget struct {
		seq      int
		keyIndex int
	}
	keys := make([]repository.DBObjectSnapshotKey, 0)
	keyIndexes := make(map[reviewTableTarget]int)
	statementTargets := make([]statementTarget, 0)
	// PostgreSQL statements on an index (REINDEX INDEX, DROP INDEX, ALTER INDEX) do not name the table.
	indexTables := h.resolvePostgresIndexTables(ctx, dbConnID, dialect, statements, selectedDatabase)
	for _, stmt := range statements {
		targets := reviewTableTargetsForStatement(dialect, stmt, selectedDatabase)
		if extra := indexTables[stmt.Seq]; len(extra) > 0 {
			targets = dedupeReviewTableTargets(append(targets, extra...))
		}
		for _, target := range targets {
			if strings.TrimSpace(target.database) == "" || strings.TrimSpace(target.schema) == "" || strings.TrimSpace(target.table) == "" {
				continue
			}
			keyIndex, ok := keyIndexes[target]
			if !ok {
				keyIndex = len(keys)
				keyIndexes[target] = keyIndex
				keys = append(keys, repository.DBObjectSnapshotKey{DatabaseName: target.database, SchemaName: target.schema, TableName: target.table})
			}
			statementTargets = append(statementTargets, statementTarget{seq: stmt.Seq, keyIndex: keyIndex})
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// One round trip for all tables: per-table lookups dominated review latency for large batches.
	snapshots, err := repository.NewDBMetadataRepo(h.tickets.DB()).FindObjectSnapshots(ctx, dbConnID, keys)
	if err != nil {
		slog.Warn("load sql review table metadata failed",
			"connection_id", dbConnID,
			"table_count", len(keys),
			"err", err,
		)
		snapshots = make([]*model.DBObjectSnapshot, len(keys))
	}
	items := make(map[int][]reviewTableMetadata)
	for _, statementTarget := range statementTargets {
		key := keys[statementTarget.keyIndex]
		metadata := reviewTableMetadata{
			databaseName: key.DatabaseName,
			schemaName:   key.SchemaName,
			tableName:    key.TableName,
		}
		if snapshot := snapshots[statementTarget.keyIndex]; snapshot != nil {
			rowCount := snapshot.RowCount
			// The ticket UI labels this value as table size, so include both
			// clustered data and secondary indexes from the metadata snapshot.
			dataSizeBytes := snapshot.DataSizeBytes + snapshot.IndexSizeBytes
			metadata.tableName = snapshot.TableName
			metadata.rowCount = &rowCount
			metadata.dataSizeBytes = &dataSizeBytes
			metadata.instantRowVersions = snapshot.InstantRowVersions
		}
		items[statementTarget.seq] = append(items[statementTarget.seq], metadata)
	}
	return items
}

func (h *TicketHandler) loadMySQLStatementReviewTables(ctx context.Context, dbConnID uint64, databaseName string, stmt sqlparse.ParsedStatement) []ticketReviewTableMetadata {
	items := applyReviewTableMetadata([]ticketReviewItem{{Seq: stmt.Seq}}, h.loadReviewTableMetadata(ctx, dbConnID, sqlparse.DialectMySQL, []sqlparse.ParsedStatement{stmt}, databaseName))
	return items[0].Tables
}

func applyReviewTableMetadata(items []ticketReviewItem, metadataBySeq map[int][]reviewTableMetadata) []ticketReviewItem {
	if len(metadataBySeq) == 0 {
		return items
	}
	for index := range items {
		metadataItems, ok := metadataBySeq[items[index].Seq]
		if !ok {
			continue
		}
		items[index].Tables = make([]ticketReviewTableMetadata, 0, len(metadataItems))
		for _, metadata := range metadataItems {
			items[index].Tables = append(items[index].Tables, ticketReviewTableMetadata{
				DatabaseName:  metadata.databaseName,
				SchemaName:    metadata.schemaName,
				TableName:     metadata.tableName,
				RowCount:      metadata.rowCount,
				DataSizeBytes: metadata.dataSizeBytes,
			})
		}
	}
	return items
}

func reviewTableTargetsForStatement(dialect sqlparse.Dialect, stmt sqlparse.ParsedStatement, selectedDatabase string) []reviewTableTarget {
	var targets []reviewTableTarget
	switch dialect {
	case sqlparse.DialectMySQL:
		targets = mysqlReviewTableTargets(stmt, selectedDatabase)
	case sqlparse.DialectPostgres:
		targets = postgresReviewTableTargets(stmt, selectedDatabase)
	default:
		return nil
	}
	return dedupeReviewTableTargets(targets)
}

func dedupeReviewTableTargets(targets []reviewTableTarget) []reviewTableTarget {
	items := make([]reviewTableTarget, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		databaseName := strings.TrimSpace(target.database)
		schemaName := strings.TrimSpace(target.schema)
		tableName := strings.TrimSpace(target.table)
		if databaseName == "" || schemaName == "" || tableName == "" {
			continue
		}
		key := strings.ToLower(databaseName + "\x00" + schemaName + "\x00" + tableName)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		items = append(items, reviewTableTarget{database: databaseName, schema: schemaName, table: tableName})
	}
	return items
}

func mysqlReviewTableTargets(stmt sqlparse.ParsedStatement, selectedDatabase string) []reviewTableTarget {
	tables := make([]*tidbast.TableName, 0, 1)
	switch node := stmt.AST.(type) {
	case *tidbast.CreateTableStmt:
		tables = append(tables, node.Table)
	case *tidbast.AlterTableStmt:
		tables = append(tables, node.Table)
	case *tidbast.DropTableStmt:
		tables = append(tables, node.Tables...)
	case *tidbast.TruncateTableStmt:
		tables = append(tables, node.Table)
	case *tidbast.RenameTableStmt:
		for _, pair := range node.TableToTables {
			if pair != nil {
				tables = append(tables, pair.OldTable)
			}
		}
	case *tidbast.InsertStmt:
		tables = append(tables, firstMySQLTableNameFromTableRefs(node.Table))
	case *tidbast.UpdateStmt:
		tables = append(tables, mysqlUpdateTargetTables(node)...)
	case *tidbast.DeleteStmt:
		tables = append(tables, mysqlDeleteTargetTables(node)...)
	default:
		return nil
	}
	targets := make([]reviewTableTarget, 0, len(tables))
	for _, table := range tables {
		if target := mysqlReviewTargetForTable(table, selectedDatabase); target != nil {
			targets = append(targets, *target)
		}
	}
	return targets
}

func mysqlReviewTargetForTable(table *tidbast.TableName, selectedDatabase string) *reviewTableTarget {
	if table == nil {
		return nil
	}
	databaseName := strings.TrimSpace(table.Schema.O)
	if databaseName == "" {
		databaseName = strings.TrimSpace(selectedDatabase)
	}
	tableName := strings.TrimSpace(table.Name.O)
	if databaseName == "" || tableName == "" {
		return nil
	}
	return &reviewTableTarget{database: databaseName, schema: databaseName, table: tableName}
}

func mysqlUpdateTargetTables(stmt *tidbast.UpdateStmt) []*tidbast.TableName {
	if stmt == nil {
		return nil
	}
	aliases := mysqlTableAliasMap(stmt.TableRefs)
	targets := make([]*tidbast.TableName, 0)
	for _, assignment := range stmt.List {
		if assignment == nil || assignment.Column == nil || strings.TrimSpace(assignment.Column.Table.O) == "" {
			continue
		}
		targets = append(targets, resolveMySQLTableName(&tidbast.TableName{
			Schema: tidbast.NewCIStr(assignment.Column.Schema.O),
			Name:   tidbast.NewCIStr(assignment.Column.Table.O),
		}, aliases))
	}
	if len(targets) > 0 {
		return targets
	}
	return []*tidbast.TableName{firstMySQLTableNameFromTableRefs(stmt.TableRefs)}
}

func mysqlDeleteTargetTables(stmt *tidbast.DeleteStmt) []*tidbast.TableName {
	if stmt == nil {
		return nil
	}
	if stmt.Tables != nil && len(stmt.Tables.Tables) > 0 {
		aliases := mysqlTableAliasMap(stmt.TableRefs)
		targets := make([]*tidbast.TableName, 0, len(stmt.Tables.Tables))
		for _, table := range stmt.Tables.Tables {
			targets = append(targets, resolveMySQLTableName(table, aliases))
		}
		return targets
	}
	return []*tidbast.TableName{firstMySQLTableNameFromTableRefs(stmt.TableRefs)}
}

func mysqlTableAliasMap(refs *tidbast.TableRefsClause) map[string]*tidbast.TableName {
	aliases := make(map[string]*tidbast.TableName)
	if refs == nil {
		return aliases
	}
	collectMySQLTableAliases(refs.TableRefs, aliases)
	return aliases
}

func collectMySQLTableAliases(node tidbast.ResultSetNode, aliases map[string]*tidbast.TableName) {
	switch typed := node.(type) {
	case *tidbast.TableName:
		if strings.TrimSpace(typed.Name.O) != "" {
			aliases[strings.ToLower(typed.Name.O)] = typed
		}
	case *tidbast.TableSource:
		if table, ok := typed.Source.(*tidbast.TableName); ok {
			if strings.TrimSpace(table.Name.O) != "" {
				aliases[strings.ToLower(table.Name.O)] = table
			}
			if strings.TrimSpace(typed.AsName.O) != "" {
				aliases[strings.ToLower(typed.AsName.O)] = table
			}
			return
		}
		collectMySQLTableAliases(typed.Source, aliases)
	case *tidbast.Join:
		collectMySQLTableAliases(typed.Left, aliases)
		collectMySQLTableAliases(typed.Right, aliases)
	}
}

func resolveMySQLTableName(table *tidbast.TableName, aliases map[string]*tidbast.TableName) *tidbast.TableName {
	if table == nil || strings.TrimSpace(table.Schema.O) != "" {
		return table
	}
	if resolved, ok := aliases[strings.ToLower(table.Name.O)]; ok {
		return resolved
	}
	return table
}

func firstMySQLTableNameFromTableRefs(refs *tidbast.TableRefsClause) *tidbast.TableName {
	if refs == nil {
		return nil
	}
	return firstMySQLTableNameFromResultSet(refs.TableRefs)
}

func firstMySQLTableNameFromResultSet(node tidbast.ResultSetNode) *tidbast.TableName {
	switch typed := node.(type) {
	case *tidbast.TableName:
		return typed
	case *tidbast.TableSource:
		return firstMySQLTableNameFromResultSet(typed.Source)
	case *tidbast.Join:
		if table := firstMySQLTableNameFromResultSet(typed.Left); table != nil {
			return table
		}
		return firstMySQLTableNameFromResultSet(typed.Right)
	default:
		return nil
	}
}

func postgresReviewTableTargets(stmt sqlparse.ParsedStatement, selectedDatabase string) []reviewTableTarget {
	node, ok := stmt.AST.(*pg_query.Node)
	if !ok || node == nil {
		return nil
	}
	relations := postgresStatementTables(node)
	targets := make([]reviewTableTarget, 0, len(relations))
	for _, relation := range relations {
		if target := postgresRangeVarReviewTableTarget(relation, selectedDatabase); target != nil {
			targets = append(targets, *target)
		}
	}
	return targets
}

// postgresStatementTables returns the tables a statement works on, so the review can show their row count
// and size: building an index on a large table is a different decision than on a small one. Only tables
// are returned. A statement whose object is an index, a view or a sequence (REINDEX INDEX, DROP INDEX,
// ALTER INDEX ... RENAME, DROP VIEW) names no table, and showing the object's name in the table column
// with an empty size would be wrong.
func postgresStatementTables(node *pg_query.Node) []*pg_query.RangeVar {
	switch {
	case node.GetInsertStmt() != nil:
		return []*pg_query.RangeVar{node.GetInsertStmt().Relation}
	case node.GetUpdateStmt() != nil:
		return []*pg_query.RangeVar{node.GetUpdateStmt().Relation}
	case node.GetDeleteStmt() != nil:
		return []*pg_query.RangeVar{node.GetDeleteStmt().Relation}
	case node.GetMergeStmt() != nil:
		return []*pg_query.RangeVar{node.GetMergeStmt().Relation}
	case node.GetCreateStmt() != nil:
		return []*pg_query.RangeVar{node.GetCreateStmt().Relation}
	case node.GetAlterTableStmt() != nil:
		// ALTER INDEX / VIEW / SEQUENCE ... SET are AlterTableStmt too.
		if node.GetAlterTableStmt().GetObjtype() == pg_query.ObjectType_OBJECT_TABLE {
			return []*pg_query.RangeVar{node.GetAlterTableStmt().Relation}
		}
	case node.GetTruncateStmt() != nil:
		relations := make([]*pg_query.RangeVar, 0, len(node.GetTruncateStmt().Relations))
		for _, relation := range node.GetTruncateStmt().Relations {
			relations = append(relations, relation.GetRangeVar())
		}
		return relations
	case node.GetDropStmt() != nil:
		if node.GetDropStmt().GetRemoveType() == pg_query.ObjectType_OBJECT_TABLE {
			return postgresDropRelations(node.GetDropStmt())
		}
	case node.GetIndexStmt() != nil:
		return []*pg_query.RangeVar{node.GetIndexStmt().Relation}
	case node.GetRenameStmt() != nil:
		rename := node.GetRenameStmt()
		renamesTable := rename.GetRenameType() == pg_query.ObjectType_OBJECT_TABLE
		// A column can also belong to a view or a composite type; a table constraint always belongs to a table.
		renamesPartOfTable := rename.GetRenameType() == pg_query.ObjectType_OBJECT_TABCONSTRAINT ||
			(rename.GetRenameType() == pg_query.ObjectType_OBJECT_COLUMN && rename.GetRelationType() == pg_query.ObjectType_OBJECT_TABLE)
		if renamesTable || renamesPartOfTable {
			return []*pg_query.RangeVar{rename.Relation}
		}
	case node.GetCreateTrigStmt() != nil:
		return []*pg_query.RangeVar{node.GetCreateTrigStmt().Relation}
	case node.GetCreatePolicyStmt() != nil:
		return []*pg_query.RangeVar{node.GetCreatePolicyStmt().Table}
	case node.GetReindexStmt() != nil:
		// REINDEX TABLE names a table; REINDEX INDEX / SCHEMA / DATABASE do not.
		if node.GetReindexStmt().GetKind() == pg_query.ReindexObjectType_REINDEX_OBJECT_TABLE {
			return []*pg_query.RangeVar{node.GetReindexStmt().Relation}
		}
	}
	return nil
}

// postgresStatementIndexes returns the indexes a statement works on when it names an index instead of a
// table: REINDEX INDEX, DROP INDEX, ALTER INDEX ... RENAME / SET. In PostgreSQL these do not mention the
// table (an index name is unique within its schema), unlike MySQL's DROP INDEX idx ON t.
func postgresStatementIndexes(node *pg_query.Node) []*pg_query.RangeVar {
	switch {
	case node.GetReindexStmt() != nil:
		if node.GetReindexStmt().GetKind() == pg_query.ReindexObjectType_REINDEX_OBJECT_INDEX {
			return []*pg_query.RangeVar{node.GetReindexStmt().Relation}
		}
	case node.GetDropStmt() != nil:
		if node.GetDropStmt().GetRemoveType() == pg_query.ObjectType_OBJECT_INDEX {
			return postgresDropRelations(node.GetDropStmt())
		}
	case node.GetAlterTableStmt() != nil:
		if node.GetAlterTableStmt().GetObjtype() == pg_query.ObjectType_OBJECT_INDEX {
			return []*pg_query.RangeVar{node.GetAlterTableStmt().Relation}
		}
	case node.GetRenameStmt() != nil:
		if node.GetRenameStmt().GetRenameType() == pg_query.ObjectType_OBJECT_INDEX {
			return []*pg_query.RangeVar{node.GetRenameStmt().Relation}
		}
	}
	return nil
}

// resolvePostgresIndexTables asks the target database which table each such index belongs to, so the review
// can show that table's row count and size. Best effort: an index that does not exist yet (created earlier in
// the same ticket), or a target that cannot be reached within 3 seconds, simply yields no table.
func (h *TicketHandler) resolvePostgresIndexTables(ctx context.Context, dbConnID uint64, dialect sqlparse.Dialect, statements []sqlparse.ParsedStatement, selectedDatabase string) map[int][]reviewTableTarget {
	if dialect != sqlparse.DialectPostgres || h.dbConns == nil || strings.TrimSpace(selectedDatabase) == "" {
		return nil
	}
	type wanted struct {
		seq    int
		schema string
		index  string
	}
	var lookups []wanted
	names := map[string]bool{}
	for _, stmt := range statements {
		node, ok := stmt.AST.(*pg_query.Node)
		if !ok || node == nil {
			continue
		}
		for _, index := range postgresStatementIndexes(node) {
			if name := strings.TrimSpace(index.GetRelname()); name != "" {
				lookups = append(lookups, wanted{seq: stmt.Seq, schema: strings.TrimSpace(index.GetSchemaname()), index: name})
				names[name] = true
			}
		}
	}
	if len(lookups) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	db, cleanup, err := h.openTicketSQLDB(ctx, dbConnID, model.DBCredentialRoleReadonly, &selectedDatabase)
	if err != nil {
		return nil
	}
	defer cleanup()
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	owners, err := queryPostgresIndexOwners(ctx, db, list)
	if err != nil {
		slog.Warn("resolve postgres index tables failed", "connection_id", dbConnID, "err", err)
		return nil
	}
	resolved := map[int][]reviewTableTarget{}
	for _, lookup := range lookups {
		if owner, ok := pickPostgresIndexOwner(owners[lookup.index], lookup.schema); ok {
			resolved[lookup.seq] = append(resolved[lookup.seq], reviewTableTarget{database: selectedDatabase, schema: owner.tableSchema, table: owner.table})
		}
	}
	return resolved
}

type postgresIndexOwner struct {
	indexSchema string
	tableSchema string
	table       string
}

func queryPostgresIndexOwners(ctx context.Context, db *sql.DB, indexes []string) (map[string][]postgresIndexOwner, error) {
	placeholders := make([]string, len(indexes))
	args := make([]any, len(indexes))
	for i, name := range indexes {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = name
	}
	rows, err := db.QueryContext(ctx, `SELECT c.relname, n.nspname, tn.nspname, t.relname
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_class t ON t.oid = i.indrelid
		JOIN pg_namespace tn ON tn.oid = t.relnamespace
		WHERE c.relname IN (`+strings.Join(placeholders, ", ")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string][]postgresIndexOwner{}
	for rows.Next() {
		var index string
		var owner postgresIndexOwner
		if err := rows.Scan(&index, &owner.indexSchema, &owner.tableSchema, &owner.table); err != nil {
			return nil, err
		}
		owners[index] = append(owners[index], owner)
	}
	return owners, rows.Err()
}

// pickPostgresIndexOwner chooses among indexes of the same name in different schemas: the schema the SQL
// names, else public (the default search path), else the only one there is. An ambiguous name yields none,
// because showing the size of the wrong table would mislead.
func pickPostgresIndexOwner(candidates []postgresIndexOwner, schema string) (postgresIndexOwner, bool) {
	if schema == "" && len(candidates) == 1 {
		return candidates[0], true
	}
	if schema == "" {
		schema = "public"
	}
	for _, candidate := range candidates {
		if candidate.indexSchema == schema {
			return candidate, true
		}
	}
	return postgresIndexOwner{}, false
}

func postgresRangeVarReviewTableTarget(relation *pg_query.RangeVar, selectedDatabase string) *reviewTableTarget {
	if relation == nil {
		return nil
	}
	databaseName := strings.TrimSpace(relation.Catalogname)
	if databaseName == "" {
		databaseName = strings.TrimSpace(selectedDatabase)
	}
	schemaName := strings.TrimSpace(relation.Schemaname)
	if schemaName == "" {
		schemaName = "public"
	}
	tableName := strings.TrimSpace(relation.Relname)
	if databaseName == "" || tableName == "" {
		return nil
	}
	return &reviewTableTarget{database: databaseName, schema: schemaName, table: tableName}
}

func postgresDropRelations(stmt *pg_query.DropStmt) []*pg_query.RangeVar {
	if stmt == nil || len(stmt.Objects) == 0 {
		return nil
	}
	relations := make([]*pg_query.RangeVar, 0, len(stmt.Objects))
	for _, object := range stmt.Objects {
		list := object.GetList()
		if list == nil || len(list.Items) == 0 {
			continue
		}
		names := make([]string, 0, len(list.Items))
		for _, item := range list.Items {
			if item.GetString_() != nil {
				names = append(names, item.GetString_().Sval)
			}
		}
		if len(names) == 0 {
			continue
		}
		relation := &pg_query.RangeVar{Relname: names[len(names)-1]}
		if len(names) >= 2 {
			relation.Schemaname = names[len(names)-2]
		}
		if len(names) >= 3 {
			relation.Catalogname = names[len(names)-3]
		}
		relations = append(relations, relation)
	}
	return relations
}

func (h *TicketHandler) runRedisCommandTicketReview(sqlContent string, _ int) []ticketReviewItem {
	lines := splitRedisTicketCommands(sqlContent)
	if len(lines) == 0 {
		return []ticketReviewItem{
			buildParserErrorReviewItem(1, strings.TrimSpace(sqlContent), "empty redis command"),
		}
	}

	results := make([]ticketReviewItem, 0, len(lines)*2)
	for index, line := range lines {
		seq := index + 1
		cmd, _, err := sqlreview.ParseRedisCommand(line)
		if err != nil {
			results = append(results, buildParserErrorReviewItem(seq, line, err.Error()))
			continue
		}
		statementKind := strings.ToLower(cmd)
		results = append(results, buildParserPassReviewItem(seq, line, statementKind, "redis_command"))
		if err := sqlreview.CheckRedisTicketCommand(line); err != nil {
			results = append(results, buildValidationReviewItem(seq, line, validationMethodRedisWhitelist, nil, statementKind, "redis_command", 0, []string{err.Error()}))
			continue
		}
		results = append(results, buildValidationReviewItem(seq, line, validationMethodRedisWhitelist, nil, statementKind, "redis_command", 0, nil))
	}
	return results
}

func (h *TicketHandler) runMySQLDMLExplainValidation(
	ctx context.Context,
	dbConnID uint64,
	statements []sqlparse.ParsedStatement,
	databaseName *string,
	ruleMap map[string]bool,
	ruleSeverity map[string]string,
	rowThreshold int64,
) []ticketReviewItem {
	if !ruleMap["full_table_scan"] && !ruleMap["high_row_count"] {
		return nil
	}

	queryDB, cleanup, err := h.openTicketSQLDB(ctx, dbConnID, model.DBCredentialRoleReadwrite, databaseName)
	if err != nil {
		return buildBatchValidationErrorItems(statements, validationMethodMySQLExplain, nil, "dml", "table", "open explain connection failed: "+err.Error())
	}
	defer cleanup()

	items := make([]ticketReviewItem, 0, len(statements))
	for _, stmt := range statements {
		if stmt.Kind != sqlparse.StatementKindInsert && stmt.Kind != sqlparse.StatementKindUpdate && stmt.Kind != sqlparse.StatementKindDelete {
			continue
		}
		explainResult, err := sqlreview.CheckExplainWithStats(ctx, queryDB, stmt.RawSQL, rowThreshold)
		statementKind := string(stmt.Kind)
		if err != nil {
			items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, validationMethodMySQLExplain, nil, statementKind, "table", 0, []string{err.Error()}))
			continue
		}
		messages := make(model.ReviewIssues, 0, len(explainResult.Issues))
		status := "pass"
		for _, issue := range explainResult.Issues {
			if ruleMap[issue.Kind] {
				messages = append(messages, withReviewSeverity(ruleSeverity[issue.Kind], model.ReviewIssue{Code: issue.Kind, Params: issue.Params, Text: issue.Msg}))
				status = strongestReviewStatus(status, configuredReviewStatus(ruleSeverity[issue.Kind]))
			}
		}
		items = append(items, buildValidationReviewItemWithStatus(stmt.Seq, stmt.RawSQL, validationMethodMySQLExplain, nil, statementKind, "table", explainResult.MaxRows, status, messages))
	}
	return items
}

func (h *TicketHandler) runMySQLDDLShadowValidationUncached(
	ctx context.Context,
	dbConnID uint64,
	statements []sqlparse.ParsedStatement,
	databaseName *string,
	metadataBySeq map[int][]reviewTableMetadata,
	rules reviewRuleConfig,
) (items []ticketReviewItem) {
	startedAt := time.Now()
	timings := &mysqlShadowValidationTimings{}
	defer func() {
		slog.Info("mysql ddl shadow validation complete",
			"db_connection_id", dbConnID,
			"statement_count", len(statements),
			"result_count", len(items),
			"source_connection_ms", timings.sourceConnection.Milliseconds(),
			"source_pool_enabled", h.shadowPoolEnabled,
			"source_pool_hit", timings.sourcePoolHit,
			"source_pool_wait_ms", timings.sourcePoolWait.Milliseconds(),
			"source_pool_open_ms", timings.sourcePoolOpen.Milliseconds(),
			"source_pool_ping_ms", timings.sourcePoolPing.Milliseconds(),
			"source_pool_generation", timings.sourcePoolGen,
			"source_metadata_ms", timings.sourceMetadata.Milliseconds(),
			"existence_check_ms", timings.existenceChecks.Milliseconds(),
			"schema_info_ms", timings.schemaInfo.Milliseconds(),
			"list_tables_ms", timings.listTables.Milliseconds(),
			"shadow_schema_create_ms", timings.shadowCreate.Milliseconds(),
			"load_create_table_ms", timings.loadCreateTable.Milliseconds(),
			"clone_tables_ms", timings.cloneTables.Milliseconds(),
			"execute_ddl_ms", timings.executeDDL.Milliseconds(),
			"cleanup_ms", timings.cleanup.Milliseconds(),
			"duration_ms", time.Since(startedAt).Milliseconds(),
		)
	}()

	sourceConnectionStartedAt := time.Now()
	readonlyDB, cleanup, poolStats, err := h.openShadowValidationReadonlyDB(ctx, dbConnID)
	timings.sourceConnection = time.Since(sourceConnectionStartedAt)
	timings.sourcePoolHit = poolStats.Hit
	timings.sourcePoolWait = poolStats.WaitDuration
	timings.sourcePoolOpen = poolStats.OpenDuration
	timings.sourcePoolPing = poolStats.PingDuration
	timings.sourcePoolGen = poolStats.Generation
	if err != nil {
		return buildBatchValidationErrorItems(statements, validationMethodMySQLShadow, stringPtr(validationStagePrepare), "ddl", "unknown", "open metadata connection failed: "+err.Error())
	}
	defer cleanup()

	metaDB := h.shadowValidationDB
	if metaDB == nil {
		metaDB = h.tickets.DB()
	}
	items = make([]ticketReviewItem, 0, len(statements)*2)

	tableShadow := &mysqlTableShadowState{}
	existenceChecksStartedAt := time.Now()
	tableShadowCloneTables, tableExistenceErrors, tableSchemaInfo, tableShadowCloneErr := mysqlDDLShadowCloneTablesForValidStatements(ctx, readonlyDB, statements, nullableStringValue(databaseName))
	timings.sourceMetadata = time.Since(existenceChecksStartedAt)

	for _, stmt := range statements {
		statementKind := string(stmt.Kind)
		var metadata *reviewTableMetadata
		if tables := metadataBySeq[stmt.Seq]; len(tables) > 0 {
			metadata = &tables[0]
		}
		target, rewriteSQL, prepErr, execErr := h.prepareMySQLShadowValidation(ctx, readonlyDB, metaDB, stmt, nullableStringValue(databaseName), tableShadowCloneTables, tableSchemaInfo, tableShadowCloneErr, tableExistenceErrors[stmt.Seq], tableShadow, timings, metadata, rules)
		if prepErr != nil {
			items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, validationMethodMySQLShadow, stringPtr(validationStagePrepare), statementKind, target.objectType, 0, []string{sanitizeMySQLShadowValidationError(prepErr)}))
			continue
		}
		items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, validationMethodMySQLShadow, stringPtr(validationStagePrepare), statementKind, target.objectType, 0, nil))
		if execErr != nil {
			items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, validationMethodMySQLShadow, stringPtr(validationStageExecute), statementKind, target.objectType, 0, []string{sanitizeMySQLShadowValidationError(execErr)}))
			continue
		}
		status := "pass"
		if target.findings.status != "" {
			status = target.findings.status
		}
		items = append(items, buildValidationReviewItemWithStatus(stmt.Seq, stmt.RawSQL, validationMethodMySQLShadow, stringPtr(validationStageExecute), statementKind, target.objectType, 0, status, target.findings.issues))
		_ = rewriteSQL
	}

	if tableShadow.cleanup != nil {
		// Dropping a shadow database with many tables is slow and does not affect the review result.
		go func(cleanup func(), shadowDatabase string) {
			cleanupStartedAt := time.Now()
			cleanup()
			slog.Info("mysql ddl shadow cleanup complete",
				"db_connection_id", dbConnID,
				"shadow_database", shadowDatabase,
				"duration_ms", time.Since(cleanupStartedAt).Milliseconds(),
			)
		}(tableShadow.cleanup, tableShadow.session.database)
	}
	return items
}

func (h *TicketHandler) openShadowValidationReadonlyDB(ctx context.Context, dbConnID uint64) (*sql.DB, func(), pool.CredentialPoolStats, error) {
	if !h.shadowPoolEnabled || h.shadowReadonlyPool == nil {
		db, cleanup, _, err := h.openTicketSQLDBWithConnection(ctx, dbConnID, model.DBCredentialRoleReadonly, nil)
		return db, cleanup, pool.CredentialPoolStats{}, err
	}

	key := pool.CredentialPoolKey{
		ConnectionID: dbConnID,
		Role:         model.DBCredentialRoleReadonly,
		Profile:      pool.ProfileShadowTarget,
	}
	db, stats, err := h.shadowReadonlyPool.GetOrCreate(ctx, key,
		func(resolveCtx context.Context) (pool.CredentialPoolDescriptor, error) {
			conn, err := h.dbConns.GetByID(resolveCtx, dbConnID)
			if err != nil {
				return pool.CredentialPoolDescriptor{}, err
			}
			if conn == nil {
				return pool.CredentialPoolDescriptor{}, fmt.Errorf("db connection not found")
			}
			resolved, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadonly)
			if err != nil {
				return pool.CredentialPoolDescriptor{}, err
			}
			driver, dsn := pool.BuildDSN(resolved, password)
			return pool.CredentialPoolDescriptor{Driver: driver, DSN: dsn}, nil
		},
		func(openCtx context.Context, descriptor pool.CredentialPoolDescriptor) (pool.CredentialPoolOpenResult, error) {
			db, err := pool.Open(descriptor.Driver, descriptor.DSN, pool.ProfileShadowTarget)
			if err != nil {
				return pool.CredentialPoolOpenResult{}, err
			}
			pingStartedAt := time.Now()
			pingCtx, cancel := context.WithTimeout(openCtx, 5*time.Second)
			defer cancel()
			if err := db.PingContext(pingCtx); err != nil {
				_ = db.Close()
				return pool.CredentialPoolOpenResult{}, err
			}
			return pool.CredentialPoolOpenResult{DB: db, PingDuration: time.Since(pingStartedAt)}, nil
		},
	)
	return db, func() {}, stats, err
}

// mysqlShadowCloneMaxAttempts bounds how often one review re-clones after a failure. Every
// statement used to retry, so a deterministic clone error (such as a broken source table) cost
// the full clone time per statement and pushed large reviews past the server write timeout.
const mysqlShadowCloneMaxAttempts = 2

// mysqlTableShadowState is the shared table-DDL shadow workspace of one review.
type mysqlTableShadowState struct {
	session  *mysqlShadowSession
	cleanup  func()
	attempts int
	err      error
}

type ddlShadowTarget struct {
	objectType string
	findings   ddlStandardFindings
}

func (h *TicketHandler) prepareMySQLShadowValidation(
	ctx context.Context,
	readonlyDB *sql.DB,
	metaDB *sqlx.DB,
	stmt sqlparse.ParsedStatement,
	selectedDatabase string,
	tableShadowCloneTables []mysqlShadowCloneTable,
	tableSchemaInfo *mysqlSchemaInfo,
	tableShadowCloneErr error,
	tableExistenceErr error,
	tableShadow *mysqlTableShadowState,
	timings *mysqlShadowValidationTimings,
	metadata *reviewTableMetadata,
	rules reviewRuleConfig,
) (ddlShadowTarget, string, error, error) {
	target := ddlShadowTarget{objectType: inferDDLObjectType(stmt)}

	switch stmt.AST.(type) {
	case *tidbast.CreateTableStmt, *tidbast.AlterTableStmt, *tidbast.DropTableStmt, *tidbast.TruncateTableStmt, *tidbast.RenameTableStmt:
		if selectedDatabase == "" {
			return target, "", fmt.Errorf("database_name is required for table validation"), nil
		}
		if tableShadowCloneErr != nil {
			return target, "", tableShadowCloneErr, nil
		}
		// The caller checks existence before any rewrite mutates the shared AST.
		if tableExistenceErr != nil {
			return target, "", nil, tableExistenceErr
		}
		if tableShadow.session == nil {
			if tableShadow.attempts >= mysqlShadowCloneMaxAttempts {
				return target, "", tableShadow.err, nil
			}
			tableShadow.attempts++
			session, cleanup, err := cloneMySQLDatabaseTablesToShadow(ctx, readonlyDB, metaDB, selectedDatabase, tableShadowCloneTables, tableSchemaInfo, true, timings)
			if err != nil {
				tableShadow.err = err
				return target, "", err, nil
			}
			tableShadow.session = session
			tableShadow.cleanup = cleanup
		}
		session := tableShadow.session
		// Capture the real target before the rewrite points the shared AST at the shadow database.
		var sourceTable reviewTableTarget
		if targets := mysqlReviewTableTargets(stmt, selectedDatabase); len(targets) > 0 {
			sourceTable = targets[0]
		}
		rewrittenSQL, err := rewriteMySQLTableDDLForSession(ctx, stmt, selectedDatabase, session)
		if err != nil {
			return target, "", err, nil
		}
		// Real execution runs with the selected database as default; unqualified references must resolve the same way.
		if err := session.use(ctx, session.database); err != nil {
			return target, "", err, nil
		}
		executeStartedAt := time.Now()
		executeErr := h.executeMySQLShadowTableDDL(ctx, readonlyDB, session, stmt, rewrittenSQL, sourceTable, metadata, rules, &target.findings)
		if timings != nil {
			timings.executeDDL += time.Since(executeStartedAt)
		}
		if executeErr != nil {
			return target, rewrittenSQL, nil, executeErr
		}
		return target, rewrittenSQL, nil, nil
	case *tidbast.AlterDatabaseStmt, *tidbast.DropDatabaseStmt:
		_, explicitDatabase, _, err := rewriteMySQLDDLForShadow(stmt, selectedDatabase)
		if err != nil {
			return target, "", err, nil
		}
		sourceDatabase := explicitDatabase
		if sourceDatabase == "" {
			sourceDatabase = selectedDatabase
		}
		if sourceDatabase == "" {
			return target, "", fmt.Errorf("database_name is required for database validation"), nil
		}
		session, cleanup, err := cloneMySQLDatabaseToShadow(ctx, readonlyDB, metaDB, sourceDatabase, timings)
		if err != nil {
			return target, "", err, nil
		}
		defer func() {
			cleanupStartedAt := time.Now()
			cleanup()
			if timings != nil {
				timings.cleanup += time.Since(cleanupStartedAt)
			}
		}()
		rewrittenSQL, _, _, err := rewriteMySQLDDLForShadow(stmt, session.database)
		if err != nil {
			return target, "", err, nil
		}
		executeStartedAt := time.Now()
		executeErr := session.exec(ctx, rewrittenSQL)
		if timings != nil {
			timings.executeDDL += time.Since(executeStartedAt)
		}
		if executeErr != nil {
			return target, rewrittenSQL, nil, executeErr
		}
		return target, rewrittenSQL, nil, nil
	case *tidbast.CreateDatabaseStmt:
		_, explicitDatabase, _, err := rewriteMySQLDDLForShadow(stmt, selectedDatabase)
		if err != nil {
			return target, "", err, nil
		}
		if explicitDatabase == "" {
			return target, "", fmt.Errorf("CREATE DATABASE target name is empty"), nil
		}
		existenceCheckStartedAt := time.Now()
		exists, err := mysqlDatabaseExists(ctx, readonlyDB, explicitDatabase)
		if timings != nil {
			timings.existenceChecks += time.Since(existenceCheckStartedAt)
		}
		if err != nil {
			return target, "", fmt.Errorf("check database exists failed: %w", err), nil
		}
		if exists {
			return target, "", nil, fmt.Errorf("database %q already exists", explicitDatabase)
		}
		shadowName := generateShadowDatabaseName("shadow_create_db")
		rewrittenSQL, _, _, err := rewriteMySQLDDLForShadow(stmt, shadowName)
		if err != nil {
			return target, "", err, nil
		}
		executeStartedAt := time.Now()
		_, executeErr := metaDB.ExecContext(ctx, rewrittenSQL)
		if timings != nil {
			timings.executeDDL += time.Since(executeStartedAt)
		}
		if executeErr != nil {
			return target, rewrittenSQL, nil, executeErr
		}
		cleanupStartedAt := time.Now()
		dropShadowDatabase(metaDB, shadowName)
		if timings != nil {
			timings.cleanup += time.Since(cleanupStartedAt)
		}
		return target, rewrittenSQL, nil, nil
	default:
		return target, "", unsupportedShadowDDLError(stmt.AST), nil
	}
}

func cloneMySQLDatabaseToShadow(ctx context.Context, readonlyDB *sql.DB, metaDB *sqlx.DB, sourceDatabase string, timings *mysqlShadowValidationTimings) (*mysqlShadowSession, func(), error) {
	listTablesStartedAt := time.Now()
	tables, err := listMySQLBaseTables(ctx, readonlyDB, sourceDatabase)
	if timings != nil {
		timings.listTables += time.Since(listTablesStartedAt)
	}
	if err != nil {
		return nil, nil, err
	}
	cloneTables := make([]mysqlShadowCloneTable, 0, len(tables))
	for _, tableName := range tables {
		cloneTables = append(cloneTables, mysqlShadowCloneTable{
			database: sourceDatabase,
			table:    tableName,
			required: true,
		})
	}
	return cloneMySQLDatabaseTablesToShadow(ctx, readonlyDB, metaDB, sourceDatabase, cloneTables, nil, false, timings)
}

// cloneMySQLDatabaseTablesToShadow returns an open session on the new shadow database.
// With separateDatabases, tables from other source databases go to their own shadow databases;
// otherwise every table lands in the one shadow database (callers whose rewrites assume a single one).
// The cleanup closes the session and drops the databases; it does not touch timings so callers may run it asynchronously.
func cloneMySQLDatabaseTablesToShadow(ctx context.Context, readonlyDB *sql.DB, metaDB *sqlx.DB, sourceDatabase string, tables []mysqlShadowCloneTable, schemaInfo *mysqlSchemaInfo, separateDatabases bool, timings *mysqlShadowValidationTimings) (*mysqlShadowSession, func(), error) {
	if schemaInfo == nil {
		schemaInfoStartedAt := time.Now()
		loaded, err := loadMySQLSchemaInfo(ctx, readonlyDB, sourceDatabase)
		if timings != nil {
			timings.schemaInfo += time.Since(schemaInfoStartedAt)
		}
		if err != nil {
			return nil, nil, err
		}
		schemaInfo = loaded
	}
	shadowName := generateShadowDatabaseName(sourceDatabase)
	createSQL := fmt.Sprintf("CREATE DATABASE %s CHARACTER SET %s COLLATE %s", quoteMySQLIdentifier(shadowName), quoteMySQLIdentifier(schemaInfo.charset), quoteMySQLIdentifier(schemaInfo.collation))
	shadowCreateStartedAt := time.Now()
	_, err := metaDB.ExecContext(ctx, createSQL)
	if timings != nil {
		timings.shadowCreate += time.Since(shadowCreateStartedAt)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("create shadow database failed: %w", err)
	}
	session, err := openMySQLShadowSession(ctx, metaDB, shadowName)
	if err != nil {
		dropShadowDatabase(metaDB, shadowName)
		return nil, nil, fmt.Errorf("open shadow session failed: %w", err)
	}
	session.separate = separateDatabases
	session.sourceDatabase = sourceDatabase
	session.schemaInfo = *schemaInfo
	session.shadows = map[string]string{}
	session.created = []string{shadowName}
	cleanup := session.dropAll

	seen := make(map[string]bool, len(tables))
	clones := make([]mysqlShadowCloneTable, 0, len(tables))
	for _, table := range tables {
		tableDatabase := strings.TrimSpace(table.database)
		if tableDatabase == "" {
			tableDatabase = sourceDatabase
		}
		tableName := strings.TrimSpace(table.table)
		if tableName == "" {
			continue
		}
		key := tableDatabase + "." + tableName
		if seen[key] {
			continue
		}
		seen[key] = true
		clones = append(clones, mysqlShadowCloneTable{database: tableDatabase, table: tableName, required: table.required})
	}

	// Reading the source and creating in the shadow overlap: one goroutine reads SHOW CREATE TABLE
	// sequentially (source concurrency stays at one query) while this goroutine creates tables in order,
	// so errors are still reported for the first failing table in sequence.
	loaded, stopLoading := loadMySQLCreateTableSQLs(ctx, readonlyDB, clones)
	for result := range loaded {
		if timings != nil {
			timings.loadCreateTable += result.duration
		}
		if result.err != nil {
			if !result.table.required && isMySQLMissingTableError(result.err) {
				continue
			}
			stopLoading()
			cleanup()
			return nil, nil, result.err
		}
		cloneTableStartedAt := time.Now()
		shadow, cloneErr := session.shadowFor(ctx, result.table.database)
		if cloneErr == nil {
			cloneErr = session.use(ctx, shadow)
		}
		if cloneErr == nil {
			cloneErr = session.exec(ctx, result.createSQL)
		}
		if timings != nil {
			timings.cloneTables += time.Since(cloneTableStartedAt)
		}
		if cloneErr != nil {
			stopLoading()
			cleanup()
			return nil, nil, fmt.Errorf("clone table %s failed: %w", result.table.table, cloneErr)
		}
	}
	// Release the clone connection before returning: callers run statements one connection at a time.
	session.endBurst()
	return session, cleanup, nil
}

// dropShadowDatabase logs a failed drop because nothing reclaims the database afterwards;
// it must then be removed by hand (docs/how-to/troubleshoot-operations.md).
func dropShadowDatabase(metaDB *sqlx.DB, shadowName string) {
	if _, err := metaDB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+quoteMySQLIdentifier(shadowName)); err != nil {
		slog.Warn("drop shadow database failed", "shadow_database", shadowName, "err", err)
	}
}

type mysqlLoadedCreateTable struct {
	table     mysqlShadowCloneTable
	createSQL string
	err       error
	duration  time.Duration
}

// loadMySQLCreateTableSQLs streams SHOW CREATE TABLE results in table order from a single goroutine.
// stop ends loading early and returns only after the goroutine has exited; it is idempotent.
func loadMySQLCreateTableSQLs(ctx context.Context, readonlyDB *sql.DB, tables []mysqlShadowCloneTable) (<-chan mysqlLoadedCreateTable, func()) {
	results := make(chan mysqlLoadedCreateTable)
	stopped := make(chan struct{})
	go func() {
		defer close(results)
		for _, table := range tables {
			select {
			case <-stopped:
				return
			default:
			}
			result := mysqlLoadedCreateTable{table: table}
			startedAt := time.Now()
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						result.err = fmt.Errorf("load create table for %s panicked: %v", table.table, recovered)
					}
				}()
				result.createSQL, result.err = loadMySQLCreateTableSQL(ctx, readonlyDB, table.database, table.table)
			}()
			result.duration = time.Since(startedAt)
			select {
			case results <- result:
			case <-stopped:
				return
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(stopped)
			for range results {
			}
		})
	}
	return results, stop
}

func mysqlDDLShadowCloneTables(stmt sqlparse.ParsedStatement, selectedDatabase string) ([]mysqlShadowCloneTable, error) {
	switch ddl := stmt.AST.(type) {
	case *tidbast.CreateTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("CREATE TABLE target is empty")
		}
		items := make([]mysqlShadowCloneTable, 0, 1)
		if ddl.ReferTable != nil {
			items = append(items, mysqlShadowCloneTableForName(ddl.ReferTable, selectedDatabase, true))
		}
		items = append(items, mysqlCreateTableReferenceClones(ddl, selectedDatabase)...)
		return items, nil
	case *tidbast.AlterTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("ALTER TABLE target is empty")
		}
		items := []mysqlShadowCloneTable{mysqlShadowCloneTableForName(ddl.Table, selectedDatabase, true)}
		items = append(items, mysqlAlterTableReferenceClones(ddl, selectedDatabase)...)
		return items, nil
	case *tidbast.DropTableStmt:
		items := make([]mysqlShadowCloneTable, 0, len(ddl.Tables))
		for _, table := range ddl.Tables {
			if table == nil {
				continue
			}
			items = append(items, mysqlShadowCloneTableForName(table, selectedDatabase, !ddl.IfExists))
		}
		return items, nil
	case *tidbast.TruncateTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("TRUNCATE TABLE target is empty")
		}
		return []mysqlShadowCloneTable{mysqlShadowCloneTableForName(ddl.Table, selectedDatabase, true)}, nil
	case *tidbast.RenameTableStmt:
		items := make([]mysqlShadowCloneTable, 0, len(ddl.TableToTables)*2)
		for _, tablePair := range ddl.TableToTables {
			if tablePair == nil {
				continue
			}
			if tablePair.OldTable != nil {
				items = append(items, mysqlShadowCloneTableForName(tablePair.OldTable, selectedDatabase, true))
			}
			if tablePair.NewTable != nil {
				items = append(items, mysqlShadowCloneTableForName(tablePair.NewTable, selectedDatabase, false))
			}
		}
		return items, nil
	default:
		return nil, nil
	}
}

func mysqlDDLShadowCloneTablesForStatements(statements []sqlparse.ParsedStatement, selectedDatabase string) ([]mysqlShadowCloneTable, error) {
	items := make([]mysqlShadowCloneTable, 0)
	for _, stmt := range statements {
		nextItems, err := mysqlDDLShadowCloneTables(stmt, selectedDatabase)
		if err != nil {
			return nil, err
		}
		items = append(items, nextItems...)
	}
	return items, nil
}

func mysqlDDLShadowCloneTablesForValidStatements(ctx context.Context, db *sql.DB, statements []sqlparse.ParsedStatement, selectedDatabase string) ([]mysqlShadowCloneTable, map[int]error, *mysqlSchemaInfo, error) {
	items := make([]mysqlShadowCloneTable, 0)
	validationErrors := make(map[int]error, len(statements))
	checksByStatement := make(map[int][]mysqlDDLTableExistenceCheck, len(statements))
	allChecks := make([]mysqlDDLTableExistenceCheck, 0)
	for _, stmt := range statements {
		if !isMySQLTableScopedDDL(stmt) {
			continue
		}
		checks, err := mysqlDDLTableExistenceChecks(stmt, selectedDatabase)
		if err != nil {
			return nil, validationErrors, nil, err
		}
		checksByStatement[stmt.Seq] = checks
		allChecks = append(allChecks, checks...)
	}

	schemaInfo, existence, absent, metadataErr := loadMySQLDDLSourceMetadata(ctx, db, selectedDatabase, allChecks)
	if metadataErr != nil {
		for _, stmt := range statements {
			if isMySQLTableScopedDDL(stmt) {
				validationErrors[stmt.Seq] = fmt.Errorf("check table exists failed: %w", metadataErr)
			}
		}
		return items, validationErrors, nil, nil
	}
	for _, stmt := range statements {
		if isMySQLTableScopedDDL(stmt) {
			if err := validateMySQLDDLTableExistenceFromMetadata(checksByStatement[stmt.Seq], existence); err != nil {
				validationErrors[stmt.Seq] = err
				continue
			}
		}
		nextItems, err := mysqlDDLShadowCloneTables(stmt, selectedDatabase)
		if err != nil {
			return nil, validationErrors, nil, err
		}
		for _, item := range nextItems {
			// An optional table known to be absent would only cost a failing SHOW CREATE TABLE on the source.
			if !item.required && absent[mysqlDDLMetadataKey(item.database, item.table)] {
				continue
			}
			items = append(items, item)
		}
	}
	if len(items) > 0 && schemaInfo == nil {
		return items, validationErrors, nil, fmt.Errorf("target database %q does not exist", selectedDatabase)
	}
	return items, validationErrors, schemaInfo, nil
}

func isMySQLTableScopedDDL(stmt sqlparse.ParsedStatement) bool {
	switch stmt.AST.(type) {
	case *tidbast.CreateTableStmt, *tidbast.AlterTableStmt, *tidbast.DropTableStmt, *tidbast.TruncateTableStmt, *tidbast.RenameTableStmt:
		return true
	default:
		return false
	}
}

func mysqlDDLTableExistenceChecks(stmt sqlparse.ParsedStatement, selectedDatabase string) ([]mysqlDDLTableExistenceCheck, error) {
	switch ddl := stmt.AST.(type) {
	case *tidbast.CreateTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("CREATE TABLE target is empty")
		}
		items := []mysqlDDLTableExistenceCheck{
			mysqlTableExistenceCheckForName(ddl.Table, selectedDatabase, mysqlTableMustNotExist, ddl.IfNotExists),
		}
		if ddl.ReferTable != nil {
			items = append(items, mysqlTableExistenceCheckForName(ddl.ReferTable, selectedDatabase, mysqlTableMustExist, false))
		}
		items = append(items, mysqlCreateTableReferenceExistenceChecks(ddl, selectedDatabase)...)
		return items, nil
	case *tidbast.AlterTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("ALTER TABLE target is empty")
		}
		items := []mysqlDDLTableExistenceCheck{
			mysqlTableExistenceCheckForName(ddl.Table, selectedDatabase, mysqlTableMustExist, false),
		}
		items = append(items, mysqlAlterTableReferenceExistenceChecks(ddl, selectedDatabase)...)
		return items, nil
	case *tidbast.DropTableStmt:
		items := make([]mysqlDDLTableExistenceCheck, 0, len(ddl.Tables))
		for _, table := range ddl.Tables {
			if table == nil {
				continue
			}
			items = append(items, mysqlTableExistenceCheckForName(table, selectedDatabase, mysqlTableMustExist, ddl.IfExists))
		}
		return items, nil
	case *tidbast.TruncateTableStmt:
		if ddl.Table == nil {
			return nil, fmt.Errorf("TRUNCATE TABLE target is empty")
		}
		return []mysqlDDLTableExistenceCheck{
			mysqlTableExistenceCheckForName(ddl.Table, selectedDatabase, mysqlTableMustExist, false),
		}, nil
	case *tidbast.RenameTableStmt:
		items := make([]mysqlDDLTableExistenceCheck, 0, len(ddl.TableToTables)*2)
		for _, tablePair := range ddl.TableToTables {
			if tablePair == nil {
				continue
			}
			if tablePair.OldTable != nil {
				items = append(items, mysqlTableExistenceCheckForName(tablePair.OldTable, selectedDatabase, mysqlTableMustExist, false))
			}
			if tablePair.NewTable != nil {
				items = append(items, mysqlTableExistenceCheckForName(tablePair.NewTable, selectedDatabase, mysqlTableMustNotExist, false))
			}
		}
		return items, nil
	default:
		return nil, nil
	}
}

// loadMySQLDDLSourceMetadata returns base-table existence per target, plus the targets whose
// database exists but which have no object of any type (table or view) under that name.
func loadMySQLDDLSourceMetadata(ctx context.Context, db *sql.DB, selectedDatabase string, checks []mysqlDDLTableExistenceCheck) (*mysqlSchemaInfo, map[string]bool, map[string]bool, error) {
	type metadataTarget struct {
		database string
		table    string
	}
	targets := make([]metadataTarget, 0, len(checks)+1)
	seen := make(map[string]bool, len(checks)+1)
	addTarget := func(databaseName, tableName string) {
		databaseName = strings.TrimSpace(databaseName)
		tableName = strings.TrimSpace(tableName)
		if databaseName == "" {
			return
		}
		key := mysqlDDLMetadataKey(databaseName, tableName)
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, metadataTarget{database: databaseName, table: tableName})
	}
	hasSelectedDatabase := false
	for _, check := range checks {
		addTarget(check.database, check.table)
		if strings.TrimSpace(check.database) == strings.TrimSpace(selectedDatabase) {
			hasSelectedDatabase = true
		}
	}
	if !hasSelectedDatabase {
		addTarget(selectedDatabase, "")
	}
	if len(targets) == 0 {
		return nil, map[string]bool{}, map[string]bool{}, nil
	}

	parts := make([]string, 0, len(targets))
	args := make([]any, 0, len(targets)*6)
	for _, target := range targets {
		parts = append(parts, `SELECT ? AS requested_database, ? AS requested_table,
			(SELECT DEFAULT_CHARACTER_SET_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?) AS charset_name,
			(SELECT DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?) AS collation_name,
			EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND TABLE_TYPE = 'BASE TABLE') AS table_exists,
			EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?) AS object_exists`)
		args = append(args, target.database, target.table, target.database, target.database, target.database, target.table, target.database, target.table)
	}
	rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "), args...)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()

	existence := make(map[string]bool, len(targets))
	absent := make(map[string]bool, len(targets))
	var selectedSchemaInfo *mysqlSchemaInfo
	for rows.Next() {
		var databaseName string
		var tableName string
		var charset sql.NullString
		var collation sql.NullString
		var exists bool
		var objectExists bool
		if err := rows.Scan(&databaseName, &tableName, &charset, &collation, &exists, &objectExists); err != nil {
			return nil, nil, nil, err
		}
		existence[mysqlDDLMetadataKey(databaseName, tableName)] = exists
		// A missing database must keep its SHOW CREATE TABLE so the review still reports it.
		if charset.Valid && tableName != "" && !objectExists {
			absent[mysqlDDLMetadataKey(databaseName, tableName)] = true
		}
		if databaseName == selectedDatabase && charset.Valid && collation.Valid {
			selectedSchemaInfo = &mysqlSchemaInfo{charset: charset.String, collation: collation.String}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return selectedSchemaInfo, existence, absent, nil
}

func validateMySQLDDLTableExistenceFromMetadata(checks []mysqlDDLTableExistenceCheck, existence map[string]bool) error {
	for _, check := range checks {
		if strings.TrimSpace(check.database) == "" || strings.TrimSpace(check.table) == "" {
			return fmt.Errorf("table name is empty")
		}
		exists := existence[mysqlDDLMetadataKey(check.database, check.table)]
		switch check.expectation {
		case mysqlTableMustExist:
			if !exists && !check.optional {
				return fmt.Errorf("table %q does not exist", check.table)
			}
		case mysqlTableMustNotExist:
			if exists && !check.optional {
				return fmt.Errorf("table %q already exists", check.table)
			}
		}
	}
	return nil
}

func mysqlDDLMetadataKey(databaseName, tableName string) string {
	return databaseName + "\x00" + tableName
}

func mysqlTableExistenceCheckForName(table *tidbast.TableName, selectedDatabase string, expectation mysqlTableExistenceExpectation, optional bool) mysqlDDLTableExistenceCheck {
	databaseName := table.Schema.O
	if strings.TrimSpace(databaseName) == "" {
		databaseName = selectedDatabase
	}
	return mysqlDDLTableExistenceCheck{
		database:    databaseName,
		table:       table.Name.O,
		expectation: expectation,
		optional:    optional,
	}
}

func mysqlShadowCloneTableForName(table *tidbast.TableName, selectedDatabase string, required bool) mysqlShadowCloneTable {
	databaseName := table.Schema.O
	if strings.TrimSpace(databaseName) == "" {
		databaseName = selectedDatabase
	}
	return mysqlShadowCloneTable{
		database: databaseName,
		table:    table.Name.O,
		required: required,
	}
}

func mysqlCreateTableReferenceExistenceChecks(ddl *tidbast.CreateTableStmt, selectedDatabase string) []mysqlDDLTableExistenceCheck {
	items := make([]mysqlDDLTableExistenceCheck, 0)
	for _, clone := range mysqlCreateTableReferenceClones(ddl, selectedDatabase) {
		items = append(items, mysqlDDLTableExistenceCheck{
			database:    clone.database,
			table:       clone.table,
			expectation: mysqlTableMustExist,
		})
	}
	return items
}

func mysqlAlterTableReferenceExistenceChecks(ddl *tidbast.AlterTableStmt, selectedDatabase string) []mysqlDDLTableExistenceCheck {
	items := make([]mysqlDDLTableExistenceCheck, 0)
	for _, clone := range mysqlAlterTableReferenceClones(ddl, selectedDatabase) {
		items = append(items, mysqlDDLTableExistenceCheck{
			database:    clone.database,
			table:       clone.table,
			expectation: mysqlTableMustExist,
		})
	}
	return items
}

func mysqlCreateTableReferenceClones(ddl *tidbast.CreateTableStmt, selectedDatabase string) []mysqlShadowCloneTable {
	return mysqlShadowCloneTablesForNames(mysqlCreateTableReferenceTables(ddl), selectedDatabase)
}

func mysqlAlterTableReferenceClones(ddl *tidbast.AlterTableStmt, selectedDatabase string) []mysqlShadowCloneTable {
	return mysqlShadowCloneTablesForNames(mysqlAlterTableReferenceTables(ddl), selectedDatabase)
}

func mysqlShadowCloneTablesForNames(tables []*tidbast.TableName, selectedDatabase string) []mysqlShadowCloneTable {
	items := make([]mysqlShadowCloneTable, 0, len(tables))
	for _, table := range tables {
		items = append(items, mysqlShadowCloneTableForName(table, selectedDatabase, true))
	}
	return items
}

// mysqlCreateTableReferenceTables lists the foreign key parent tables of a CREATE TABLE.
func mysqlCreateTableReferenceTables(ddl *tidbast.CreateTableStmt) []*tidbast.TableName {
	tables := make([]*tidbast.TableName, 0)
	for _, column := range ddl.Cols {
		if column == nil {
			continue
		}
		for _, option := range column.Options {
			if option != nil && option.Refer != nil && option.Refer.Table != nil {
				tables = append(tables, option.Refer.Table)
			}
		}
	}
	for _, constraint := range ddl.Constraints {
		if constraint != nil && constraint.Refer != nil && constraint.Refer.Table != nil {
			tables = append(tables, constraint.Refer.Table)
		}
	}
	return tables
}

// mysqlAlterTableReferenceTables lists the foreign key parent tables an ALTER TABLE adds.
func mysqlAlterTableReferenceTables(ddl *tidbast.AlterTableStmt) []*tidbast.TableName {
	tables := make([]*tidbast.TableName, 0)
	for _, spec := range ddl.Specs {
		if spec == nil {
			continue
		}
		for _, column := range spec.NewColumns {
			if column == nil {
				continue
			}
			for _, option := range column.Options {
				if option != nil && option.Refer != nil && option.Refer.Table != nil {
					tables = append(tables, option.Refer.Table)
				}
			}
		}
		if spec.Constraint != nil && spec.Constraint.Refer != nil && spec.Constraint.Refer.Table != nil {
			tables = append(tables, spec.Constraint.Refer.Table)
		}
		for _, constraint := range spec.NewConstraints {
			if constraint != nil && constraint.Refer != nil && constraint.Refer.Table != nil {
				tables = append(tables, constraint.Refer.Table)
			}
		}
	}
	return tables
}

// mysqlDDLShadowReferenceTables lists the tables a table-scoped DDL only reads (the LIKE source and
// foreign key parents). They are cloned into the shadow, so references must point there too.
func mysqlDDLShadowReferenceTables(node tidbast.StmtNode) []*tidbast.TableName {
	switch ddl := node.(type) {
	case *tidbast.CreateTableStmt:
		tables := make([]*tidbast.TableName, 0)
		if ddl.ReferTable != nil {
			tables = append(tables, ddl.ReferTable)
		}
		return append(tables, mysqlCreateTableReferenceTables(ddl)...)
	case *tidbast.AlterTableStmt:
		return mysqlAlterTableReferenceTables(ddl)
	default:
		return nil
	}
}

func isMySQLMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "error 1146") || strings.Contains(message, "doesn't exist")
}

func sanitizeMySQLShadowValidationError(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	lower := strings.ToLower(message)
	if strings.Contains(lower, "create shadow database failed:") && strings.Contains(lower, "access denied") {
		slog.Warn("mysql shadow validation unavailable: create shadow database permission denied", "err", message)
		return "shadow validation is not available because the platform validation database privilege is not configured"
	}
	return message
}

// mysqlShadowSession runs SQL inside shadow databases. It holds a connection only while cloning
// (begin..endBurst), so the clone pays USE / foreign_key_checks setup once; every later operation
// takes its own connection and discards it. A review therefore never holds one connection while
// waiting for another, which would deadlock against the shadow pool's MaxOpenConns.
// database is the shadow of the source database the session was opened for. With separate
// databases, every other source database gets its own shadow database on first use, so
// same-named tables from different source databases cannot collide.
type mysqlShadowSession struct {
	metaDB   *sqlx.DB
	conn     *sql.Conn
	database string
	current  string

	separate       bool
	sourceDatabase string
	schemaInfo     mysqlSchemaInfo
	shadows        map[string]string
	created        []string
}

func openMySQLShadowSession(ctx context.Context, metaDB *sqlx.DB, shadowDatabase string) (*mysqlShadowSession, error) {
	session := &mysqlShadowSession{metaDB: metaDB, database: shadowDatabase, current: shadowDatabase}
	conn, err := session.openConn(ctx)
	if err != nil {
		return nil, err
	}
	session.conn = conn
	return session, nil
}

// openConn takes a pool connection prepared for shadow DDL: the current shadow database as
// default and foreign_key_checks off.
func (s *mysqlShadowSession) openConn(ctx context.Context) (*sql.Conn, error) {
	conn, err := s.metaDB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	for _, statement := range []string{"USE " + quoteMySQLIdentifier(s.current), "SET foreign_key_checks = 0"} {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			discardMySQLShadowConn(conn)
			return nil, err
		}
	}
	return conn, nil
}

// discardMySQLShadowConn closes the connection instead of returning it to the pool: metaDB may be
// the platform database, and a failed restore would leak foreign_key_checks = 0 or temporary
// tables created by reviewed SQL into unrelated platform queries.
func discardMySQLShadowConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

// endBurst releases the clone connection; later operations open their own.
func (s *mysqlShadowSession) endBurst() {
	if s.conn != nil {
		discardMySQLShadowConn(s.conn)
		s.conn = nil
	}
}

// withConn runs fn on the clone connection during the burst, otherwise on a fresh connection.
func (s *mysqlShadowSession) withConn(ctx context.Context, fn func(*sql.Conn) error) error {
	if s.conn != nil {
		return fn(s.conn)
	}
	conn, err := s.openConn(ctx)
	if err != nil {
		return err
	}
	defer discardMySQLShadowConn(conn)
	return fn(conn)
}

func (s *mysqlShadowSession) exec(ctx context.Context, sqlText string) error {
	return s.withConn(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, sqlText)
		return err
	})
}

func (s *mysqlShadowSession) explain(ctx context.Context, sqlText string) error {
	return s.withConn(ctx, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx, "EXPLAIN "+sqlText)
		if err != nil {
			return err
		}
		return rows.Close()
	})
}

// shadowFor returns the shadow database standing in for sourceDatabase, creating it on first use.
func (s *mysqlShadowSession) shadowFor(ctx context.Context, sourceDatabase string) (string, error) {
	if !s.separate || sourceDatabase == "" || sourceDatabase == s.sourceDatabase {
		return s.database, nil
	}
	if shadow, ok := s.shadows[sourceDatabase]; ok {
		return shadow, nil
	}
	shadow := generateShadowDatabaseName(sourceDatabase)
	createSQL := fmt.Sprintf("CREATE DATABASE %s CHARACTER SET %s COLLATE %s", quoteMySQLIdentifier(shadow), quoteMySQLIdentifier(s.schemaInfo.charset), quoteMySQLIdentifier(s.schemaInfo.collation))
	if err := s.exec(ctx, createSQL); err != nil {
		return "", fmt.Errorf("create shadow database failed: %w", err)
	}
	s.shadows[sourceDatabase] = shadow
	s.created = append(s.created, shadow)
	return shadow, nil
}

// use sets the default database; unqualified names (such as cloned CREATE TABLE output) resolve against it.
func (s *mysqlShadowSession) use(ctx context.Context, shadowDatabase string) error {
	if s.current == shadowDatabase {
		return nil
	}
	if s.conn != nil {
		if _, err := s.conn.ExecContext(ctx, "USE "+quoteMySQLIdentifier(shadowDatabase)); err != nil {
			return err
		}
	}
	s.current = shadowDatabase
	return nil
}

// dropAll removes every shadow database the session created. During a burst it drops on the clone
// connection, then releases it before retrying failures on the pool, so it never waits on itself.
func (s *mysqlShadowSession) dropAll() {
	remaining := s.created
	if s.conn != nil {
		failed := make([]string, 0)
		for _, name := range s.created {
			if _, err := s.conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+quoteMySQLIdentifier(name)); err != nil {
				failed = append(failed, name)
			}
		}
		remaining = failed
	}
	s.endBurst()
	for _, name := range remaining {
		dropShadowDatabase(s.metaDB, name)
	}
}

func rewriteMySQLDDLForShadow(stmt sqlparse.ParsedStatement, shadowDatabase string) (rewrittenSQL string, explicitDatabase string, needsClone bool, err error) {
	node, ok := stmt.AST.(tidbast.StmtNode)
	if !ok || node == nil {
		return "", "", false, fmt.Errorf("mysql ddl AST is unavailable")
	}

	switch ddl := node.(type) {
	case *tidbast.CreateTableStmt, *tidbast.AlterTableStmt, *tidbast.DropTableStmt, *tidbast.TruncateTableStmt, *tidbast.RenameTableStmt:
		for _, table := range mysqlDDLShadowTargetTables(node) {
			table.Schema = tidbast.NewCIStr(shadowDatabase)
		}
		return restoreMySQLNode(node), "", true, nil
	case *tidbast.AlterDatabaseStmt:
		needsClone = true
		explicitDatabase = ddl.Name.O
		ddl.AlterDefaultDatabase = false
		ddl.Name = tidbast.NewCIStr(shadowDatabase)
		return restoreMySQLNode(ddl), explicitDatabase, needsClone, nil
	case *tidbast.DropDatabaseStmt:
		needsClone = true
		explicitDatabase = ddl.Name.O
		ddl.Name = tidbast.NewCIStr(shadowDatabase)
		return restoreMySQLNode(ddl), explicitDatabase, needsClone, nil
	case *tidbast.CreateDatabaseStmt:
		explicitDatabase = ddl.Name.O
		ddl.Name = tidbast.NewCIStr(shadowDatabase)
		return restoreMySQLNode(ddl), explicitDatabase, false, nil
	default:
		return "", "", false, unsupportedShadowDDLError(node)
	}
}

// unsupportedShadowDDLError explains why a DDL statement cannot be reviewed. Index statements get the
// rewrite that works: tickets take index changes as ALTER TABLE, which is what the algorithm probe and
// gh-ost / pt-osc operate on.
func unsupportedShadowDDLError(node any) error {
	tableName := func(table *tidbast.TableName) string {
		if table == nil {
			return "<table>"
		}
		return table.Name.O
	}
	switch ddl := node.(type) {
	case *tidbast.CreateIndexStmt:
		return fmt.Errorf("CREATE INDEX is not supported in tickets. Rewrite it as ALTER TABLE %s ADD INDEX %s (...), so the platform can check how it will run and choose gh-ost / pt-osc when needed", tableName(ddl.Table), ddl.IndexName)
	case *tidbast.DropIndexStmt:
		return fmt.Errorf("DROP INDEX is not supported in tickets. Rewrite it as ALTER TABLE %s DROP INDEX %s", tableName(ddl.Table), ddl.IndexName)
	}
	return fmt.Errorf("unsupported DDL object for shadow validation")
}

// mysqlDDLShadowTargetTables lists the table names a table-scoped DDL rewrite points at the shadow database.
func mysqlDDLShadowTargetTables(node tidbast.StmtNode) []*tidbast.TableName {
	tables := make([]*tidbast.TableName, 0)
	switch ddl := node.(type) {
	case *tidbast.CreateTableStmt:
		tables = append(tables, ddl.Table)
	case *tidbast.AlterTableStmt:
		tables = append(tables, ddl.Table)
	case *tidbast.DropTableStmt:
		tables = append(tables, ddl.Tables...)
	case *tidbast.TruncateTableStmt:
		tables = append(tables, ddl.Table)
	case *tidbast.RenameTableStmt:
		for _, tablePair := range ddl.TableToTables {
			if tablePair == nil {
				continue
			}
			if tablePair.OldTable != nil {
				tables = append(tables, tablePair.OldTable)
			}
			if tablePair.NewTable != nil {
				tables = append(tables, tablePair.NewTable)
			}
		}
	}
	return tables
}

// rewriteMySQLTableDDLForSession points every target and referenced table at the shadow database of
// its own source database (unqualified names belong to selectedDatabase), so cross-database statements
// keep their meaning.
func rewriteMySQLTableDDLForSession(ctx context.Context, stmt sqlparse.ParsedStatement, selectedDatabase string, session *mysqlShadowSession) (string, error) {
	node, ok := stmt.AST.(tidbast.StmtNode)
	if !ok || node == nil {
		return "", fmt.Errorf("mysql ddl AST is unavailable")
	}
	tables := append(mysqlDDLShadowTargetTables(node), mysqlDDLShadowReferenceTables(node)...)
	if err := pointMySQLTablesAtShadow(ctx, tables, nil, selectedDatabase, session); err != nil {
		return "", err
	}
	return restoreMySQLNode(node), nil
}

// pointMySQLTablesAtShadow resolves every name to the shadow of its own source database before
// changing any of them, so a failure leaves the shared AST untouched. Columns only carry a database
// when written as db.table.column; unqualified tables belong to selectedDatabase.
func pointMySQLTablesAtShadow(ctx context.Context, tables []*tidbast.TableName, columns []*tidbast.ColumnName, selectedDatabase string, session *mysqlShadowSession) error {
	tableShadows := make([]string, len(tables))
	for index, table := range tables {
		sourceDatabase := table.Schema.O
		if strings.TrimSpace(sourceDatabase) == "" {
			sourceDatabase = selectedDatabase
		}
		shadow, err := session.shadowFor(ctx, sourceDatabase)
		if err != nil {
			return err
		}
		tableShadows[index] = shadow
	}
	columnShadows := make([]string, len(columns))
	for index, column := range columns {
		shadow, err := session.shadowFor(ctx, column.Schema.O)
		if err != nil {
			return err
		}
		columnShadows[index] = shadow
	}
	for index, table := range tables {
		table.Schema = tidbast.NewCIStr(tableShadows[index])
	}
	for index, column := range columns {
		column.Schema = tidbast.NewCIStr(columnShadows[index])
	}
	return nil
}

func restoreMySQLNode(node tidbast.StmtNode) string {
	var builder strings.Builder
	restoreCtx := tidbformat.NewRestoreCtx(tidbformat.DefaultRestoreFlags, &builder)
	if err := node.Restore(restoreCtx); err != nil {
		return ""
	}
	return strings.TrimSpace(builder.String())
}

func inferDDLObjectType(stmt sqlparse.ParsedStatement) string {
	switch stmt.AST.(type) {
	case *tidbast.CreateDatabaseStmt, *tidbast.AlterDatabaseStmt, *tidbast.DropDatabaseStmt:
		return "database"
	case *tidbast.CreateTableStmt, *tidbast.AlterTableStmt, *tidbast.DropTableStmt, *tidbast.TruncateTableStmt:
		return "table"
	case *tidbast.RenameTableStmt:
		return "table"
	default:
		return "unknown"
	}
}

func inferReviewObjectType(stmt sqlparse.ParsedStatement) string {
	switch stmt.Kind {
	case sqlparse.StatementKindInsert, sqlparse.StatementKindUpdate, sqlparse.StatementKindDelete, sqlparse.StatementKindMerge:
		return "table"
	default:
		return inferDDLObjectType(stmt)
	}
}

func loadMySQLSchemaInfo(ctx context.Context, db *sql.DB, databaseName string) (*mysqlSchemaInfo, error) {
	var info mysqlSchemaInfo
	err := db.QueryRowContext(ctx,
		`SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME
		 FROM information_schema.SCHEMATA
		 WHERE SCHEMA_NAME = ?`,
		databaseName,
	).Scan(&info.charset, &info.collation)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("target database %q does not exist", databaseName)
	}
	if err != nil {
		return nil, fmt.Errorf("load database schema info failed: %w", err)
	}
	return &info, nil
}

func listMySQLBaseTables(ctx context.Context, db *sql.DB, databaseName string) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT TABLE_NAME
		 FROM information_schema.TABLES
		 WHERE TABLE_SCHEMA = ?
		   AND TABLE_TYPE = 'BASE TABLE'
		 ORDER BY TABLE_NAME`,
		databaseName,
	)
	if err != nil {
		return nil, fmt.Errorf("list base tables failed: %w", err)
	}
	defer rows.Close()

	items := make([]string, 0)
	for rows.Next() {
		var tableName string
		if err := rows.Scan(&tableName); err != nil {
			return nil, err
		}
		items = append(items, tableName)
	}
	return items, rows.Err()
}

func loadMySQLCreateTableSQL(ctx context.Context, db *sql.DB, databaseName, tableName string) (string, error) {
	query := fmt.Sprintf("SHOW CREATE TABLE %s.%s", quoteMySQLIdentifier(databaseName), quoteMySQLIdentifier(tableName))
	var name string
	var createSQL string
	if err := db.QueryRowContext(ctx, query).Scan(&name, &createSQL); err != nil {
		return "", fmt.Errorf("load create table for %s failed: %w", tableName, err)
	}
	return createSQL, nil
}

func mysqlDatabaseExists(ctx context.Context, db *sql.DB, databaseName string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*)
		 FROM information_schema.SCHEMATA
		 WHERE SCHEMA_NAME = ?`,
		databaseName,
	).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func generateShadowDatabaseName(seed string) string {
	return formatShadowDatabaseName(seed, nextShadowDatabaseMillis())
}

var lastShadowDatabaseMillis atomic.Int64

// nextShadowDatabaseMillis returns a strictly increasing millisecond timestamp, so concurrent reviews
// (or two source databases sharing a 20-character prefix) never generate the same shadow database
// name within this process. The platform runs as a single replica.
func nextShadowDatabaseMillis() int64 {
	for {
		last := lastShadowDatabaseMillis.Load()
		next := time.Now().UTC().UnixMilli()
		if next <= last {
			next = last + 1
		}
		if lastShadowDatabaseMillis.CompareAndSwap(last, next) {
			return next
		}
	}
}

func formatShadowDatabaseName(seed string, millis int64) string {
	normalized := strings.ToLower(strings.TrimSpace(seed))
	normalized = strings.ReplaceAll(normalized, "-", "_")
	normalized = strings.ReplaceAll(normalized, ".", "_")
	if normalized == "" {
		normalized = "shadow"
	}
	if len(normalized) > 20 {
		normalized = normalized[:20]
	}
	return fmt.Sprintf("shadow_%s_%d", normalized, millis)
}

func splitRedisTicketCommands(sqlContent string) []string {
	lines := strings.Split(sqlContent, "\n")
	items := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		items = append(items, trimmed)
	}
	return items
}

func redisTicketExecutionRows(ticketID uint64, sqlContent string) []model.TicketExecution {
	commands := splitRedisTicketCommands(sqlContent)
	rows := make([]model.TicketExecution, 0, len(commands))
	for index, commandLine := range commands {
		rows = append(rows, model.TicketExecution{
			TicketID: ticketID,
			Seq:      index + 1,
			SQLStmt:  commandLine,
		})
	}
	return rows
}

func parseRedisDatabaseIndex(databaseName *string) (int, error) {
	value := strings.TrimSpace(nullableStringValue(databaseName))
	if value == "" {
		return 0, fmt.Errorf("database_name is required")
	}
	index, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("redis database index must be an integer")
	}
	if index < 0 || index > 15 {
		return 0, fmt.Errorf("redis database index must be between 0 and 15")
	}
	return index, nil
}

func (h *TicketHandler) runTicketRedisCommands(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions) {
	ctx := context.Background()
	executorName, err := h.lookupUsername(ctx, executorID)
	if err != nil {
		executorName = ""
	}
	if opts.Automated {
		executorName = "workflow automation"
	}

	conn, err := h.dbConns.GetByID(ctx, *ticket.DBConnectionID)
	if err != nil || conn == nil {
		h.finishTicket(ctx, ticket.ID, model.TicketStatusFailed, "redis connection not found")
		return
	}

	resolvedConn, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		h.finishTicket(ctx, ticket.ID, model.TicketStatusFailed, "resolve redis credential failed")
		return
	}

	dbIndex, err := parseRedisDatabaseIndex(ticket.DatabaseName)
	if err != nil {
		h.finishTicket(ctx, ticket.ID, model.TicketStatusFailed, err.Error())
		return
	}

	notificationActorID := &executorID
	if opts.Automated {
		notificationActorID = &opts.ReviewerID
	}
	if err := h.tickets.EnsureExecutions(ctx, ticket.ID, redisTicketExecutionRows(ticket.ID, ticket.SQLContent)); err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "prepare redis executions failed: "+err.Error())
		return
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "load redis executions failed: "+err.Error())
		return
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)

	finalStatus := model.TicketStatusCompleted
	for _, execRow := range executions {
		commandLine := strings.TrimSpace(execRow.SQLStmt)
		if execRow.Status != "pending" {
			if execRow.Status == "failed" || execRow.Status == "stopped" {
				finalStatus = model.TicketStatusFailed
				break
			}
			continue
		}

		current, err := h.tickets.GetByID(ctx, ticket.ID)
		if err == nil && current != nil && current.Status == model.TicketStatusStopped {
			return
		}

		ok, err := h.tickets.MarkExecutionRunningIfPending(ctx, execRow.ID)
		if err != nil {
			msg := err.Error()
			_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, nil, nil, &msg)
			finalStatus = model.TicketStatusFailed
			h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
			break
		}
		if !ok {
			currentExec, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
			if currentExec != nil && (currentExec.Status == "failed" || currentExec.Status == "stopped") {
				finalStatus = model.TicketStatusFailed
				break
			}
			continue
		}
		h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)

		cmd, args, parseErr := sqlreview.ParseRedisCommand(commandLine)
		if parseErr != nil {
			msg := parseErr.Error()
			_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, nil, nil, &msg)
			finalStatus = model.TicketStatusFailed
			h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
			break
		}
		ifaces := make([]interface{}, len(args))
		for i, arg := range args {
			if cmd == "EXPIRE" && i == 1 {
				if seconds, err := strconv.Atoi(arg); err == nil {
					ifaces[i] = seconds
				} else {
					ifaces[i] = arg
				}
				continue
			}
			ifaces[i] = arg
		}

		statementCtx, cancel := context.WithCancel(ctx)
		queryID := ticketExecutionQueryID(execRow.ID)
		if h.activeExecutions != nil {
			if canceled := h.activeExecutions.register(queryID, activeSQLQuery{
				UserID:       executorID,
				ConnectionID: resolvedConn.ID,
				TicketID:     ticket.ID,
				DBType:       "redis",
				Statement:    commandLine,
				Conn:         resolvedConn,
				Cancel:       cancel,
				RegisteredAt: time.Now(),
			}); canceled {
				cancel()
				_ = h.tickets.MarkExecutionStopped(ctx, execRow.ID, "manually stopped")
				finalStatus = model.TicketStatusFailed
				h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
				h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
				break
			}
		}

		startedAt := time.Now()
		_, execErr := pool.RedisGlobal().DoInDB(statementCtx, pool.RedisConnOptions{
			ConnID:   resolvedConn.ID,
			Host:     resolvedConn.Host,
			Port:     resolvedConn.Port,
			Username: resolvedConn.Username,
			Password: password,
			DB:       dbIndex,
			SSLMode:  resolvedConn.SSLMode,
		}, append([]interface{}{cmd}, ifaces...)...)
		if h.activeExecutions != nil {
			h.activeExecutions.remove(queryID)
		}
		cancel()
		durationMs := time.Since(startedAt).Milliseconds()
		currentExec, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
		if currentExec != nil && currentExec.Status == "stopped" {
			finalStatus = model.TicketStatusFailed
			h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
			break
		}
		if execErr != nil && execErr != redis.Nil {
			msg := execErr.Error()
			_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, nil, &durationMs, &msg)
			finalStatus = model.TicketStatusFailed
			h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
			break
		}
		_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, nil, &durationMs, nil)
		h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
	}

	h.finishTicket(ctx, ticket.ID, finalStatus, "")

	actionType := "ticket_execute_complete"
	if finalStatus == model.TicketStatusFailed {
		actionType = "ticket_execute_failed"
	}
	if opts.Automated {
		actionType = "workflow_auto_execute_complete"
		if finalStatus != model.TicketStatusCompleted {
			actionType = "workflow_auto_execute_failed"
		}
	}
	details := map[string]any{"status": string(finalStatus)}
	if opts.Automated {
		details["automated"] = true
		details["reviewer_id"] = opts.ReviewerID
		details["workflow_rule_name"] = opts.WorkflowRuleName
		if opts.WorkflowRuleID != nil {
			details["workflow_rule_id"] = *opts.WorkflowRuleID
		}
	}
	auditActorID := &executorID
	if opts.Automated {
		auditActorID = &opts.ReviewerID
	}
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      auditActorID,
		ActorName:    executorName,
		ActionType:   actionType,
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      details,
	})

	if finalStatus == model.TicketStatusCompleted {
		detail := "工單已執行完成。"
		if opts.Automated {
			detail = "Workflow Rule 已自動執行完成。"
		}
		h.dispatchTicketNotification(ctx, ticket, ticketEventCompleted, notificationActorID, detail)
	} else if opts.Automated {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "Workflow Rule 自動執行失敗，請 DBA/Admin 查看 execution log 並重新處理。")
	} else {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, &executorID, "工單執行失敗，請查看 execution log。")
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
}

func buildParserReviewItems(statements []sqlparse.ParsedStatement) []ticketReviewItem {
	items := make([]ticketReviewItem, 0, len(statements))
	for _, stmt := range statements {
		items = append(items, buildParserPassReviewItem(stmt.Seq, stmt.RawSQL, string(stmt.Kind), inferReviewObjectType(stmt)))
	}
	return items
}

func buildStaticValidationItems(statements []sqlparse.ParsedStatement, ruleMap map[string]bool, ruleSeverity map[string]string) []ticketReviewItem {
	// Tables created by earlier statements of this ticket: nothing uses them yet, so DDL on them blocks nobody.
	postgresCreated := map[string]bool{}
	staticRuleNames := []string{"dml_no_where", "ddl_no_comment", "require_utf8mb4", "require_innodb", "require_primary_key", "prohibit_foreign_key", "prohibit_stored_procedure", "prohibit_view", "prohibit_reserved_column_name"}
	items := make([]ticketReviewItem, 0, len(statements))
	for _, stmt := range statements {
		var issues model.ReviewIssues
		status := "pass"
		for _, ruleName := range staticRuleNames {
			if !ruleMap[ruleName] {
				continue
			}
			ruleIssues := sqlreview.RunStaticChecksParsed(stmt, map[string]bool{ruleName: true})
			if len(ruleIssues) == 0 {
				continue
			}
			for _, issue := range ruleIssues {
				issues = append(issues, withReviewSeverity(ruleSeverity[ruleName], issue))
			}
			status = strongestReviewStatus(status, configuredReviewStatus(ruleSeverity[ruleName]))
		}
		if node, ok := stmt.AST.(tidbast.StmtNode); ok {
			for _, ruleName := range sqlreview.MySQLStandardStaticRuleNames {
				if !ruleMap[ruleName] {
					continue
				}
				ruleIssues := sqlreview.RunMySQLStandardCheck(ruleName, node)
				if len(ruleIssues) == 0 {
					continue
				}
				for _, issue := range ruleIssues {
					issues = append(issues, withReviewSeverity(ruleSeverity[ruleName], issue))
				}
				status = strongestReviewStatus(status, configuredReviewStatus(ruleSeverity[ruleName]))
			}
		}
		if node, ok := stmt.AST.(*pg_query.Node); ok && node != nil {
			if ruleMap[sqlreview.PostgresBlockingDDLRule] {
				ruleIssues := sqlreview.PostgresBlockingDDLIssues(node, postgresCreated)
				for _, issue := range ruleIssues {
					issues = append(issues, withReviewSeverity(ruleSeverity[sqlreview.PostgresBlockingDDLRule], issue))
				}
				if len(ruleIssues) > 0 {
					status = strongestReviewStatus(status, configuredReviewStatus(ruleSeverity[sqlreview.PostgresBlockingDDLRule]))
				}
			}
			if created := sqlreview.PostgresCreatedTable(node); created != "" {
				postgresCreated[created] = true
			}
		}
		items = append(items, buildValidationReviewItemWithStatus(stmt.Seq, stmt.RawSQL, validationMethodStaticRule, nil, string(stmt.Kind), inferReviewObjectType(stmt), 0, status, issues))
	}
	return items
}

func buildBatchValidationErrorItems(statements []sqlparse.ParsedStatement, method string, stage *string, statementKind, objectType, message string) []ticketReviewItem {
	items := make([]ticketReviewItem, 0, len(statements))
	for _, stmt := range statements {
		items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, method, stage, statementKind, objectType, 0, []string{message}))
	}
	return items
}

func buildParserPassReviewItem(seq int, stmt, statementKind, objectType string) ticketReviewItem {
	return ticketReviewItem{
		Seq:           seq,
		SQLStmt:       stmt,
		Phase:         reviewPhaseParser,
		StatementKind: optionalTrimmedString(statementKind),
		ObjectType:    optionalTrimmedString(objectType),
		Status:        "pass",
	}
}

func buildParserErrorReviewItem(seq int, stmt, message string) ticketReviewItem {
	item := ticketReviewItem{
		Seq:     seq,
		SQLStmt: stmt,
		Phase:   reviewPhaseParser,
		Status:  "error",
		Message: optionalTrimmedString(message),
	}
	if item.Message != nil {
		item.Issues = plainReviewIssues(*item.Message)
	}
	return item
}

// buildValidationReviewItem reports plain, untranslatable messages (system and MySQL errors) as errors.
func buildValidationReviewItem(seq int, stmt, method string, stage *string, statementKind, objectType string, scanRows int64, messages []string) ticketReviewItem {
	status := "pass"
	if len(messages) > 0 {
		status = "error"
	}
	return buildValidationReviewItemWithStatus(seq, stmt, method, stage, statementKind, objectType, scanRows, status, plainReviewIssues(messages...))
}

func buildValidationReviewItemWithStatus(seq int, stmt, method string, stage *string, statementKind, objectType string, scanRows int64, status string, issues model.ReviewIssues) ticketReviewItem {
	item := ticketReviewItem{
		Seq:              seq,
		SQLStmt:          stmt,
		Phase:            reviewPhaseValidation,
		ValidationStage:  stage,
		StatementKind:    optionalTrimmedString(statementKind),
		ObjectType:       optionalTrimmedString(objectType),
		ValidationMethod: optionalTrimmedString(method),
		ScanRows:         scanRows,
		Status:           status,
	}
	if len(issues) > 0 {
		item.Issues = issues
		item.Message = issues.Message()
	}
	return item
}

func configuredReviewStatus(severity string) string {
	if severity == "warning" {
		return "warn"
	}
	return "error"
}

// withReviewSeverity marks a rule finding with the rule's configured severity (warning → warn, else error).
func withReviewSeverity(severity string, issue model.ReviewIssue) model.ReviewIssue {
	issue.Level = configuredReviewStatus(severity)
	return issue
}

// buildPostgresDropDatabaseItems checks DROP DATABASE on PostgreSQL. The ticket runs connected to its selected
// database, which PostgreSQL cannot drop, so that is refused. Other sessions connected to the target make the
// statement fail unless it carries WITH (FORCE), so that is a warning.
func buildPostgresDropDatabaseItems(statements []sqlparse.ParsedStatement, selectedDatabase string) []ticketReviewItem {
	var items []ticketReviewItem
	for _, stmt := range statements {
		name, force, ok := sqlparse.PostgresDroppedDatabase(stmt.AST)
		if !ok {
			continue
		}
		var issue model.ReviewIssue
		status := "warn"
		switch {
		case selectedDatabase != "" && name == selectedDatabase:
			status = "error"
			issue = model.ReviewIssue{Level: "error", Code: "pg_drop_database.connected_database", Params: map[string]any{"database": name},
				Text: fmt.Sprintf("DROP DATABASE %s removes the database this ticket is connected to, which PostgreSQL does not allow; choose another database (for example postgres) on the ticket and submit it again", name)}
		case !force:
			issue = model.ReviewIssue{Level: "warn", Code: "pg_drop_database.active_sessions", Params: map[string]any{"database": name},
				Text: fmt.Sprintf("DROP DATABASE %s fails while other sessions are connected to it; check pg_stat_activity first, or add WITH (FORCE) to end those sessions (PostgreSQL 13 and later)", name)}
		default:
			continue
		}
		items = append(items, buildValidationReviewItemWithStatus(stmt.Seq, stmt.RawSQL, validationMethodTicketPolicy, nil, string(stmt.Kind), inferReviewObjectType(stmt), 0, status, model.ReviewIssues{issue}))
	}
	return items
}

// plainReviewIssues wraps messages that have no translation code; they are shown as written.
func plainReviewIssues(messages ...string) model.ReviewIssues {
	issues := make(model.ReviewIssues, 0, len(messages))
	for _, message := range messages {
		issues = append(issues, model.ReviewIssue{Text: message})
	}
	return issues
}

// strongestReviewStatus shares reviewStatusRank with mergeReviewOutcome so tickets and Change Plans order
// severities identically.
func strongestReviewStatus(current, next string) string {
	switch max(reviewStatusRank(current), reviewStatusRank(next)) {
	case 2:
		return "error"
	case 1:
		return "warn"
	}
	return "pass"
}

func stringPtr(value string) *string {
	return &value
}
