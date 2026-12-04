package types

import (
	"context"
)

// AuditAgentAction attributes a mutation to an agent acting for the signed-in
// user. It is display metadata for the activity feed, never an authorization
// grant: the mutation itself is authorized as the user.
type AuditAgentAction struct {
	SessionID string `json:"session_id,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	Operation string `json:"operation,omitempty"`
	// ActingVia is the principal's ActingVia when the agent ran on its own,
	// e.g. "automation:<id>".
	ActingVia string `json:"acting_via,omitempty"`
}

func (a AuditAgentAction) valid() bool {
	return a.SessionID != "" || a.AgentID != "" || a.Operation != "" || a.ActingVia != ""
}

type auditAgentActionContextKey struct{}

// WithAuditAgentAction attaches the agent action mutations in ctx belong to.
func WithAuditAgentAction(ctx context.Context, a AuditAgentAction) context.Context {
	if !a.valid() {
		return ctx
	}
	return context.WithValue(ctx, auditAgentActionContextKey{}, a)
}

// AuditAgentActionFromContext returns the agent action attached to ctx.
func AuditAgentActionFromContext(ctx context.Context) (AuditAgentAction, bool) {
	if ctx == nil {
		return AuditAgentAction{}, false
	}
	a, ok := ctx.Value(auditAgentActionContextKey{}).(AuditAgentAction)
	if !ok || !a.valid() {
		return AuditAgentAction{}, false
	}
	return a, true
}

// ActingViaFromContext returns what acts for the caller in ctx, or "" when
// the caller acts in person.
func ActingViaFromContext(ctx context.Context) string {
	if a, ok := AuditAgentActionFromContext(ctx); ok && a.ActingVia != "" {
		return a.ActingVia
	}
	if p, ok := PrincipalFromContext(ctx); ok {
		return p.ActingVia
	}
	return ""
}
