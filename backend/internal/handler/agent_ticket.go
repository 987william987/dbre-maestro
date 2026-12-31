package handler

import (
	"context"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// agentMaySubmitTicketType lists the tickets an agent account may submit.
func agentMaySubmitTicketType(ticketType model.TicketType) bool {
	switch ticketType {
	case model.TicketTypeQueryAccess, model.TicketTypeDDL, model.TicketTypeDML:
		return true
	}
	return false
}

// exportHasSensitiveData says whether an export's ticket was marked as containing sensitive columns.
func exportHasSensitiveData(ticket *model.Ticket) bool {
	return ticket != nil && ticket.ContainsSensitive != nil && *ticket.ContainsSensitive
}

// submittedViaAgentNote is appended to a submitter's name wherever a ticket is announced: "（由 andy 代為提交）"
// when an agent account filed the ticket in their name, and nothing otherwise.
func submittedViaAgentNote(ctx context.Context, users *repository.UserRepo, ticket *model.Ticket) string {
	if ticket == nil || ticket.SubmittedViaAgentID == nil || users == nil {
		return ""
	}
	agent, err := users.GetByID(ctx, *ticket.SubmittedViaAgentID)
	if err != nil || agent == nil || strings.TrimSpace(agent.Username) == "" {
		return "（由 agent 代為提交）"
	}
	return "（由 " + strings.TrimSpace(agent.Username) + " 代為提交）"
}
