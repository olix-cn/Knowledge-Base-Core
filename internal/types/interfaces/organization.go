package interfaces

import (
	"context"

	"knowledge-base-core/internal/types"
)

// KBShareService resolves shared knowledge bases for the calling tenant.
type KBShareService interface {
	ListSharedKnowledgeBases(ctx context.Context, tenantID uint64, callerTenantRole types.TenantRole) ([]*types.SharedKnowledgeBaseInfo, error)
	// Effective permission is capped by the grant, organization role and caller's tenant role.
	CheckTenantKBPermission(ctx context.Context, kbID string, callerTenantID uint64, callerTenantRole types.TenantRole) (types.OrgMemberRole, bool, error)
	CountSharesByKnowledgeBaseIDs(ctx context.Context, kbIDs []string) (map[string]int64, error)
}

// KBShareRepository removes share records when their knowledge base is deleted.
type KBShareRepository interface {
	DeleteByKnowledgeBaseID(ctx context.Context, kbID string) error
}

// AgentShareService resolves knowledge access through a shared agent.
type AgentShareService interface {
	GetSharedAgentForTenant(ctx context.Context, tenantID uint64, callerTenantRole types.TenantRole, agentID string, sourceTenantID ...uint64) (*types.CustomAgent, error)
	TenantCanAccessKBViaSomeSharedAgent(ctx context.Context, tenantID uint64, callerTenantRole types.TenantRole, kb *types.KnowledgeBase) (bool, error)
}
