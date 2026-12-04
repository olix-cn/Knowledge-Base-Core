package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/handler"
	"knowledge-base-core/internal/types"
)

func TestDocumentProgressRequiresPlatformCapabilities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, platform := range []bool{false, true} {
		r := gin.New()
		scopeType := types.APIKeyScopeTenant
		if platform {
			scopeType = types.APIKeyScopePlatform
		}
		r.Use(func(c *gin.Context) {
			ctx := types.WithTenantAPIKeyScope(c.Request.Context(), types.TenantAPIKeyScope{
				ScopeType: scopeType, Capabilities: types.StringArray{string(types.APIKeyCapabilitySystemRuntimeManage)},
			})
			c.Request = c.Request.WithContext(ctx)
		})
		g := &rbacGuards{}
		registerOperations(r.Group("/api/v1", g.ensureAPIKeyAuthorizer().Middleware()), &handler.SystemHandler{}, nil, g)
		for _, tc := range []struct{ method, path string }{
			{http.MethodGet, "/api/v1/system/admin/runtime/documents"},
			{http.MethodGet, "/api/v1/system/admin/runtime/documents/doc"},
			{http.MethodPost, "/api/v1/system/admin/runtime/documents/wiki-start"},
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"count":1}`)))
			want := http.StatusForbidden
			if platform {
				want = http.StatusServiceUnavailable
			}
			require.Equal(t, want, w.Code, tc.method+tc.path)
		}
	}
}
