package handler

import (
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Merging must never let a warning downgrade an error or a pass hide a warning.
func TestMergeReviewOutcome(t *testing.T) {
	text := func(value string) *string { return &value }
	cases := []struct {
		name        string
		status      string
		message     *string
		nextStatus  string
		nextLines   []string
		wantStatus  string
		wantMessage string
	}{
		{"pass stays pass with note", "pass", nil, "", []string{"執行方式：INSTANT"}, "pass", "執行方式：INSTANT"},
		{"warning raises pass", "pass", nil, "warn", []string{"[warn] a"}, "warn", "[warn] a"},
		{"warning does not downgrade error", "error", text("[error] x"), "warn", []string{"[warn] a"}, "error", "[error] x\n[warn] a"},
		{"duplicate lines are not repeated", "warn", text("[warn] a"), "warn", []string{"[warn] a\n[warn] b"}, "warn", "[warn] a\n[warn] b"},
		{"ticket pass vocabulary kept", "pass", nil, "pass", nil, "pass", ""},
	}
	for _, tc := range cases {
		status, message := mergeReviewOutcome(tc.status, tc.message, tc.nextStatus, tc.nextLines)
		got := ""
		if message != nil {
			got = *message
		}
		if status != tc.wantStatus || got != tc.wantMessage {
			t.Fatalf("%s: got (%q, %q), want (%q, %q)", tc.name, status, got, tc.wantStatus, tc.wantMessage)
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
