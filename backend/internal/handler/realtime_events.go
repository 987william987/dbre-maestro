package handler

import (
	"context"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type notificationCreatedEvent struct {
	Notification model.Notification `json:"notification"`
}

type ticketUpdatedEvent struct {
	TicketID uint64 `json:"ticket_id"`
	Status   string `json:"status,omitempty"`
}

func publishNotificationCreated(ctx context.Context, broker *realtime.Broker, repo *repository.NotificationRepo, userID uint64, notificationID uint64) {
	if broker == nil || repo == nil || userID == 0 || notificationID == 0 {
		return
	}
	notification, err := repo.GetByIDForUser(ctx, notificationID, userID)
	if err != nil || notification == nil {
		return
	}
	broker.PublishToUsers([]uint64{userID}, "notification.created", notificationCreatedEvent{Notification: *notification})
}

func publishTicketRealtimeEvent(ctx context.Context, broker *realtime.Broker, ticket *model.Ticket, resolution *model.WorkflowResolution, actorID *uint64) {
	if broker == nil || ticket == nil {
		return
	}

	recipients := make([]uint64, 0, 8)
	recipients = append(recipients, ticket.SubmitterID)
	if actorID != nil && *actorID != 0 {
		recipients = append(recipients, *actorID)
	}
	if resolution != nil {
		recipients = append(recipients, resolution.ApprovalUserIDs...)
		recipients = append(recipients, resolution.ExecutorUserIDs...)
		if ticket.Status == model.TicketStatusNeedsAdminAttention {
			recipients = append(recipients, resolution.AdminUserIDs...)
		}
	}
	if ticket.ExecutorID != nil {
		recipients = append(recipients, *ticket.ExecutorID)
	}

	broker.PublishToUsers(recipients, "ticket.updated", ticketUpdatedEvent{
		TicketID: ticket.ID,
		Status:   string(ticket.Status),
	})
}

// publishToPermittedUsers sends an event that only names a changed object to
// every connected user holding permission. Pages re-read the object through
// REST, which still applies DB scope and ownership checks.
func publishToPermittedUsers(ctx context.Context, broker *realtime.Broker, getPermissions func(context.Context, uint64) ([]string, error), permission, eventType string, payload any) {
	if broker == nil || getPermissions == nil {
		return
	}
	var recipients []uint64
	for _, userID := range broker.SubscribedUserIDs() {
		permissions, err := getPermissions(ctx, userID)
		if err != nil {
			continue
		}
		for _, key := range permissions {
			if key == permission {
				recipients = append(recipients, userID)
				break
			}
		}
	}
	broker.PublishToUsers(recipients, eventType, payload)
}
