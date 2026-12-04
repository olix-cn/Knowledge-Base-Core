package router

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/application/access"
	filesvc "knowledge-base-core/internal/application/service/file"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/filetransport"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/middleware"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// localStorageBaseDir resolves LOCAL_STORAGE_BASE_DIR with the container
// default.
func localStorageBaseDir() string {
	baseDir := strings.TrimSpace(os.Getenv("LOCAL_STORAGE_BASE_DIR"))
	if baseDir == "" {
		baseDir = "/data/files"
	}
	return baseDir
}

// localStorageAbsDir is localStorageBaseDir made absolute — the form the
// storage resolvers expect.
func localStorageAbsDir() string {
	absDir, _ := filepath.Abs(localStorageBaseDir())
	return absDir
}

// parseStorageTarget splits a stored file path into its optional storage
// backend ID and provider scheme (e.g. "backend://3/local://7/x.png" ->
// ("3", "local"); "cos://7/x.png" -> ("", "cos")).
func parseStorageTarget(filePath string) (backendID, provider string) {
	backendID, providerPath, scoped := types.ParseStorageBackendPath(filePath)
	if !scoped {
		providerPath = filePath
	}
	return backendID, types.ParseProviderScheme(providerPath)
}

// requireFilePathQuery validates the file_path query parameter every proxy
// route accepts. On failure the 400 response has been written and ok=false.
func requireFilePathQuery(c *gin.Context) (string, bool) {
	filePath := strings.TrimSpace(c.Query("file_path"))
	if filePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing required parameter: file_path"})
		return "", false
	}
	if strings.Contains(filePath, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid file path"})
		return "", false
	}
	return filePath, true
}

// serveKBScopedFiles exposes current KB-bound images and exports.
func serveKBScopedFiles(
	r *gin.RouterGroup,
	g *rbacGuards,
	tenantService interfaces.TenantService,
	globalFileService interfaces.FileService,
	storageResolver interfaces.StorageBackendResolver,
	resourceCatalogs ...interfaces.ResourceCatalog,
) {
	logger.Infof(context.Background(), "[Router] Serving KB-scoped files from /knowledge-bases/:id/files")
	// The KB guard enforces the key's allow-list and the handler verifies the
	// resource is referenced by that exact KB before opening storage.
	g.apiKeyRoute(r, http.MethodGet, "/knowledge-bases/:id/files",
		apiKeyRetrieve(apiKeyFullAccess()),
		g.Viewer(),
		g.KBAccessRead("id"),
		newKBScopedFileServeHandlerWithResources(
			tenantService,
			globalFileService,
			storageResolver,
			firstResourceCatalog(resourceCatalogs),
		),
	)
}

func firstResourceCatalog(catalogs []interfaces.ResourceCatalog) interfaces.ResourceCatalog {
	if len(catalogs) == 0 {
		return nil
	}
	return catalogs[0]
}

func newKBScopedFileServeHandlerWithResources(
	tenantService interfaces.TenantService,
	globalFileService interfaces.FileService,
	storageResolver interfaces.StorageBackendResolver,
	resourceCatalog interfaces.ResourceCatalog,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		reference, ok := requireFilePathQuery(c)
		if !ok {
			return
		}
		grant, _ := middleware.KBAccessFromContext(c)
		bindings, _ := resourceCatalog.(interfaces.KBResourceLookup)
		file, err := access.ResolveKBFile(
			c.Request.Context(),
			grant,
			c.Param("id"),
			reference,
			resourceCatalog,
			bindings,
		)
		if fileAccessError(c, err) {
			return
		}
		serveAuthorizedFile(c, file, tenantService, globalFileService, storageResolver, "KB files")
	}
}

// Storage consumes the authorized locator; it never infers permissions from
// a context tenant or attempts a different resource after an authorization error.
func serveAuthorizedFile(c *gin.Context, file access.FileAccess, tenants interfaces.TenantService,
	global interfaces.FileService, resolver interfaces.StorageBackendResolver, tag string,
) {
	ctx := types.WithExecutionTenant(c.Request.Context(), file.OwnerTenantID)
	tenant, err := tenants.GetTenantByID(ctx, file.OwnerTenantID)
	if err != nil || tenant == nil {
		c.Status(http.StatusNotFound)
		return
	}
	backendID, provider := parseStorageTarget(file.Path)
	if file.StorageBackendID != "" {
		backendID = file.StorageBackendID
	}
	svc, _, ok := filesvc.ResolveTenantFileServiceWithFallback(
		ctx,
		tag,
		tenant,
		backendID,
		provider,
		localStorageAbsDir(),
		resolver,
		global,
	)
	if !ok {
		c.Status(http.StatusBadRequest)
		return
	}
	reader, err := svc.GetFile(ctx, file.Path)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if err := filetransport.Serve(c.Writer, c.Request, reader, filetransport.Options{
		Filename: file.Filename, CacheControl: "private, no-store",
	}); err != nil {
		logger.Warnf(ctx, "%s stream failed: %v", tag, err)
	}
}

func fileAccessError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, access.ErrNotFound):
		c.Status(http.StatusNotFound)
	case errors.Is(err, access.ErrUnauthorized):
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized: workspace context missing"})
	case errors.Is(err, access.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden: file not accessible from this resource"})
	default:
		if app, ok := apperrors.IsAppError(err); ok {
			c.JSON(app.HTTPCode, gin.H{"error": app.Message})
		} else {
			logger.Warnf(c.Request.Context(), "file authorization failed: %v", err)
			c.Status(http.StatusServiceUnavailable)
		}
	}
	return true
}
