package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/go-sql-driver/mysql"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

// Shadow-table checks for MySQL table DDL. They need the table as it exists, so they run around the shadow
// execution instead of in the AST-only static rules:
//   - ddl_table_rebuild: MySQL itself picks the algorithm. The DDL is executed on the empty shadow clone with
//     ALGORITHM=INSTANT, then INPLACE/LOCK=NONE, INPLACE/LOCK=SHARED, COPY; unsupported algorithms are
//     rejected immediately (1845/1846), so the first success is what MySQL would use without a clause. A
//     changed InnoDB TABLE_ID shows the table was rebuilt (needs PROCESS on the shadow account).
//   - index rules compare the shadow table's indexes before and after the DDL, so ALTER ... ADD INDEX is
//     judged against the indexes that already exist, and only indexes this DDL adds are reported.

const (
	defaultRebuildRowThreshold      = 5_000_000
	defaultMaxIndexCount            = 6
	defaultMaxCompositeIndexColumns = 5
	defaultMaxTextIndexPrefixLength = 20

	mysqlErrAlterOperationNotSupported       = 1845
	mysqlErrAlterOperationNotSupportedReason = 1846
	mysqlErrSpecificAccessDenied             = 1227
)

// mysqlShadowIndexRuleNames are evaluated from shadow index metadata.
var mysqlShadowIndexRuleNames = []string{"max_index_count", "max_composite_index_columns", "prohibit_redundant_index", "max_text_index_prefix_length"}

// reviewRuleConfig is the enabled rule set with per-rule severity and threshold.
type reviewRuleConfig struct {
	enabled   map[string]bool
	severity  map[string]string
	threshold map[string]int64
}

func (c reviewRuleConfig) thresholdOr(ruleName string, fallback int64) int64 {
	if value, ok := c.threshold[ruleName]; ok && value > 0 {
		return value
	}
	return fallback
}

func (c reviewRuleConfig) anyEnabled(names ...string) bool {
	for _, name := range names {
		if c.enabled[name] {
			return true
		}
	}
	return false
}

type shadowIndex struct {
	name      string
	nonUnique bool
	indexType string
	columns   []string // "col" or "col(prefix)" in index order
	parts     []shadowIndexPart
}

type shadowIndexPart struct {
	column string
	prefix int64
}

type shadowColumn struct {
	dataType string
	// The fields below feed the column change check (ticket_review_ddl_column_change.go).
	columnType        string // full type, e.g. "varchar(100)", "int unsigned", "decimal(10,2)"
	nullable          bool
	charset           string
	collation         string
	datetimePrecision int64
}

type shadowTableState struct {
	indexes  map[string]shadowIndex
	columns  map[string]shadowColumn
	tableIDs []int64
	idErr    error
}

type ddlAlgorithmProbe struct {
	algorithm string // INSTANT | INPLACE | COPY
	lock      string // NONE | SHARED | "" (default)
}

// ddlStandardFindings is attached to the shadow execute-stage review item.
type ddlStandardFindings struct {
	issues model.ReviewIssues
	status string
}

func (f *ddlStandardFindings) add(rules reviewRuleConfig, ruleName string, issue model.ReviewIssue) {
	f.issues = append(f.issues, withReviewSeverity(rules.severity[ruleName], issue))
	f.status = strongestReviewStatus(f.status, configuredReviewStatus(rules.severity[ruleName]))
}

// note adds an informational line (no severity), such as how the DDL will be executed.
func (f *ddlStandardFindings) note(issue model.ReviewIssue) {
	issue.Level = "note"
	f.issues = append(f.issues, issue)
}

// executeMySQLShadowTableDDL runs a table DDL on the shadow clone, applying the shadow-based standard rules
// when enabled. With none enabled it is exactly the previous plain execution.
func (h *TicketHandler) executeMySQLShadowTableDDL(
	ctx context.Context,
	readonlyDB *sql.DB,
	session *mysqlShadowSession,
	stmt sqlparse.ParsedStatement,
	rewrittenSQL string,
	sourceTable reviewTableTarget,
	metadata *reviewTableMetadata,
	rules reviewRuleConfig,
	findings *ddlStandardFindings,
) error {
	alter, isAlter := stmt.AST.(*tidbast.AlterTableStmt)
	_, isCreate := stmt.AST.(*tidbast.CreateTableStmt)
	// Statements on existing partitions (DROP, TRUNCATE, ADD PARTITION...) always run natively and the tools
	// cannot run them, so there is no mode to advise on; the rebuild check would also misread a dropped
	// partition as a rebuilt table. They run on the shadow as written.
	probeAlgorithm := isAlter && rules.enabled["ddl_table_rebuild"] && !onlineddl.PartitionNativeOnly(stmt.RawSQL)
	checkIndexes := (isAlter || isCreate) && rules.anyEnabled(mysqlShadowIndexRuleNames...)
	if !probeAlgorithm && !checkIndexes {
		return session.exec(ctx, rewrittenSQL)
	}
	shadowTables := mysqlDDLShadowTargetTables(stmt.AST.(tidbast.StmtNode))
	if len(shadowTables) == 0 || shadowTables[0] == nil {
		return session.exec(ctx, rewrittenSQL)
	}
	shadowDatabase, shadowTable := shadowTables[0].Schema.O, shadowTables[0].Name.O
	if shadowDatabase == "" {
		shadowDatabase = session.current
	}

	before := &shadowTableState{indexes: map[string]shadowIndex{}, columns: map[string]shadowColumn{}}
	if isAlter {
		state, err := loadShadowTableState(ctx, session, shadowDatabase, shadowTable, probeAlgorithm)
		if err != nil {
			return session.exec(ctx, rewrittenSQL)
		}
		before = state
	}

	var probe *ddlAlgorithmProbe
	if probeAlgorithm {
		var err error
		probe, err = probeMySQLAlterAlgorithm(ctx, session, alter, rewrittenSQL)
		if err != nil {
			return err
		}
	} else if err := session.exec(ctx, rewrittenSQL); err != nil {
		return err
	}

	after, err := loadShadowTableState(ctx, session, shadowDatabase, shadowTable, probeAlgorithm)
	if err != nil {
		return nil
	}
	if probe != nil {
		h.evaluateTableRebuild(ctx, readonlyDB, session, alter, probe, before, after, sourceTable, metadata, rules, findings)
		evaluateColumnChanges(alter, before, after, findings)
	}
	if checkIndexes {
		evaluateShadowIndexRules(before, after, rules, findings)
	}
	return nil
}

// probeMySQLAlterAlgorithm executes the ALTER on the shadow clone with the strongest algorithm MySQL accepts.
// The user's own ALGORITHM/LOCK clauses are ignored for the probe (prohibit_ddl_algorithm_lock reports them).
func probeMySQLAlterAlgorithm(ctx context.Context, session *mysqlShadowSession, alter *tidbast.AlterTableStmt, rewrittenSQL string) (*ddlAlgorithmProbe, error) {
	original := alter.Specs
	defer func() { alter.Specs = original }()
	base := make([]*tidbast.AlterTableSpec, 0, len(original))
	for _, spec := range original {
		if spec != nil && spec.Tp != tidbast.AlterTableAlgorithm && spec.Tp != tidbast.AlterTableLock {
			base = append(base, spec)
		}
	}
	attempts := []struct {
		algorithm tidbast.AlgorithmType
		lock      tidbast.LockType
		label     ddlAlgorithmProbe
	}{
		{tidbast.AlgorithmTypeInstant, tidbast.LockTypeDefault, ddlAlgorithmProbe{algorithm: "INSTANT"}},
		{tidbast.AlgorithmTypeInplace, tidbast.LockTypeNone, ddlAlgorithmProbe{algorithm: "INPLACE", lock: "NONE"}},
		{tidbast.AlgorithmTypeInplace, tidbast.LockTypeShared, ddlAlgorithmProbe{algorithm: "INPLACE", lock: "SHARED"}},
		{tidbast.AlgorithmTypeCopy, tidbast.LockTypeDefault, ddlAlgorithmProbe{algorithm: "COPY"}},
	}
	for _, attempt := range attempts {
		// The clauses go first: after a partition clause MySQL rejects them as a syntax error (it reads
		// "DROP PARTITION p1, ALGORITHM = INSTANT" as one more partition name, and nothing may follow
		// PARTITION BY / REMOVE PARTITIONING), so such statements were never probed. In front they are
		// accepted for every ALTER and mean the same.
		specs := []*tidbast.AlterTableSpec{{Tp: tidbast.AlterTableAlgorithm, Algorithm: attempt.algorithm}}
		if attempt.lock != tidbast.LockTypeDefault {
			specs = append(specs, &tidbast.AlterTableSpec{Tp: tidbast.AlterTableLock, LockType: attempt.lock})
		}
		alter.Specs = append(specs, base...)
		err := session.exec(ctx, restoreMySQLNode(alter))
		if err == nil {
			label := attempt.label
			return &label, nil
		}
		if !isMySQLAlgorithmNotSupported(err) {
			// A real DDL error: report it exactly as the plain statement fails, as before the probe existed.
			if plainErr := session.exec(ctx, rewrittenSQL); plainErr != nil {
				return nil, plainErr
			}
			return nil, nil
		}
	}
	return nil, session.exec(ctx, rewrittenSQL)
}

func isMySQLAlgorithmNotSupported(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && (mysqlErr.Number == mysqlErrAlterOperationNotSupported || mysqlErr.Number == mysqlErrAlterOperationNotSupportedReason)
}

func (h *TicketHandler) evaluateTableRebuild(
	ctx context.Context,
	readonlyDB *sql.DB,
	session *mysqlShadowSession,
	alter *tidbast.AlterTableStmt,
	probe *ddlAlgorithmProbe,
	before, after *shadowTableState,
	sourceTable reviewTableTarget,
	metadata *reviewTableMetadata,
	rules reviewRuleConfig,
	findings *ddlStandardFindings,
) {
	rows := tableRowCount(ctx, readonlyDB, sourceTable, metadata)
	// The row count is shown in the review table's rows column, so the messages no longer repeat it.
	threshold := rules.thresholdOr("ddl_table_rebuild", defaultRebuildRowThreshold)

	rebuild, rebuildKnown := tableIDsChanged(before, after)
	instantLimitReached := false
	if probe.algorithm == "INSTANT" && alterAddsOrDropsColumns(alter) && metadata != nil && metadata.instantRowVersions != nil &&
		*metadata.instantRowVersions >= model.MySQLInstantRowVersionLimit {
		// The empty shadow clone starts at 0 versions; the real table at the limit falls back to a rebuild.
		instantLimitReached = true
		rebuild, rebuildKnown = true, true
	}

	// Every non-INSTANT execution is reported so DBAs see how the DDL will run; gh-ost / pt-osc is
	// recommended for COPY (writes are blocked throughout) and for INPLACE on tables above the threshold.
	switch {
	case probe.algorithm == "COPY":
		findings.add(rules, "ddl_table_rebuild", model.ReviewIssue{
			Code:   "ddl_table_rebuild.copy",
			Params: map[string]any{"rows": rows},
			Text:   "原生預計執行方式：COPY，執行期間擋住寫入，建議改用 gh-ost / pt-osc 執行",
		})
	case probe.algorithm == "INPLACE" || instantLimitReached:
		// params mirror the message parts so the UI can compose the same sentence in another language.
		params := map[string]any{"lock": lockLabel(probe), "rows": rows, "threshold": threshold}
		var detail string
		switch {
		case instantLimitReached:
			params["detail"], params["versions"], params["limit"] = "instant_limit", *metadata.instantRowVersions, model.MySQLInstantRowVersionLimit
			detail = fmt.Sprintf("此表 INSTANT 次數已達 %d/%d，MySQL 會改為重建整張表", *metadata.instantRowVersions, model.MySQLInstantRowVersionLimit)
		case rebuild:
			params["detail"] = "rebuild"
			detail = fmt.Sprintf("LOCK=%s，重建整張表", lockLabel(probe))
		case !rebuildKnown:
			params["detail"] = "rebuild_unknown"
			detail = fmt.Sprintf("LOCK=%s，無法判斷是否重建表", lockLabel(probe))
		default:
			params["detail"] = "no_rebuild"
			detail = fmt.Sprintf("LOCK=%s，不重建表", lockLabel(probe))
		}
		message := fmt.Sprintf("原生預計執行方式：INPLACE（%s）", detail)
		switch {
		case rows == nil:
			params["advice"] = "rows_unknown"
			message += fmt.Sprintf("。無法取得表列數，超過 %d 列時建議改用 gh-ost / pt-osc 執行", threshold)
		case *rows > threshold:
			params["advice"] = "over_threshold"
			message += fmt.Sprintf("，超過 %d 列門檻，建議改用 gh-ost / pt-osc 執行", threshold)
		}
		findings.add(rules, "ddl_table_rebuild", model.ReviewIssue{Code: "ddl_table_rebuild.inplace", Params: params, Text: message})
	default:
		findings.note(model.ReviewIssue{Code: "ddl_algorithm.instant", Text: "原生預計執行方式：INSTANT"})
	}
	if note := mysqlVersionMismatchNote(ctx, readonlyDB, session); note.Text != "" {
		findings.note(note)
	}
}

func lockLabel(probe *ddlAlgorithmProbe) string {
	if probe.lock == "" {
		return "DEFAULT"
	}
	return probe.lock
}

// tableRowCount prefers the metadata snapshot. Without one it reads the target's estimate from
// information_schema and stores rows and size (data + index, as the snapshot counts it) back into metadata,
// so the review table shows the same numbers the rule used instead of blanks.
func tableRowCount(ctx context.Context, readonlyDB *sql.DB, table reviewTableTarget, metadata *reviewTableMetadata) *int64 {
	if metadata != nil && metadata.rowCount != nil {
		return metadata.rowCount
	}
	if readonlyDB == nil || table.database == "" || table.table == "" {
		return nil
	}
	var rows, size sql.NullInt64
	err := readonlyDB.QueryRowContext(ctx, `SELECT TABLE_ROWS, DATA_LENGTH + INDEX_LENGTH FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, table.database, table.table).Scan(&rows, &size)
	if errors.Is(err, sql.ErrNoRows) {
		// Not in the target yet: created by an earlier Change Plan statement, so it is empty. (Ordinary tickets
		// reject DDL on a table that does not exist yet before reaching this point.)
		empty := int64(0)
		return &empty
	}
	if err != nil || !rows.Valid {
		return nil
	}
	value := rows.Int64
	if metadata != nil {
		metadata.rowCount = &value
		if size.Valid {
			bytes := size.Int64
			metadata.dataSizeBytes = &bytes
		}
	}
	return &value
}

// mysqlVersionMismatchNote flags that the algorithm was decided on the shadow server's MySQL version.
func mysqlVersionMismatchNote(ctx context.Context, readonlyDB *sql.DB, session *mysqlShadowSession) model.ReviewIssue {
	var target, shadow string
	if readonlyDB == nil || readonlyDB.QueryRowContext(ctx, "SELECT VERSION()").Scan(&target) != nil {
		return model.ReviewIssue{}
	}
	if session.withConn(ctx, func(conn *sql.Conn) error { return conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&shadow) }) != nil {
		return model.ReviewIssue{}
	}
	if mysqlBaseVersion(target) == mysqlBaseVersion(shadow) {
		return model.ReviewIssue{}
	}
	return model.ReviewIssue{
		Code:   "ddl_algorithm.version_mismatch",
		Params: map[string]any{"shadow": mysqlBaseVersion(shadow), "target": mysqlBaseVersion(target)},
		Text:   fmt.Sprintf("注意：執行方式以平台 MySQL %s 判斷，目標為 %s，版本不同時結果可能有差異", mysqlBaseVersion(shadow), mysqlBaseVersion(target)),
	}
}

func mysqlBaseVersion(version string) string {
	if index := strings.IndexAny(version, "-_"); index > 0 {
		return version[:index]
	}
	return version
}

func alterAddsOrDropsColumns(alter *tidbast.AlterTableStmt) bool {
	for _, spec := range alter.Specs {
		if spec != nil && (spec.Tp == tidbast.AlterTableAddColumns || spec.Tp == tidbast.AlterTableDropColumn) {
			return true
		}
	}
	return false
}

// tableIDsChanged reports a rebuild when any InnoDB table (or partition) that existed before the DDL got a
// new TABLE_ID. known is false when TABLE_IDs could not be read.
func tableIDsChanged(before, after *shadowTableState) (rebuild bool, known bool) {
	if before.idErr != nil || after.idErr != nil || len(before.tableIDs) == 0 {
		return false, false
	}
	remaining := map[int64]bool{}
	for _, id := range after.tableIDs {
		remaining[id] = true
	}
	for _, id := range before.tableIDs {
		if !remaining[id] {
			return true, true
		}
	}
	return false, true
}

func loadShadowTableState(ctx context.Context, session *mysqlShadowSession, database, table string, withTableIDs bool) (*shadowTableState, error) {
	state := &shadowTableState{indexes: map[string]shadowIndex{}, columns: map[string]shadowColumn{}}
	err := session.withConn(ctx, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx, `SELECT INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COALESCE(COLUMN_NAME, ''), COALESCE(SUB_PART, 0)
			FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX`, database, table)
		if err != nil {
			return err
		}
		for rows.Next() {
			var name, indexType, column string
			var nonUnique int
			var prefix int64
			if err := rows.Scan(&name, &nonUnique, &indexType, &column, &prefix); err != nil {
				rows.Close()
				return err
			}
			index := state.indexes[name]
			index.name, index.nonUnique, index.indexType = name, nonUnique == 1, indexType
			label := strings.ToLower(column)
			if column == "" {
				label = "(expression)"
			}
			if prefix > 0 {
				label = fmt.Sprintf("%s(%d)", label, prefix)
			}
			index.columns = append(index.columns, label)
			index.parts = append(index.parts, shadowIndexPart{column: strings.ToLower(column), prefix: prefix})
			state.indexes[name] = index
		}
		if err := rows.Close(); err != nil {
			return err
		}
		columnRows, err := conn.QueryContext(ctx, `SELECT COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE,
			COALESCE(CHARACTER_SET_NAME, ''), COALESCE(COLLATION_NAME, ''), COALESCE(DATETIME_PRECISION, 0)
			FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, database, table)
		if err != nil {
			return err
		}
		for columnRows.Next() {
			var name, dataType, columnType, nullable, charset, collation string
			var datetimePrecision int64
			if err := columnRows.Scan(&name, &dataType, &columnType, &nullable, &charset, &collation, &datetimePrecision); err != nil {
				columnRows.Close()
				return err
			}
			state.columns[strings.ToLower(name)] = shadowColumn{
				dataType:          strings.ToLower(dataType),
				columnType:        strings.ToLower(columnType),
				nullable:          strings.EqualFold(nullable, "YES"),
				charset:           strings.ToLower(charset),
				collation:         strings.ToLower(collation),
				datetimePrecision: datetimePrecision,
			}
		}
		if err := columnRows.Close(); err != nil {
			return err
		}
		if withTableIDs {
			state.tableIDs, state.idErr = loadInnoDBTableIDs(ctx, conn, database, table)
		}
		return nil
	})
	return state, err
}

func loadInnoDBTableIDs(ctx context.Context, conn *sql.Conn, database, table string) ([]int64, error) {
	name := encodeInnoDBIdentifier(database) + "/" + encodeInnoDBIdentifier(table)
	rows, err := conn.QueryContext(ctx, `SELECT TABLE_ID FROM information_schema.INNODB_TABLES WHERE NAME = ? OR NAME LIKE ?`, name, strings.ReplaceAll(name, "_", `\_`)+`#p#%`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// encodeInnoDBIdentifier mirrors MySQL's file-name encoding used in INNODB_TABLES.NAME (e.g. "-" -> "@002d").
func encodeInnoDBIdentifier(identifier string) string {
	var builder strings.Builder
	for _, r := range identifier {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			builder.WriteRune(r)
			continue
		}
		builder.WriteString(fmt.Sprintf("@%04x", r))
	}
	return builder.String()
}

func evaluateShadowIndexRules(before, after *shadowTableState, rules reviewRuleConfig, findings *ddlStandardFindings) {
	added := map[string]bool{}
	for name, index := range after.indexes {
		if previous, ok := before.indexes[name]; !ok || strings.Join(previous.columns, ",") != strings.Join(index.columns, ",") {
			added[name] = true
		}
	}
	if len(added) == 0 {
		return
	}
	addedNames := make([]string, 0, len(added))
	for name := range added {
		addedNames = append(addedNames, name)
	}
	sort.Strings(addedNames)

	if rules.enabled["max_index_count"] {
		limit := rules.thresholdOr("max_index_count", defaultMaxIndexCount)
		count := 0
		for name := range after.indexes {
			if name != "PRIMARY" {
				count++
			}
		}
		if int64(count) > limit {
			findings.add(rules, "max_index_count", model.ReviewIssue{
				Code:   "max_index_count",
				Params: map[string]any{"count": count, "limit": limit},
				Text:   fmt.Sprintf("表的索引數量（不含主鍵）將達 %d 個，超過建議上限 %d；每個索引都會拖慢寫入", count, limit),
			})
		}
	}
	if rules.enabled["max_composite_index_columns"] {
		limit := rules.thresholdOr("max_composite_index_columns", defaultMaxCompositeIndexColumns)
		for _, name := range addedNames {
			if index := after.indexes[name]; int64(len(index.columns)) > limit {
				findings.add(rules, "max_composite_index_columns", model.ReviewIssue{
					Code:   "max_composite_index_columns",
					Params: map[string]any{"index": name, "columns": len(index.columns), "limit": limit},
					Text:   fmt.Sprintf("索引 %s 有 %d 個欄位，超過建議上限 %d", name, len(index.columns), limit),
				})
			}
		}
	}
	if rules.enabled["max_text_index_prefix_length"] {
		limit := rules.thresholdOr("max_text_index_prefix_length", defaultMaxTextIndexPrefixLength)
		for _, name := range addedNames {
			index := after.indexes[name]
			if index.indexType == "FULLTEXT" {
				continue
			}
			for _, part := range index.parts {
				if isTextOrBlobType(after.columns[part.column].dataType) && part.prefix > limit {
					findings.add(rules, "max_text_index_prefix_length", model.ReviewIssue{
						Code:   "max_text_index_prefix_length",
						Params: map[string]any{"index": name, "column": part.column, "prefix": part.prefix, "limit": limit},
						Text:   fmt.Sprintf("索引 %s 對 TEXT/BLOB 欄位 %s 建了長度 %d 的前綴索引，超過上限 %d", name, part.column, part.prefix, limit),
					})
				}
			}
		}
	}
	if rules.enabled["prohibit_redundant_index"] {
		for _, issue := range redundantIndexIssues(after.indexes, added) {
			findings.add(rules, "prohibit_redundant_index", issue)
		}
	}
}

func isTextOrBlobType(dataType string) bool {
	switch dataType {
	case "tinytext", "text", "mediumtext", "longtext", "tinyblob", "blob", "mediumblob", "longblob":
		return true
	}
	return false
}

// redundantIndexIssues reports a non-unique BTREE index whose columns are a leading prefix of another
// index (including the primary key), when either index is added by this DDL.
func redundantIndexIssues(indexes map[string]shadowIndex, added map[string]bool) []model.ReviewIssue {
	names := make([]string, 0, len(indexes))
	for name := range indexes {
		names = append(names, name)
	}
	sort.Strings(names)
	var issues []model.ReviewIssue
	for _, redundantName := range names {
		redundant := indexes[redundantName]
		if !redundant.nonUnique || redundant.indexType != "BTREE" {
			continue
		}
		for _, coveringName := range names {
			covering := indexes[coveringName]
			if coveringName == redundantName || covering.indexType != "BTREE" || len(covering.columns) < len(redundant.columns) {
				continue
			}
			if !added[redundantName] && !added[coveringName] {
				continue
			}
			if strings.Join(covering.columns[:len(redundant.columns)], ",") != strings.Join(redundant.columns, ",") {
				continue
			}
			// Equal column lists: report the pair once.
			if len(covering.columns) == len(redundant.columns) && covering.nonUnique && coveringName < redundantName {
				continue
			}
			redundantColumns, coveringColumns := strings.Join(redundant.columns, ", "), strings.Join(covering.columns, ", ")
			issues = append(issues, model.ReviewIssue{
				Code:   "prohibit_redundant_index",
				Params: map[string]any{"index": redundantName, "columns": redundantColumns, "covering": coveringName, "coveringColumns": coveringColumns},
				Text:   fmt.Sprintf("索引 %s (%s) 與 %s (%s) 重複或冗餘", redundantName, redundantColumns, coveringName, coveringColumns),
			})
			break
		}
	}
	return issues
}
