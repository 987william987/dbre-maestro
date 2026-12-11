package handler

import (
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

func shadowCol(dataType, columnType string, nullable bool) shadowColumn {
	return shadowColumn{dataType: dataType, columnType: columnType, nullable: nullable}
}

// An unsafe verdict keeps the statement away from gh-ost / pt-osc (they would truncate or convert values
// silently); a wrong "safe" verdict is the dangerous direction, so only the listed widenings may pass.
func TestColumnChangeReason(t *testing.T) {
	utf8 := func(c shadowColumn, charset, collation string) shadowColumn {
		c.charset, c.collation = charset, collation
		return c
	}
	cases := []struct {
		name          string
		before, after shadowColumn
		want          string
	}{
		{"same definition (default or comment only)", shadowCol("varchar", "varchar(50)", true), shadowCol("varchar", "varchar(50)", true), ""},
		{"varchar longer", shadowCol("varchar", "varchar(50)", true), shadowCol("varchar", "varchar(300)", true), ""},
		{"varchar shorter", shadowCol("varchar", "varchar(50)", true), shadowCol("varchar", "varchar(20)", true), columnChangeLengthReduced},
		{"varchar to char", shadowCol("varchar", "varchar(50)", true), shadowCol("char", "char(50)", true), columnChangeTypeChanged},
		{"varbinary longer", shadowCol("varbinary", "varbinary(16)", true), shadowCol("varbinary", "varbinary(32)", true), ""},
		{"int to bigint", shadowCol("int", "int", false), shadowCol("bigint", "bigint", false), ""},
		{"int display width only", shadowCol("tinyint", "tinyint(1)", false), shadowCol("tinyint", "tinyint(4)", false), ""},
		{"bigint to int", shadowCol("bigint", "bigint", false), shadowCol("int", "int", false), columnChangeIntegerNarrow},
		{"signed to unsigned", shadowCol("int", "int", false), shadowCol("int", "int unsigned", false), columnChangeSign},
		{"unsigned to wider signed", shadowCol("int", "int unsigned", false), shadowCol("bigint", "bigint", false), columnChangeSign},
		{"int to varchar", shadowCol("int", "int", false), shadowCol("varchar", "varchar(20)", false), columnChangeTypeChanged},
		{"decimal wider", shadowCol("decimal", "decimal(10,2)", false), shadowCol("decimal", "decimal(12,4)", false), ""},
		{"decimal fewer integer digits", shadowCol("decimal", "decimal(10,2)", false), shadowCol("decimal", "decimal(10,4)", false), columnChangeDecimalNarrow},
		{"decimal smaller scale", shadowCol("decimal", "decimal(10,2)", false), shadowCol("decimal", "decimal(12,1)", false), columnChangeDecimalNarrow},
		{"not null to null", shadowCol("int", "int", false), shadowCol("int", "int", true), ""},
		{"null to not null", shadowCol("int", "int", true), shadowCol("int", "int", false), columnChangeNotNull},
		{"text to longtext", shadowCol("text", "text", true), shadowCol("longtext", "longtext", true), ""},
		{"longtext to text", shadowCol("longtext", "longtext", true), shadowCol("text", "text", true), columnChangeLengthReduced},
		{"blob to mediumblob", shadowCol("blob", "blob", true), shadowCol("mediumblob", "mediumblob", true), ""},
		{"text to varchar", shadowCol("text", "text", true), shadowCol("varchar", "varchar(100)", true), columnChangeTypeChanged},
		{"enum values changed", shadowCol("enum", "enum('a','b')", true), shadowCol("enum", "enum('a')", true), columnChangeEnumSetChanged},
		{"datetime precision changed", shadowColumn{dataType: "datetime", columnType: "datetime(6)", datetimePrecision: 6}, shadowColumn{dataType: "datetime", columnType: "datetime(3)", datetimePrecision: 3}, columnChangePrecision},
		{"datetime to date", shadowCol("datetime", "datetime", true), shadowCol("date", "date", true), columnChangeTypeChanged},
		{"charset changed", utf8(shadowCol("varchar", "varchar(50)", true), "latin1", "latin1_swedish_ci"), utf8(shadowCol("varchar", "varchar(50)", true), "utf8mb4", "utf8mb4_0900_ai_ci"), columnChangeCharset},
		{"collation changed", utf8(shadowCol("varchar", "varchar(50)", true), "utf8mb4", "utf8mb4_bin"), utf8(shadowCol("varchar", "varchar(80)", true), "utf8mb4", "utf8mb4_0900_ai_ci"), columnChangeCharset},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := columnChangeReason(tc.before, tc.after); got != tc.want {
				t.Fatalf("columnChangeReason = %q, want %q", got, tc.want)
			}
		})
	}
}

func parseAlterForTest(t *testing.T, sql string) *tidbast.AlterTableStmt {
	t.Helper()
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sql)
	if err != nil || len(parsed.Statements) != 1 {
		t.Fatalf("parse %q: %v", sql, err)
	}
	return parsed.Statements[0].AST.(*tidbast.AlterTableStmt)
}

func columnChangeCodes(findings *ddlStandardFindings) []string {
	var codes []string
	for _, issue := range findings.issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

// The execution plan treats a column change without a verdict as "not probed", so the review must leave a
// verdict for every ALTER that changes columns: a visible note when data can change, a silent mark on the
// probe result when it is safe, and nothing for statements that do not change columns.
func TestEvaluateColumnChanges(t *testing.T) {
	state := func(columns map[string]shadowColumn) *shadowTableState {
		return &shadowTableState{columns: columns, indexes: map[string]shadowIndex{}}
	}
	t.Run("a safe change adds no line to the review and marks the probe result", func(t *testing.T) {
		findings := &ddlStandardFindings{}
		findings.note(model.ReviewIssue{Code: onlineddl.IssueCodeRebuildCopy, Params: map[string]any{"rows": 0}, Text: "x"})
		evaluateColumnChanges(parseAlterForTest(t, "ALTER TABLE t CHANGE a b VARCHAR(100)"),
			state(map[string]shadowColumn{"a": shadowCol("varchar", "varchar(50)", true)}),
			state(map[string]shadowColumn{"b": shadowCol("varchar", "varchar(100)", true)}), findings)
		if len(findings.issues) != 1 || findings.issues[0].Code != onlineddl.IssueCodeRebuildCopy {
			t.Fatalf("issues = %+v, want only the probe issue", findings.issues)
		}
		if findings.issues[0].Params[onlineddl.IssueParamColumnChange] != onlineddl.ColumnChangeSafe || findings.issues[0].Params["rows"] != 0 {
			t.Fatalf("probe params = %+v, want the safe mark next to the existing params", findings.issues[0].Params)
		}
	})
	t.Run("narrowing lists the affected column", func(t *testing.T) {
		findings := &ddlStandardFindings{}
		evaluateColumnChanges(parseAlterForTest(t, "ALTER TABLE t MODIFY a VARCHAR(10) NOT NULL, MODIFY c BIGINT"),
			state(map[string]shadowColumn{"a": shadowCol("varchar", "varchar(50)", true), "c": shadowCol("int", "int", true)}),
			state(map[string]shadowColumn{"a": shadowCol("varchar", "varchar(10)", false), "c": shadowCol("bigint", "bigint", true)}), findings)
		if len(findings.issues) != 1 || findings.issues[0].Code != onlineddl.IssueCodeColumnChangeUnsafe || findings.issues[0].Params["columns"] != "a" {
			t.Fatalf("issues = %+v, want one unsafe verdict for column a", findings.issues)
		}
	})
	t.Run("statement that does not change columns leaves no verdict", func(t *testing.T) {
		findings := &ddlStandardFindings{}
		evaluateColumnChanges(parseAlterForTest(t, "ALTER TABLE t ADD INDEX i (a)"),
			state(map[string]shadowColumn{"a": shadowCol("int", "int", true)}),
			state(map[string]shadowColumn{"a": shadowCol("int", "int", true)}), findings)
		if len(findings.issues) != 0 {
			t.Fatalf("issues = %+v, want none", findings.issues)
		}
	})
}
