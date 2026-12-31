package repository

import "context"

// AgentVia says a request is being handled in a person's name by an agent account. The person is the actor of
// whatever is written; this is carried alongside so the record also names the agent and the conversation.
type AgentVia struct {
	AgentID   uint64
	AgentName string
	ChatType  string
	ChatID    string
	MessageID string
}

type agentViaKey struct{}

func WithAgentVia(ctx context.Context, via AgentVia) context.Context {
	return context.WithValue(ctx, agentViaKey{}, via)
}

func AgentViaFromCtx(ctx context.Context) (AgentVia, bool) {
	via, ok := ctx.Value(agentViaKey{}).(AgentVia)
	return via, ok && via.AgentID != 0
}

func (v AgentVia) auditDetails() map[string]any {
	return map[string]any{"agent_id": v.AgentID, "agent_name": v.AgentName, "chat_type": v.ChatType, "chat_id": v.ChatID, "message_id": v.MessageID}
}

// withAgentVia adds who acted for the actor to an audit entry's details. Details that are not a plain map are
// left as they are.
func withAgentVia(ctx context.Context, details any) any {
	via, ok := AgentViaFromCtx(ctx)
	if !ok {
		return details
	}
	switch typed := details.(type) {
	case nil:
		return map[string]any{"via_agent": via.auditDetails()}
	case map[string]any:
		merged := make(map[string]any, len(typed)+1)
		for key, value := range typed {
			merged[key] = value
		}
		merged["via_agent"] = via.auditDetails()
		return merged
	}
	return details
}
