package handler

import (
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/repository"
)

// The platform cannot take a chat message back. What it gives the agent has to be enough to do it: which
// hand-over, by when, and where to report that the message was recalled.
func TestAgentDisclosureTellsTheAgentWhenAndWhereToReport(t *testing.T) {
	due := time.Now().UTC().Add(30 * time.Minute)
	disclosure := &repository.AgentDisclosure{ID: 12, RecallDueAt: due}

	payload := agentDisclosurePayload(disclosure)
	if payload["id"] != uint64(12) || payload["recall_due_at"] != due.Format(time.RFC3339) || payload["report_to"] != "/api/query/agent/disclosures/12/recalled" {
		t.Fatalf("payload = %#v", payload)
	}
	if seconds, _ := payload["recall_after_seconds"].(int); seconds < 29*60 || seconds > 30*60 {
		t.Fatalf("recall_after_seconds = %v, want about 30 minutes", payload["recall_after_seconds"])
	}

	notice := agentDisclosureNotice(disclosure)
	if notice.Code != "sensitive_unmasked_recall_required" || !strings.Contains(notice.Message, due.Format(time.RFC3339)) ||
		!strings.Contains(notice.Message, "only in this private chat") || !strings.Contains(notice.Message, "/api/query/agent/disclosures/12/recalled") {
		t.Fatalf("notice = %+v", notice)
	}
}

// With no setting to read, the data may stay in the chat for five minutes: long enough to read, short enough
// that it does not sit in the chat history.
func TestAgentDisclosureRetentionDefaultsToFiveMinutes(t *testing.T) {
	if got := (&agentDisclosures{}).retention(t.Context()); got != 5*time.Minute {
		t.Fatalf("retention = %s, want 5m", got)
	}
}
