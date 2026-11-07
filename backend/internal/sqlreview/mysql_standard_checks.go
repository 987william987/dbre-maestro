package sqlreview

import (
	"fmt"
	"regexp"
	"strings"

	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
	tidbmysql "github.com/pingcap/tidb/pkg/parser/mysql"
)

// MySQL table/column standards from the Acme database development standard. In that standard every
// "禁止" means "prohibited in principle": rules default to warning so a justified exception can still be
// submitted, and DBAs can raise any rule to error on the rule settings page.
//
// Index count/width/redundancy/prefix rules need the table's existing indexes and are evaluated against
// the shadow table after the DDL runs (see the handler's shadow validation), not here.

// MySQLStandardStaticRuleNames lists the AST-only standard rules in evaluation order.
var MySQLStandardStaticRuleNames = []string{
	"prohibit_ddl_algorithm_lock",
	"alter_add_not_null_without_default",
	"require_standard_columns",
	"require_bigint_unsigned_primary_key",
	"require_column_comment",
	"require_column_not_null",
	"prohibit_blob_type",
	"prohibit_float_double_type",
	"prohibit_enum_type",
	"prohibit_timestamp_type",
	"prohibit_utf8mb3",
	"require_table_collation",
	"prohibit_column_charset",
	"naming_lowercase_snake_case",
	"naming_index_prefix",
	"prohibit_reserved_table_name",
}

// RequiredStandardColumns are the columns every business table must have (standard section 1.2).
var RequiredStandardColumns = []string{"id", "db_created_at", "db_updated_at", "is_deleted"}

// StandardTableCollation is the table-level collation every new table must declare (standard section 1.5).
const StandardTableCollation = "utf8mb4_0900_ai_ci"

var snakeCaseIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// RunMySQLStandardCheck evaluates one standard rule against a parsed MySQL statement.
func RunMySQLStandardCheck(ruleName string, node tidbast.StmtNode) []Issue {
	switch ruleName {
	case "prohibit_ddl_algorithm_lock":
		return checkDDLAlgorithmLock(node)
	case "alter_add_not_null_without_default":
		return checkAlterAddNotNullWithoutDefault(node)
	case "require_standard_columns":
		return checkRequireStandardColumns(node)
	case "require_bigint_unsigned_primary_key":
		return checkBigintUnsignedPrimaryKey(node)
	case "require_column_comment":
		return columnIssues(node, "require_column_comment", "欄位 %s 缺少 COMMENT", func(column *tidbast.ColumnDef, _ bool) bool {
			return !hasColumnOption(column, tidbast.ColumnOptionComment)
		})
	case "require_column_not_null":
		return columnIssues(node, "require_column_not_null", "欄位 %s 未宣告 NOT NULL，請給合理預設值並避免 NULL", func(column *tidbast.ColumnDef, primaryKey bool) bool {
			return !primaryKey && !hasColumnOption(column, tidbast.ColumnOptionNotNull) && !hasColumnOption(column, tidbast.ColumnOptionPrimaryKey) && !hasColumnOption(column, tidbast.ColumnOptionGenerated)
		})
	case "prohibit_blob_type":
		return columnIssues(node, "prohibit_blob_type", "欄位 %s 使用 BLOB 類型；檔案或圖片請存物件儲存的路徑或 key", func(column *tidbast.ColumnDef, _ bool) bool { return isBlobColumn(column) })
	case "prohibit_float_double_type":
		return columnIssues(node, "prohibit_float_double_type", "欄位 %s 使用 FLOAT/DOUBLE；金額等需精確計算的數值請用 DECIMAL", func(column *tidbast.ColumnDef, _ bool) bool {
			return column.Tp != nil && (column.Tp.GetType() == tidbmysql.TypeFloat || column.Tp.GetType() == tidbmysql.TypeDouble)
		})
	case "prohibit_enum_type":
		return columnIssues(node, "prohibit_enum_type", "欄位 %s 使用 ENUM；布林與狀態值請用 TINYINT", func(column *tidbast.ColumnDef, _ bool) bool {
			return column.Tp != nil && column.Tp.GetType() == tidbmysql.TypeEnum
		})
	case "prohibit_timestamp_type":
		return columnIssues(node, "prohibit_timestamp_type", "欄位 %s 使用 TIMESTAMP（2038 年到期）；業務時間請用 DATETIME(3)", func(column *tidbast.ColumnDef, _ bool) bool {
			return column.Tp != nil && column.Tp.GetType() == tidbmysql.TypeTimestamp
		})
	case "prohibit_utf8mb3":
		return checkProhibitUTF8MB3(node)
	case "require_table_collation":
		return checkRequireTableCollation(node)
	case "prohibit_column_charset":
		return columnIssues(node, "prohibit_column_charset", "欄位 %s 在欄位層級指定了 charset/collate；原則上沿用表設定，特殊需求（如 utf8mb4_bin）請說明理由", func(column *tidbast.ColumnDef, _ bool) bool { return hasColumnCharset(column) })
	case "naming_lowercase_snake_case":
		return checkLowercaseSnakeCase(node)
	case "naming_index_prefix":
		return checkIndexPrefix(node)
	case "prohibit_reserved_table_name":
		return checkReservedTableName(node)
	}
	return nil
}

func checkDDLAlgorithmLock(node tidbast.StmtNode) []Issue {
	alter, ok := node.(*tidbast.AlterTableStmt)
	if !ok {
		return nil
	}
	for _, spec := range alter.Specs {
		if spec == nil {
			continue
		}
		if (spec.Tp == tidbast.AlterTableAlgorithm && spec.Algorithm != tidbast.AlgorithmTypeDefault) ||
			(spec.Tp == tidbast.AlterTableLock && spec.LockType != tidbast.LockTypeDefault) {
			return []Issue{newIssue("prohibit_ddl_algorithm_lock", "DDL 請勿指定 ALGORITHM / LOCK；請提交標準 DDL，執行方式由 DBA 依平台判斷選擇（指定 INPLACE 反而會讓可用 INSTANT 的變更改走較重的演算法）", nil)}
		}
	}
	return nil
}

func checkAlterAddNotNullWithoutDefault(node tidbast.StmtNode) []Issue {
	alter, ok := node.(*tidbast.AlterTableStmt)
	if !ok {
		return nil
	}
	var issues []Issue
	for _, spec := range alter.Specs {
		if spec == nil || spec.Tp != tidbast.AlterTableAddColumns {
			continue
		}
		for _, column := range spec.NewColumns {
			if hasColumnOption(column, tidbast.ColumnOptionNotNull) &&
				!hasColumnOption(column, tidbast.ColumnOptionDefaultValue) &&
				!hasColumnOption(column, tidbast.ColumnOptionAutoIncrement) &&
				!hasColumnOption(column, tidbast.ColumnOptionGenerated) {
				issues = append(issues, newIssue("alter_add_not_null_without_default", fmt.Sprintf("新增欄位 %s 為 NOT NULL 但沒有 DEFAULT；既有資料列會被填入隱含預設值（0、空字串，日期型別可能直接失敗），請明確給 DEFAULT", column.Name.Name.O), map[string]any{"column": column.Name.Name.O}))
			}
		}
	}
	return issues
}

func isPlainCreateTable(node tidbast.StmtNode) (*tidbast.CreateTableStmt, bool) {
	create, ok := node.(*tidbast.CreateTableStmt)
	if !ok || create.ReferTable != nil || create.Select != nil {
		return nil, false
	}
	return create, true
}

func checkRequireStandardColumns(node tidbast.StmtNode) []Issue {
	create, ok := isPlainCreateTable(node)
	if !ok {
		return nil
	}
	present := map[string]bool{}
	for _, column := range create.Cols {
		present[strings.ToLower(column.Name.Name.O)] = true
	}
	var missing []string
	for _, name := range RequiredStandardColumns {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return []Issue{newIssue("require_standard_columns", "缺少必要欄位："+strings.Join(missing, ", ")+"（每張業務表須有 id、db_created_at、db_updated_at、is_deleted）", map[string]any{"columns": strings.Join(missing, ", ")})}
}

func checkBigintUnsignedPrimaryKey(node tidbast.StmtNode) []Issue {
	create, ok := isPlainCreateTable(node)
	if !ok {
		return nil
	}
	columns := map[string]*tidbast.ColumnDef{}
	firstPrimaryKey := ""
	for _, column := range create.Cols {
		columns[strings.ToLower(column.Name.Name.O)] = column
		if firstPrimaryKey == "" && hasColumnOption(column, tidbast.ColumnOptionPrimaryKey) {
			firstPrimaryKey = strings.ToLower(column.Name.Name.O)
		}
	}
	for _, constraint := range create.Constraints {
		if constraint != nil && constraint.Tp == tidbast.ConstraintPrimaryKey && len(constraint.Keys) > 0 && constraint.Keys[0].Column != nil {
			firstPrimaryKey = strings.ToLower(constraint.Keys[0].Column.Name.O)
			break
		}
	}
	column := columns[firstPrimaryKey]
	if firstPrimaryKey == "" || column == nil || column.Tp == nil {
		return nil
	}
	if column.Tp.GetType() != tidbmysql.TypeLonglong || !tidbmysql.HasUnsignedFlag(column.Tp.GetFlag()) {
		return []Issue{newIssue("require_bigint_unsigned_primary_key.not_bigint", fmt.Sprintf("主鍵欄位 %s 不是 BIGINT UNSIGNED；主鍵請用 BIGINT UNSIGNED AUTO_INCREMENT 或業務遞增 ID，避免隨機 UUID 或字串", column.Name.Name.O), map[string]any{"column": column.Name.Name.O})}
	}
	if !hasColumnOption(column, tidbast.ColumnOptionAutoIncrement) {
		return []Issue{newIssue("require_bigint_unsigned_primary_key.no_auto_increment", fmt.Sprintf("主鍵欄位 %s 未設定 AUTO_INCREMENT；若為業務自行產生的遞增 ID（如 Snowflake），請說明後送審", column.Name.Name.O), map[string]any{"column": column.Name.Name.O})}
	}
	return nil
}

// columnIssues reports every new or redefined column (CREATE TABLE columns, ALTER ADD/MODIFY/CHANGE
// COLUMN) that matches the predicate.
func columnIssues(node tidbast.StmtNode, code, format string, matches func(column *tidbast.ColumnDef, primaryKey bool) bool) []Issue {
	columns, primaryKeys := statementColumns(node)
	var issues []Issue
	for _, column := range columns {
		if column == nil || column.Name == nil {
			continue
		}
		if matches(column, primaryKeys[strings.ToLower(column.Name.Name.O)]) {
			issues = append(issues, newIssue(code, fmt.Sprintf(format, column.Name.Name.O), map[string]any{"column": column.Name.Name.O}))
		}
	}
	return issues
}

func statementColumns(node tidbast.StmtNode) ([]*tidbast.ColumnDef, map[string]bool) {
	primaryKeys := map[string]bool{}
	switch statement := node.(type) {
	case *tidbast.CreateTableStmt:
		for _, constraint := range statement.Constraints {
			if constraint != nil && constraint.Tp == tidbast.ConstraintPrimaryKey {
				for _, key := range constraint.Keys {
					if key != nil && key.Column != nil {
						primaryKeys[strings.ToLower(key.Column.Name.O)] = true
					}
				}
			}
		}
		return statement.Cols, primaryKeys
	case *tidbast.AlterTableStmt:
		var columns []*tidbast.ColumnDef
		for _, spec := range statement.Specs {
			if spec == nil {
				continue
			}
			switch spec.Tp {
			case tidbast.AlterTableAddColumns, tidbast.AlterTableModifyColumn, tidbast.AlterTableChangeColumn:
				columns = append(columns, spec.NewColumns...)
			}
		}
		return columns, primaryKeys
	}
	return nil, primaryKeys
}

func hasColumnOption(column *tidbast.ColumnDef, optionType tidbast.ColumnOptionType) bool {
	if column == nil {
		return false
	}
	for _, option := range column.Options {
		if option != nil && option.Tp == optionType {
			return true
		}
	}
	return false
}

// isBlobColumn distinguishes BLOB from TEXT: the parser marks BLOB-family columns with the binary charset.
func isBlobColumn(column *tidbast.ColumnDef) bool {
	if column == nil || column.Tp == nil {
		return false
	}
	switch column.Tp.GetType() {
	case tidbmysql.TypeTinyBlob, tidbmysql.TypeBlob, tidbmysql.TypeMediumBlob, tidbmysql.TypeLongBlob:
		return strings.EqualFold(column.Tp.GetCharset(), "binary")
	}
	return false
}

// hasColumnCharset ignores the binary charset the parser assigns to BLOB/BINARY/VARBINARY columns.
func hasColumnCharset(column *tidbast.ColumnDef) bool {
	if column == nil {
		return false
	}
	if column.Tp != nil {
		if charset := column.Tp.GetCharset(); charset != "" && !strings.EqualFold(charset, "binary") {
			return true
		}
		if collate := column.Tp.GetCollate(); collate != "" && !strings.EqualFold(collate, "binary") {
			return true
		}
	}
	return hasColumnOption(column, tidbast.ColumnOptionCollate)
}

func isUTF8MB3(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return normalized == "utf8" || normalized == "utf8mb3" || strings.HasPrefix(normalized, "utf8_") || strings.HasPrefix(normalized, "utf8mb3_")
}

func checkProhibitUTF8MB3(node tidbast.StmtNode) []Issue {
	const message = "使用 utf8（utf8mb3，僅 3 bytes、不支援 emoji）；請改用 utf8mb4"
	var issues []Issue
	tableOptionsUseUTF8MB3 := func(options []*tidbast.TableOption) bool {
		for _, option := range options {
			if option != nil && (option.Tp == tidbast.TableOptionCharset || option.Tp == tidbast.TableOptionCollate) && isUTF8MB3(option.StrValue) {
				return true
			}
		}
		return false
	}
	switch statement := node.(type) {
	case *tidbast.CreateTableStmt:
		if tableOptionsUseUTF8MB3(statement.Options) {
			issues = append(issues, newIssue("prohibit_utf8mb3.table", "表"+message, nil))
		}
	case *tidbast.AlterTableStmt:
		for _, spec := range statement.Specs {
			if spec != nil && spec.Tp == tidbast.AlterTableOption && tableOptionsUseUTF8MB3(spec.Options) {
				issues = append(issues, newIssue("prohibit_utf8mb3.table", "表"+message, nil))
				break
			}
		}
	case *tidbast.CreateDatabaseStmt, *tidbast.AlterDatabaseStmt:
		var options []*tidbast.DatabaseOption
		if create, ok := statement.(*tidbast.CreateDatabaseStmt); ok {
			options = create.Options
		} else {
			options = statement.(*tidbast.AlterDatabaseStmt).Options
		}
		for _, option := range options {
			if option != nil && (option.Tp == tidbast.DatabaseOptionCharset || option.Tp == tidbast.DatabaseOptionCollate) && isUTF8MB3(option.Value) {
				issues = append(issues, newIssue("prohibit_utf8mb3.database", "資料庫"+message, nil))
				break
			}
		}
	}
	issues = append(issues, columnIssues(node, "prohibit_utf8mb3.column", "欄位 %s "+message, func(column *tidbast.ColumnDef, _ bool) bool {
		if column.Tp != nil && (isUTF8MB3(column.Tp.GetCharset()) || isUTF8MB3(column.Tp.GetCollate())) {
			return true
		}
		for _, option := range column.Options {
			if option != nil && option.Tp == tidbast.ColumnOptionCollate && isUTF8MB3(option.StrValue) {
				return true
			}
		}
		return false
	})...)
	return issues
}

func checkRequireTableCollation(node tidbast.StmtNode) []Issue {
	create, ok := isPlainCreateTable(node)
	if !ok {
		return nil
	}
	for _, option := range create.Options {
		if option != nil && option.Tp == tidbast.TableOptionCollate {
			if strings.EqualFold(option.StrValue, StandardTableCollation) {
				return nil
			}
			return []Issue{newIssue("require_table_collation.mismatch", fmt.Sprintf("表的 COLLATE 為 %s；請在表層級宣告 COLLATE = %s", option.StrValue, StandardTableCollation), map[string]any{"collation": option.StrValue, "expected": StandardTableCollation})}
		}
	}
	return []Issue{newIssue("require_table_collation.missing", fmt.Sprintf("表未明確宣告排序規則；請在表層級宣告 DEFAULT CHARSET = utf8mb4 COLLATE = %s", StandardTableCollation), map[string]any{"expected": StandardTableCollation})}
}

func checkLowercaseSnakeCase(node tidbast.StmtNode) []Issue {
	var issues []Issue
	kinds := map[string]string{"表": "table", "欄位": "column"}
	check := func(kind, name string) {
		if name != "" && !snakeCaseIdentifier.MatchString(name) {
			issues = append(issues, newIssue("naming_lowercase_snake_case."+kinds[kind], fmt.Sprintf("%s名稱 %s 不符合全小寫加底線的命名規則", kind, name), map[string]any{"name": name}))
		}
	}
	switch statement := node.(type) {
	case *tidbast.CreateTableStmt:
		if statement.Table != nil {
			check("表", statement.Table.Name.O)
		}
	case *tidbast.RenameTableStmt:
		for _, pair := range statement.TableToTables {
			if pair != nil && pair.NewTable != nil {
				check("表", pair.NewTable.Name.O)
			}
		}
	case *tidbast.AlterTableStmt:
		for _, spec := range statement.Specs {
			if spec == nil {
				continue
			}
			if spec.Tp == tidbast.AlterTableRenameTable && spec.NewTable != nil {
				check("表", spec.NewTable.Name.O)
			}
			if spec.Tp == tidbast.AlterTableRenameColumn && spec.NewColumnName != nil {
				check("欄位", spec.NewColumnName.Name.O)
			}
		}
	}
	columns, _ := statementColumns(node)
	for _, column := range columns {
		if column != nil && column.Name != nil {
			check("欄位", column.Name.Name.O)
		}
	}
	return issues
}

func statementIndexConstraints(node tidbast.StmtNode) []*tidbast.Constraint {
	var constraints []*tidbast.Constraint
	switch statement := node.(type) {
	case *tidbast.CreateTableStmt:
		constraints = statement.Constraints
	case *tidbast.AlterTableStmt:
		for _, spec := range statement.Specs {
			if spec != nil && spec.Tp == tidbast.AlterTableAddConstraint && spec.Constraint != nil {
				constraints = append(constraints, spec.Constraint)
			}
		}
	}
	return constraints
}

func checkIndexPrefix(node tidbast.StmtNode) []Issue {
	var issues []Issue
	for _, constraint := range statementIndexConstraints(node) {
		if constraint == nil {
			continue
		}
		var prefix string
		switch constraint.Tp {
		case tidbast.ConstraintKey, tidbast.ConstraintIndex, tidbast.ConstraintFulltext:
			prefix = "idx_"
		case tidbast.ConstraintUniq, tidbast.ConstraintUniqKey, tidbast.ConstraintUniqIndex:
			prefix = "uk_"
		default:
			continue
		}
		name := constraint.Name
		switch {
		case name == "":
			issues = append(issues, newIssue("naming_index_prefix.unnamed", fmt.Sprintf("索引未命名；請明確命名為 %s{欄位}", prefix), map[string]any{"prefix": prefix}))
		case !strings.HasPrefix(name, prefix):
			issues = append(issues, newIssue("naming_index_prefix.wrong_prefix", fmt.Sprintf("索引名稱 %s 應以 %s 開頭", name, prefix), map[string]any{"name": name, "prefix": prefix}))
		}
	}
	return issues
}

func checkReservedTableName(node tidbast.StmtNode) []Issue {
	var names []string
	switch statement := node.(type) {
	case *tidbast.CreateTableStmt:
		if statement.Table != nil {
			names = append(names, statement.Table.Name.O)
		}
	case *tidbast.RenameTableStmt:
		for _, pair := range statement.TableToTables {
			if pair != nil && pair.NewTable != nil {
				names = append(names, pair.NewTable.Name.O)
			}
		}
	case *tidbast.AlterTableStmt:
		for _, spec := range statement.Specs {
			if spec != nil && spec.Tp == tidbast.AlterTableRenameTable && spec.NewTable != nil {
				names = append(names, spec.NewTable.Name.O)
			}
		}
	}
	var issues []Issue
	for _, name := range names {
		if _, reserved := mysqlReservedWords[strings.ToUpper(name)]; reserved {
			issues = append(issues, newIssue("prohibit_reserved_table_name", fmt.Sprintf("禁止使用 MySQL 保留字 %q 作為表名稱", name), map[string]any{"name": name}))
		}
	}
	return issues
}
