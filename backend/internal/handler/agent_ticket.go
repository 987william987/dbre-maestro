package handler

import "github.com/dbre-maestro/maestro/internal/model"

// agentMaySubmitTicketType lists the tickets an agent account may submit.
func agentMaySubmitTicketType(ticketType model.TicketType) bool {
	switch ticketType {
	case model.TicketTypeQueryAccess, model.TicketTypeDDL, model.TicketTypeDML:
		return true
	}
	return false
}
