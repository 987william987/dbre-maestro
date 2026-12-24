package handler

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// connectionLabelZone is the zone the deletion date is written in on Lark cards and notifications, which have
// no viewer time zone of their own. It matches the zone the other scheduled messages use.
var connectionLabelZone = time.FixedZone("Asia/Taipei", 8*60*60)

// connectionDisplayName is how a connection is named in text sent to people (Lark cards, notifications). The
// name of a deleted connection can be in use again by a new one, so a deleted connection carries the date it
// was deleted; that also tells apart several deleted connections that had the same name.
func connectionDisplayName(name string, deletedAt *time.Time) string {
	if deletedAt == nil {
		return name
	}
	return name + "（已刪除 " + deletedAt.In(connectionLabelZone).Format("2006-01-02") + "）"
}

// auditLogConnectionID finds the connection an audit entry is about: the resource itself for connection
// events, otherwise the connection id recorded in the details.
func auditLogConnectionID(entry model.AuditLog) uint64 {
	if entry.ResourceType != nil && *entry.ResourceType == "db_connection" && entry.ResourceID != nil {
		return *entry.ResourceID
	}
	if len(entry.Details) == 0 {
		return 0
	}
	var details struct {
		ConnectionID   json.Number `json:"connection_id"`
		DBConnectionID json.Number `json:"db_connection_id"`
	}
	if err := json.Unmarshal(entry.Details, &details); err != nil {
		return 0
	}
	for _, value := range []json.Number{details.ConnectionID, details.DBConnectionID} {
		if id, err := value.Int64(); err == nil && id > 0 {
			return uint64(id)
		}
	}
	return 0
}

// markDeletedConnections sets ConnectionDeletedAt on the entries whose connection has been deleted, so the
// page can tell a deleted connection from a new one with the same name. A failed lookup leaves the entries
// unmarked; the list itself is still returned.
func markDeletedConnections(ctx context.Context, dbConns *repository.DBConnectionRepo, logs []model.AuditLog) {
	if dbConns == nil || len(logs) == 0 {
		return
	}
	idSet := map[uint64]struct{}{}
	for _, entry := range logs {
		if id := auditLogConnectionID(entry); id > 0 {
			idSet[id] = struct{}{}
		}
	}
	if len(idSet) == 0 {
		return
	}
	labels, err := dbConns.ListLabelsByIDs(ctx, sortedUint64Keys(idSet))
	if err != nil {
		return
	}
	deletedAt := map[uint64]*time.Time{}
	for _, label := range labels {
		if label.DeletedAt != nil {
			deletedAt[label.ID] = label.DeletedAt
		}
	}
	for i := range logs {
		logs[i].ConnectionDeletedAt = deletedAt[auditLogConnectionID(logs[i])]
	}
}
