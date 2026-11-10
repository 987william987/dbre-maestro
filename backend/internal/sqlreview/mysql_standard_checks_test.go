package sqlreview

import (
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

func standardIssues(t *testing.T, rule, sql string) []string {
	t.Helper()
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sql)
	if err != nil || len(parsed.Statements) != 1 {
		t.Fatalf("parse %q: %v", sql, err)
	}
	// Every rule finding must carry a code: an issue without one cannot be shown in the viewer's language.
	var texts []string
	for _, issue := range RunMySQLStandardCheck(rule, parsed.Statements[0].AST.(tidbast.StmtNode)) {
		if issue.Code == "" {
			t.Fatalf("%s produced an issue without a code: %q", rule, issue.Text)
		}
		texts = append(texts, issue.Text)
	}
	return texts
}

// The table from standard section 1.6 must pass every column/charset rule, otherwise the standard
// contradicts its own example (its nullable business columns are the documented exception below).
const standardCompliantTable = "CREATE TABLE `user_order` (" +
	"`id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主鍵'," +
	"`biz_id` CHAR(26) NOT NULL COMMENT '對外訂單號'," +
	"`total_amount` DECIMAL(19,4) NOT NULL DEFAULT 0.0000 COMMENT '訂單總金額'," +
	"`db_created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT '建立時間'," +
	"`db_updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT '更新時間'," +
	"`is_deleted` TINYINT NOT NULL DEFAULT 0 COMMENT '軟刪除'," +
	"PRIMARY KEY (`id`), UNIQUE KEY `uk_user_orders_biz_id` (`biz_id`), KEY `idx_user_orders_amount` (`total_amount`)" +
	") ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci COMMENT = '使用者訂單表'"

func TestMySQLStandardRulesAcceptCompliantTable(t *testing.T) {
	for _, rule := range MySQLStandardStaticRuleNames {
		if issues := standardIssues(t, rule, standardCompliantTable); len(issues) != 0 {
			t.Fatalf("%s flagged the standard-compliant table: %v", rule, issues)
		}
	}
}

func TestMySQLStandardRulesFlagViolations(t *testing.T) {
	cases := []struct {
		rule string
		sql  string
		want string
	}{
		{"prohibit_ddl_algorithm_lock", "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0, ALGORITHM=INPLACE, LOCK=NONE", "ALGORITHM / LOCK"},
		{"prohibit_ddl_algorithm_lock", "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0, LOCK=SHARED", "ALGORITHM / LOCK"},
		{"alter_add_not_null_without_default", "ALTER TABLE t ADD COLUMN c INT NOT NULL COMMENT 'x'", "新增欄位 c"},
		{"require_standard_columns", "CREATE TABLE t (id BIGINT UNSIGNED NOT NULL, PRIMARY KEY (id))", "db_created_at, db_updated_at, is_deleted"},
		{"require_bigint_unsigned_primary_key", "CREATE TABLE t (id CHAR(36) NOT NULL PRIMARY KEY)", "主鍵欄位 id"},
		{"require_bigint_unsigned_primary_key", "CREATE TABLE t (id BIGINT NOT NULL, PRIMARY KEY (id))", "主鍵欄位 id"},
		// The standard requires BIGINT UNSIGNED AUTO_INCREMENT; business-generated IDs submit with a reason.
		{"require_bigint_unsigned_primary_key", "CREATE TABLE t (id BIGINT UNSIGNED NOT NULL, PRIMARY KEY (id))", "未設定 AUTO_INCREMENT"},
		{"require_column_comment", "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0", "欄位 c 缺少 COMMENT"},
		{"require_column_not_null", "CREATE TABLE t (id BIGINT UNSIGNED, note VARCHAR(10), PRIMARY KEY (id))", "欄位 note 未宣告 NOT NULL"},
		{"prohibit_blob_type", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, payload MEDIUMBLOB)", "欄位 payload 使用 BLOB"},
		{"prohibit_float_double_type", "ALTER TABLE t MODIFY amount DOUBLE NOT NULL", "欄位 amount 使用 FLOAT/DOUBLE"},
		{"prohibit_enum_type", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, active ENUM('Y','N'))", "欄位 active 使用 ENUM"},
		{"prohibit_timestamp_type", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, paid_at TIMESTAMP)", "欄位 paid_at 使用 TIMESTAMP"},
		{"prohibit_utf8mb3", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY) DEFAULT CHARSET=utf8", "表使用 utf8"},
		{"prohibit_utf8mb3", "ALTER TABLE t CONVERT TO CHARACTER SET utf8mb3", "表使用 utf8"},
		{"prohibit_utf8mb3", "ALTER TABLE t ADD COLUMN c VARCHAR(5) CHARACTER SET utf8 NOT NULL DEFAULT ''", "欄位 c 使用 utf8"},
		{"prohibit_utf8mb3", "CREATE DATABASE app DEFAULT CHARACTER SET utf8", "資料庫使用 utf8"},
		{"require_table_collation", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY) DEFAULT CHARSET=utf8mb4", "未明確宣告排序規則"},
		{"require_table_collation", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci", "COLLATE 為 utf8mb4_unicode_ci"},
		{"prohibit_column_charset", "ALTER TABLE t ADD COLUMN token VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT ''", "欄位 token 在欄位層級指定"},
		{"naming_lowercase_snake_case", "CREATE TABLE UserOrder (id BIGINT UNSIGNED PRIMARY KEY, userId BIGINT)", "表名稱 UserOrder"},
		{"naming_lowercase_snake_case", "ALTER TABLE t ADD COLUMN `Created-At` INT", "欄位名稱 Created-At"},
		{"naming_index_prefix", "ALTER TABLE t ADD INDEX user_id (user_id)", "索引名稱 user_id 應以 idx_ 開頭"},
		{"naming_index_prefix", "ALTER TABLE t ADD UNIQUE KEY idx_email (email)", "索引名稱 idx_email 應以 uk_ 開頭"},
		{"naming_index_prefix", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, a INT, KEY (a))", "索引未命名"},
		{"prohibit_reserved_table_name", "CREATE TABLE `order` (id BIGINT UNSIGNED PRIMARY KEY)", `"order"`},
		{"prohibit_reserved_table_name", "RENAME TABLE t TO `select`", `"select"`},
	}
	for _, tc := range cases {
		issues := standardIssues(t, tc.rule, tc.sql)
		if !strings.Contains(strings.Join(issues, "\n"), tc.want) {
			t.Fatalf("%s on %q = %v, want issue containing %q", tc.rule, tc.sql, issues, tc.want)
		}
	}
}

// Documented exceptions and look-alikes must not be flagged, or warnings become noise DBAs learn to ignore.
func TestMySQLStandardRulesAvoidFalsePositives(t *testing.T) {
	cases := []struct {
		rule string
		sql  string
	}{
		// TEXT is allowed (only BLOB is prohibited); the parser marks only BLOB with the binary charset.
		{"prohibit_blob_type", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, body MEDIUMTEXT NOT NULL)"},
		// BLOB/VARBINARY carry the implicit binary charset, which is not a column-level charset choice.
		{"prohibit_column_charset", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY, h VARBINARY(32) NOT NULL)"},
		{"alter_add_not_null_without_default", "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0"},
		{"alter_add_not_null_without_default", "ALTER TABLE t ADD COLUMN c INT NULL"},
		{"prohibit_ddl_algorithm_lock", "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0"},
		// A composite primary key whose first column is BIGINT UNSIGNED (common for partitioned tables) is fine.
		{"require_bigint_unsigned_primary_key", "CREATE TABLE t (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT, created_at DATETIME(3) NOT NULL, PRIMARY KEY (id, created_at))"},
		// Primary key columns are implicitly NOT NULL.
		{"require_column_not_null", "CREATE TABLE t (id BIGINT UNSIGNED, PRIMARY KEY (id))"},
		// CREATE TABLE ... LIKE copies an existing definition; standard columns and collation come from it.
		{"require_standard_columns", "CREATE TABLE t_copy LIKE t"},
		{"require_table_collation", "CREATE TABLE t_copy LIKE t"},
		{"prohibit_utf8mb3", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY) DEFAULT CHARSET=utf8mb4"},
		{"naming_index_prefix", "ALTER TABLE t ADD PRIMARY KEY (id)"},
	}
	for _, tc := range cases {
		if issues := standardIssues(t, tc.rule, tc.sql); len(issues) != 0 {
			t.Fatalf("%s on %q = %v, want no issue", tc.rule, tc.sql, issues)
		}
	}
}

// The message names only the missing columns; repeating the full required list made it read twice.
func TestRequireStandardColumnsMessageListsOnlyMissingColumns(t *testing.T) {
	issues := standardIssues(t, "require_standard_columns", "CREATE TABLE t (id BIGINT UNSIGNED PRIMARY KEY) COMMENT 'x'")
	if len(issues) != 1 || issues[0] != "建議加上欄位：db_created_at, db_updated_at, is_deleted" {
		t.Fatalf("issues = %q", issues)
	}
}
