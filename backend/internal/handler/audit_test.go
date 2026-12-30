package handler

import (
	"encoding/json"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// The CSV export names the person an agent account acted for next to the agent, so the file answers "who was
// this data read for" without opening each entry's details.
func TestFormatAuditActorNamesWhoAnAgentActedFor(t *testing.T) {
	agentEntry := model.AuditLog{ActorName: "andy-the-bot", Details: json.RawMessage(`{"agent":{"requester_name":"ben"}}`)}
	if got := formatAuditActor(agentEntry); got != "andy-the-bot (for ben)" {
		t.Fatalf("agent entry = %q", got)
	}
	for _, details := range []string{``, `{"sql":"SELECT 1"}`, `{"agent":{"requester_name":""}}`, `not json`} {
		entry := model.AuditLog{ActorName: "ben", Details: json.RawMessage(details)}
		if got := formatAuditActor(entry); got != "ben" {
			t.Fatalf("details %q: actor = %q, want the plain name", details, got)
		}
	}
}
