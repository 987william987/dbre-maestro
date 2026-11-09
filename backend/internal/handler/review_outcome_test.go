package handler

import (
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

// Merging must never let a warning downgrade an error or a pass hide a warning, and must keep each issue's
// code (the UI translates by it) while not repeating a line already reported.
func TestMergeReviewOutcome(t *testing.T) {
	warnA := model.ReviewIssue{Level: "warn", Code: "a", Text: "a"}
	warnB := model.ReviewIssue{Level: "warn", Code: "b", Text: "b"}
	errorX := model.ReviewIssue{Level: "error", Code: "x", Text: "x"}
	note := model.ReviewIssue{Level: "note", Code: "ddl_algorithm.instant", Text: "執行方式：INSTANT"}
	cases := []struct {
		name        string
		status      string
		issues      model.ReviewIssues
		nextStatus  string
		next        model.ReviewIssues
		wantStatus  string
		wantMessage string
		wantCodes   []string
	}{
		{"pass stays pass with note", "pass", nil, "", model.ReviewIssues{note}, "pass", "執行方式：INSTANT", []string{"ddl_algorithm.instant"}},
		{"warning raises pass", "pass", nil, "warn", model.ReviewIssues{warnA}, "warn", "[warn] a", []string{"a"}},
		{"warning does not downgrade error", "error", model.ReviewIssues{errorX}, "warn", model.ReviewIssues{warnA}, "error", "[error] x\n[warn] a", []string{"x", "a"}},
		{"duplicate lines are not repeated", "warn", model.ReviewIssues{warnA}, "warn", model.ReviewIssues{warnA, warnB}, "warn", "[warn] a\n[warn] b", []string{"a", "b"}},
		{"pass without issues", "pass", nil, "pass", nil, "pass", "", nil},
	}
	for _, tc := range cases {
		status, issues := mergeReviewOutcome(tc.status, tc.issues, tc.nextStatus, tc.next)
		got := ""
		if message := issues.Message(); message != nil {
			got = *message
		}
		var codes []string
		for _, issue := range issues {
			codes = append(codes, issue.Code)
		}
		if status != tc.wantStatus || got != tc.wantMessage || strings.Join(codes, ",") != strings.Join(tc.wantCodes, ",") {
			t.Fatalf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, status, got, codes, tc.wantStatus, tc.wantMessage, tc.wantCodes)
		}
	}
}

func TestNewReviewRuleConfigSkipsDisabledRules(t *testing.T) {
	threshold := int64(6)
	config := newReviewRuleConfig([]model.SQLReviewRule{
		{RuleName: "max_index_count", Enabled: true, Severity: "warning", Threshold: &threshold},
		{RuleName: "full_table_scan", Enabled: false, Severity: "error"},
	})
	if !config.enabled["max_index_count"] || config.thresholdOr("max_index_count", 1) != 6 || config.enabled["full_table_scan"] {
		t.Fatalf("config = %+v", config)
	}
}

// Review items must carry coded issues for the UI to translate, while the message text stays exactly what
// ticket API errors, notifications and older records already use.
func TestStaticValidationItemsCarryCodedIssues(t *testing.T) {
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, "UPDATE t SET a = 1")
	if err != nil {
		t.Fatal(err)
	}
	items := buildStaticValidationItems(parsed.Statements, map[string]bool{"dml_no_where": true}, map[string]string{"dml_no_where": "error"})
	if len(items) != 1 || len(items[0].Issues) != 1 {
		t.Fatalf("items = %#v", items)
	}
	issue := items[0].Issues[0]
	if issue.Code != "dml_no_where" || issue.Level != "error" {
		t.Fatalf("issue = %#v, want coded error", issue)
	}
	if items[0].Message == nil || *items[0].Message != "[error] UPDATE/DELETE 缺少 WHERE 條件" {
		t.Fatalf("message = %v, want unchanged text", items[0].Message)
	}
}

// Ordinary tickets showed the raw parser text with a statement number counted from every semicolon in the
// SQL; the parser item must point at the editor line and the statement that actually failed.
func TestSyntaxErrorReviewItemPointsAtFailingStatement(t *testing.T) {
	sql := "UPDATE t SET a = 1 WHERE id = 1;\nINSERT INTO t VALUES (NOW ());\nUPDATE t SET a = 2 WHERE id = 2;"
	_, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sql)
	items := buildSyntaxErrorReviewItems(err, sql)
	if len(items) != 1 || items[0].Seq != 2 || items[0].Status != "error" || items[0].Message == nil {
		t.Fatalf("items = %#v, want one error item for statement 2", items)
	}
	if !strings.Contains(*items[0].Message, "Line 2, column 27 (statement 2)") {
		t.Fatalf("message = %q", *items[0].Message)
	}
}
