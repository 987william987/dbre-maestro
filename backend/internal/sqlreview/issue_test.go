package sqlreview

import (
	"errors"
	"testing"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

// Static rule findings must carry a code (and the values the message needs) so the UI can render them in
// the viewer's language; the Text stays the canonical message used by API errors and older records.
func TestStaticRuleIssuesCarryCodes(t *testing.T) {
	cases := []struct {
		rule, sql, code string
		params          map[string]any
	}{
		{"dml_no_where", "UPDATE t SET a = 1", "dml_no_where", nil},
		{"ddl_no_comment", "CREATE TABLE t (id INT PRIMARY KEY)", "ddl_no_comment", nil},
		{"require_primary_key", "CREATE TABLE t (id INT) COMMENT 'x'", "require_primary_key", nil},
		{"prohibit_reserved_column_name", "CREATE TABLE t (id INT PRIMARY KEY, `order` INT) COMMENT 'x'", "prohibit_reserved_column_name", map[string]any{"column": "order"}},
		{"prohibit_view", "CREATE VIEW v AS SELECT 1", "prohibit_mysql_object", map[string]any{"object": "VIEW"}},
	}
	for _, tc := range cases {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, tc.sql)
		if err != nil {
			t.Fatal(err)
		}
		issues := RunStaticChecksParsed(parsed.Statements[0], map[string]bool{tc.rule: true})
		if len(issues) != 1 || issues[0].Code != tc.code || issues[0].Text == "" {
			t.Fatalf("%s: issues = %#v, want one %s issue with text", tc.rule, issues, tc.code)
		}
		for key, want := range tc.params {
			if issues[0].Params[key] != want {
				t.Fatalf("%s: params = %#v, want %s=%v", tc.rule, issues[0].Params, key, want)
			}
		}
	}
}

// Errors that are not rule findings (for example driver errors) stay plain, untranslated text.
func TestIssueFromErrorKeepsPlainErrorsUntranslated(t *testing.T) {
	issue := IssueFromError(errors.New("Error 1146: Table 'app.t' doesn't exist"))
	if issue.Code != "" || issue.Text != "Error 1146: Table 'app.t' doesn't exist" {
		t.Fatalf("issue = %#v", issue)
	}
}
