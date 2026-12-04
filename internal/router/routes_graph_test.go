package router

import (
	"knowledge-base-core/internal/middleware"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/handler"
	"knowledge-base-core/internal/types"
)

func TestGraphSearchRouteCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &rbacGuards{}
	r := gin.New()
	RegisterGraphSearchRoutes(r.Group("/api/v1"), &handler.GraphSearchHandler{}, g)
	g.assertAPIKeyPoliciesMatchRoutes(r)
	policy := mustLookupAPIKeyPolicy(t, g, http.MethodPost, "/api/v1/knowledge-bases/:id/graph-search")
	require.True(t, policy.RequireFullAccess)
	require.True(t, policyHasCapability(policy, types.APIKeyCapabilityRetrieve))
	require.False(t, policyHasCapability(policy, types.APIKeyCapabilityChat))
	require.False(t, policyHasCapability(policy, types.APIKeyCapabilityIngest))
	require.False(t, policyHasCapability(policy, types.APIKeyCapabilityManageKnowledgeBases))
	require.Len(t, r.Routes(), 1)
	require.Equal(t, http.MethodPost, r.Routes()[0].Method)
}

func mustLookupAPIKeyPolicy(
	t *testing.T,
	g *rbacGuards,
	method string,
	path string,
) middleware.APIKeyRoutePolicy {
	t.Helper()
	policy, ok := g.apiKeyAuthorizer.Lookup(method, path)
	if !ok {
		t.Fatalf("missing API-key policy for %s %s", method, path)
	}
	return policy
}

func policyHasCapability(policy middleware.APIKeyRoutePolicy, cap types.APIKeyCapability) bool {
	for _, got := range policy.Capabilities {
		if got == cap {
			return true
		}
	}
	return false
}
