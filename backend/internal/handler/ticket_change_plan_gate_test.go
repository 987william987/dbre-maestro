package handler

import (
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

func TestFormatChangePlanPrecheckIssueUsesOriginalSourceLocation(t *testing.T) {
	block, statement, line := uint(2), 6, 18
	snapshots := []model.ChangePlanReviewSnapshot{{
		StatementSeq:        1,
		SourceBlockPosition: &block,
		SourceStatementSeq:  &statement,
		SourceStartLine:     &line,
	}}

	got := formatChangePlanPrecheckIssue(snapshots, 1, "scan rows exceeds policy")
	want := "block 2, line 18 (statement 6): scan rows exceeds policy"
	if got != want {
		t.Fatalf("formatted issue = %q, want %q", got, want)
	}
}

func TestFormatChangePlanPrecheckIssueSupportsLegacySnapshot(t *testing.T) {
	got := formatChangePlanPrecheckIssue([]model.ChangePlanReviewSnapshot{{StatementSeq: 1}}, 1, "review failed")
	if got != "statement 1: review failed" {
		t.Fatalf("formatted legacy issue = %q", got)
	}
}
