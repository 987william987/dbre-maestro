package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/timeutil"
)

const defaultAgentUnmaskedRetention = 5 * time.Minute

// agentDisclosures records what an agent account was given unmasked and by when it has to recall it. The
// platform did not send the chat message and cannot take it back; what it can do is tell the agent the
// deadline, keep the record, and show when a recall was not reported in time.
type agentDisclosures struct {
	repo     *repository.AgentDisclosureRepo
	settings *repository.SettingsRepo
	audit    *repository.AuditRepo
}

func newAgentDisclosures(repo *repository.AgentDisclosureRepo, settings *repository.SettingsRepo, audit *repository.AuditRepo) *agentDisclosures {
	if repo == nil {
		return nil
	}
	return &agentDisclosures{repo: repo, settings: settings, audit: audit}
}

func (d *agentDisclosures) retention(ctx context.Context) time.Duration {
	if d.settings != nil {
		if settings, err := d.settings.Get(ctx); err == nil && settings != nil && settings.AgentUnmaskedRetentionMinutes > 0 {
			return time.Duration(settings.AgentUnmaskedRetentionMinutes) * time.Minute
		}
	}
	return defaultAgentUnmaskedRetention
}

// record notes one hand-over and returns it, or nil when it could not be recorded. The data has not been
// sent yet when this runs, so the caller refuses to send it without a record.
func (d *agentDisclosures) record(ctx context.Context, disclosure repository.AgentDisclosure) (*repository.AgentDisclosure, error) {
	disclosure.RecallDueAt = timeutil.NowUTC().Add(d.retention(ctx))
	return d.repo.Create(ctx, &disclosure)
}

func agentDisclosurePayload(d *repository.AgentDisclosure) map[string]any {
	return map[string]any{
		"id":                   d.ID,
		"recall_due_at":        d.RecallDueAt.UTC().Format(time.RFC3339),
		"recall_after_seconds": int(time.Until(d.RecallDueAt).Round(time.Second).Seconds()),
		"report_to":            fmt.Sprintf("/api/query/agent/disclosures/%d/recalled", d.ID),
	}
}

func agentDisclosureNotice(d *repository.AgentDisclosure) agentNotice {
	return agentNotice{"sensitive_unmasked_recall_required", fmt.Sprintf(
		"This result contains unmasked sensitive data. Send it only in this private chat, recall your message by %s, then report it with POST /api/query/agent/disclosures/%d/recalled.",
		d.RecallDueAt.UTC().Format(time.RFC3339), d.ID)}
}

// SetAgentDisclosures wires the record of unmasked data handed to agent accounts.
func (h *QueryHandler) SetAgentDisclosures(repo *repository.AgentDisclosureRepo) {
	h.disclosures = newAgentDisclosures(repo, h.settings, h.audit)
}

// GET /query/agent/disclosures
// What this agent still has to recall, the soonest first: so it can pick up after a restart.
func (h *QueryHandler) ListAgentDisclosures(w http.ResponseWriter, r *http.Request) {
	agent := middleware.ActiveUserFromCtx(r.Context())
	if !agent.IsAgent() || h.disclosures == nil {
		jsonErrCode(w, http.StatusForbidden, "agent_only", "This endpoint lists what an agent account still has to recall.")
		return
	}
	items, err := h.disclosures.repo.ListPending(r.Context(), agent.ID, 200)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list pending recalls failed")
		return
	}
	jsonOK(w, map[string]any{"disclosures": items, "now": timeutil.NowUTC().Format(time.RFC3339)})
}

// POST /query/agent/disclosures/{id}/recalled
// The agent reports that it recalled the message that carried the data. Reporting twice is fine.
func (h *QueryHandler) ReportAgentDisclosureRecalled(w http.ResponseWriter, r *http.Request) {
	agent := middleware.ActiveUserFromCtx(r.Context())
	if !agent.IsAgent() || h.disclosures == nil {
		jsonErrCode(w, http.StatusForbidden, "agent_only", "Only the agent account that received the data reports its recall.")
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "disclosure id must be a number")
		return
	}
	disclosure, err := h.disclosures.repo.GetForAgent(r.Context(), id, agent.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load disclosure failed")
		return
	}
	if disclosure == nil {
		jsonErrCode(w, http.StatusNotFound, "disclosure_not_found", "No such disclosure for this agent account. Use GET /api/query/agent/disclosures to list what is still to be recalled.")
		return
	}
	var req struct {
		MessageIDs []string `json:"message_ids"`
	}
	_ = bindJSON(r, &req)
	now := timeutil.NowUTC()
	recorded, err := h.disclosures.repo.MarkRecalled(r.Context(), id, agent.ID, now)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "record recall failed")
		return
	}
	late := now.After(disclosure.RecallDueAt)
	if recorded && h.audit != nil {
		if len(req.MessageIDs) > 20 {
			req.MessageIDs = req.MessageIDs[:20]
		}
		if err := h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &agent.ID, ActorName: agent.Username, ActionType: "agent_sensitive_recalled", ResourceType: "agent_disclosure", ResourceID: &id,
			Details: map[string]any{
				"disclosure_id": id, "kind": disclosure.Kind, "requester_id": disclosure.RequesterID, "chat_id": disclosure.ChatID, "message_id": disclosure.MessageID,
				"recall_due_at": disclosure.RecallDueAt.UTC().Format(time.RFC3339), "late": late, "recalled_message_ids": req.MessageIDs,
			},
			IPAddress: clientIP(r),
		}); err != nil {
			slog.Warn("audit agent recall failed", "disclosure_id", id, "err", err)
		}
	}
	jsonOK(w, map[string]any{"id": id, "recalled": true, "already_reported": !recorded, "late": late})
}

// LogOverdueAgentDisclosures writes one audit entry for each hand-over whose recall was not reported in time.
// A recall the agent never reports looks the same to the platform as one it never did, so this is what a DBA
// looks for. Run it periodically.
func LogOverdueAgentDisclosures(ctx context.Context, repo *repository.AgentDisclosureRepo, users *repository.UserRepo, audit *repository.AuditRepo, now time.Time) (int, error) {
	if repo == nil || audit == nil {
		return 0, nil
	}
	overdue, err := repo.ClaimOverdue(ctx, now, 200)
	if err != nil {
		return 0, err
	}
	for _, item := range overdue {
		agentID, id := item.AgentID, item.ID
		agentName, requesterName := "", ""
		if users != nil {
			if agent, _ := users.GetByID(ctx, item.AgentID); agent != nil {
				agentName = agent.Username
			}
			if requester, _ := users.GetByID(ctx, item.RequesterID); requester != nil {
				requesterName = requester.Username
			}
		}
		if err := audit.Log(ctx, repository.AuditEntry{
			ActorID: &agentID, ActorName: agentName, ActionType: "agent_sensitive_recall_overdue", ResourceType: "agent_disclosure", ResourceID: &id,
			Details: map[string]any{
				"disclosure_id": item.ID, "kind": item.Kind, "requester_id": item.RequesterID, "requester_name": requesterName, "chat_id": item.ChatID, "message_id": item.MessageID,
				"recall_due_at": item.RecallDueAt.UTC().Format(time.RFC3339), "sensitive_columns": item.SensitiveColumns,
			},
			IPAddress: "system",
		}); err != nil {
			slog.Warn("audit overdue agent recall failed", "disclosure_id", item.ID, "err", err)
		}
	}
	return len(overdue), nil
}
