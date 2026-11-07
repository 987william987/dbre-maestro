package handler

import (
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Shared pieces of the review pipeline used by both ordinary tickets and Change Plan previews (see
// docs/explanation/sql-review-architecture.md): rules are configured and results are merged the same way,
// so a rule added to one flow cannot silently behave differently in the other.

// newReviewRuleConfig builds the enabled rule set with per-rule severity and threshold.
func newReviewRuleConfig(rules []model.SQLReviewRule) reviewRuleConfig {
	config := reviewRuleConfig{enabled: map[string]bool{}, severity: map[string]string{}, threshold: map[string]int64{}}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		config.enabled[rule.RuleName] = true
		config.severity[rule.RuleName] = rule.Severity
		if rule.Threshold != nil {
			config.threshold[rule.RuleName] = *rule.Threshold
		}
	}
	return config
}

// reviewStatusRank orders statuses so a warning never downgrades an error and a pass never hides a warning.
func reviewStatusRank(status string) int {
	switch status {
	case "error":
		return 2
	case "warn":
		return 1
	}
	return 0
}

// mergeReviewOutcome folds one more check result (pass / warn / error) into a statement's status and
// message. Message lines already present are not repeated.
func mergeReviewOutcome(status string, message *string, nextStatus string, nextMessages []string) (string, *string) {
	if reviewStatusRank(nextStatus) > reviewStatusRank(status) {
		status = nextStatus
	}
	lines := []string{}
	seen := map[string]bool{}
	appendLines := func(text string) {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || seen[line] {
				continue
			}
			seen[line] = true
			lines = append(lines, line)
		}
	}
	if message != nil {
		appendLines(*message)
	}
	for _, next := range nextMessages {
		appendLines(next)
	}
	if len(lines) == 0 {
		return status, nil
	}
	merged := strings.Join(lines, "\n")
	return status, &merged
}

// ticketReviewResultsFromItems converts review items into the persisted ticket review results.
// TODO: ticket.go and ticket_create_application.go still carry their own copy of this conversion.
func ticketReviewResultsFromItems(ticketID uint64, items []ticketReviewItem) []model.TicketReviewResult {
	results := make([]model.TicketReviewResult, 0, len(items))
	for _, item := range items {
		tables := make(model.TicketReviewTables, 0, len(item.Tables))
		for _, table := range item.Tables {
			tables = append(tables, model.TicketReviewTable{DatabaseName: table.DatabaseName, SchemaName: table.SchemaName, TableName: table.TableName, RowCount: table.RowCount, DataSizeBytes: table.DataSizeBytes})
		}
		results = append(results, model.TicketReviewResult{
			TicketID: ticketID, Seq: item.Seq, SQLStmt: item.SQLStmt, Phase: item.Phase,
			ValidationStage: item.ValidationStage, StatementKind: item.StatementKind, ObjectType: item.ObjectType,
			Tables: tables, ValidationMethod: item.ValidationMethod, ScanRows: item.ScanRows,
			Status: item.Status, Message: item.Message,
		})
	}
	return results
}
