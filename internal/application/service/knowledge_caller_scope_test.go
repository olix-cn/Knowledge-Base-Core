package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/access"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type callerScopeShares struct {
	interfaces.KBShareService
	callers []uint64
}

func (s *callerScopeShares) CheckTenantKBPermission(
	_ context.Context,
	kbID string,
	caller uint64,
	_ types.TenantRole,
) (types.OrgMemberRole, bool, error) {
	s.callers = append(s.callers, caller)
	// Tenant 2 has access to a third tenant's KB; caller 1 does not.
	return types.OrgRoleViewer, kbID == "onward" && caller == 2, nil
}

type callerScopeKBList struct {
	interfaces.KnowledgeBaseService
	tenant uint64
}

func (s *callerScopeKBList) ListKnowledgeBases(ctx context.Context) ([]*types.KnowledgeBase, error) {
	s.tenant = types.MustTenantIDFromContext(ctx)
	return []*types.KnowledgeBase{{ID: "own", TenantID: s.tenant, Type: types.KnowledgeBaseTypeDocument}}, nil
}

type callerScopeSearchRepo struct {
	interfaces.KnowledgeRepository
	scopes []types.KnowledgeSearchScope
}

func (r *callerScopeSearchRepo) SearchKnowledgeInScopes(
	_ context.Context,
	scopes []types.KnowledgeSearchScope,
	_ string,
	_, _ int,
	_ []string,
) ([]*types.Knowledge, bool, int64, error) {
	r.scopes = scopes
	return nil, false, 0, nil
}

func TestDocumentSearchListsCallerTenantAfterExecutionSwitch(t *testing.T) {
	kbs := &callerScopeKBList{}
	repo := &callerScopeSearchRepo{}
	svc := &knowledgeService{kbService: kbs, repo: repo}
	ctx := types.WithExecutionTenant(newSharedAccessContext(), 2)
	_, _, _, err := svc.SearchKnowledge(ctx, "query", 0, 10, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(1), kbs.tenant)
	require.Equal(t, []types.KnowledgeSearchScope{{TenantID: 1, KBID: "own"}}, repo.scopes)
	require.Equal(t, uint64(2), types.MustTenantIDFromContext(ctx), "search must not mutate the parent context")
}

func TestSharedAgentBatchUsesGrantInsteadOfSourceTenantOwnership(t *testing.T) {
	svc, db := newKnowledgeSharedAccessService(t, &callerScopeShares{})
	for _, kbID := range []string{"selected", "private"} {
		seedKnowledge(t, db, &types.Knowledge{ID: kbID, TenantID: 2, KnowledgeBaseID: kbID, Type: "file"})
	}
	agent := &types.CustomAgent{
		TenantID: 2,
		Config:   types.CustomAgentConfig{KBSelectionMode: "selected", KnowledgeBases: []string{"selected"}},
	}
	ctx := logger.CloneContext(access.WithSharedAgent(newSharedAccessContext(), agent))
	rows, err := svc.GetKnowledgeBatchWithSharedAccess(ctx, 2, []string{"selected", "private"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "selected", rows[0].ID)
	ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{KnowledgeBaseIDs: types.StringArray{"private"}})
	search := &knowledgeBaseService{}
	app, ok := apperrors.IsAppError(
		search.authorizeKBAccess(ctx, []*types.KnowledgeBase{{ID: "selected", TenantID: 2}}),
	)
	require.True(t, ok)
	require.Equal(t, apperrors.ErrForbidden, app.Code, "API-key scope denial must not become a lookup failure")
	rows, err = svc.GetKnowledgeBatchWithSharedAccess(ctx, 2, []string{"selected", "private"})
	require.NoError(t, err)
	require.Empty(t, rows)
}
