package middleware

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// RequireServiceKey authenticates only machine credentials. The route policy
// still controls capabilities; tenant credentials cannot change their tenant.
func RequireServiceKey(tenants interfaces.TenantService, keys interfaces.TenantAPIKeyService) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimSpace(c.GetHeader("X-API-Key"))
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "X-API-Key is required"})
			return
		}
		ctx := c.Request.Context()
		key, err := keys.AuthenticateAPIKey(ctx, token)
		if err != nil || key == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid API key"})
			return
		}

		tenantID := key.TenantIDValue()
		if header := strings.TrimSpace(c.GetHeader("X-Tenant-ID")); header != "" {
			requestedID, err := strconv.ParseUint(header, 10, 64)
			if err != nil || requestedID == 0 {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Invalid X-Tenant-ID header"})
				return
			}
			if !key.IsPlatform() && tenantID != requestedID {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Tenant API keys cannot switch tenants"})
				return
			}
			tenantID = requestedID
		}

		session := authSession{
			Role:       types.TenantRoleViewer,
			TenantID:   tenantID,
			AuthSource: types.AuthSourceAPITenantKey,
			Principal: types.Principal{
				Type: types.PrincipalAPITenant,
				ID:   strconv.FormatUint(key.ID, 10),
			},
			APIKeyScope: &types.TenantAPIKeyScope{
				KeyID:            key.ID,
				Name:             key.Name,
				ScopeType:        key.ScopeType,
				FullAccess:       key.FullAccess && !key.IsPlatform(),
				KnowledgeBaseIDs: key.KnowledgeBaseIDs,
				Capabilities:     key.Capabilities,
			},
		}
		if key.IsPlatform() {
			session.Principal.Type = types.PrincipalAPIPlatform
			session.AuthSource = types.AuthSourceAPIPlatformKey
		}
		if tenantID == 0 {
			// Only the separately protected system control plane accepts a
			// platform key without a data tenant.
			if !key.IsPlatform() || !strings.HasPrefix(c.FullPath(), "/api/v1/system/admin/") {
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "A tenant is required", "code": "TENANT_REQUIRED"})
				return
			}
		} else {
			tenant, err := tenants.GetTenantByID(ctx, tenantID)
			if err != nil || tenant == nil || tenant.Status != "active" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid API key tenant"})
				return
			}
			session.Tenant = tenant
		}

		// Some knowledge handlers use the existing user context for audit and
		// ownership fields. This identity has no corresponding account.
		id := fmt.Sprintf("system-%d", tenantID)
		if key.IsPlatform() {
			id = session.Principal.StorageID()
		}
		session.User = &types.User{ID: id, Username: key.Name, TenantID: tenantID, IsActive: true}
		applyAuthSession(c, session)
		c.Next()
	}
}
