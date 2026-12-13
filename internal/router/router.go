package router

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/dig"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/config"
	"knowledge-base-core/internal/handler"
	"knowledge-base-core/internal/middleware"
	"knowledge-base-core/internal/storageurl"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type RouterParams struct {
	dig.In
	Usage      *repository.KBUsage
	Operations *repository.SourceOperations
	Redis      *redis.Client
	Reader     interfaces.DocumentReader
	Inspector  interfaces.TaskInspector

	Config                *config.Config
	Tenants               interfaces.TenantService
	Keys                  interfaces.TenantAPIKeyService
	Audit                 interfaces.AuditLogService
	KnowledgeBases        interfaces.KnowledgeBaseService
	Knowledge             interfaces.KnowledgeService
	Chunks                interfaces.ChunkService
	WikiService           interfaces.WikiPageService
	Models                interfaces.ModelService
	Files                 interfaces.FileService
	Storage               interfaces.StorageBackendResolver
	Resources             interfaces.ResourceCatalog
	SearchHandler         *handler.KnowledgeSearchHandler
	KBHandler             *handler.KnowledgeBaseHandler
	KnowledgeHandler      *handler.KnowledgeHandler
	ChunkHandler          *handler.ChunkHandler
	FAQHandler            *handler.FAQHandler
	TagHandler            *handler.TagHandler
	WikiHandler           *handler.WikiPageHandler
	ModelHandler          *handler.ModelHandler
	ModelCredentials      *handler.ModelCredentialsHandler
	Initialization        *handler.InitializationHandler
	VectorStores          *handler.VectorStoreHandler
	StorageBackends       *handler.StorageBackendHandler
	DataSources           *handler.DataSourceHandler
	DataSourceCredentials *handler.DataSourceCredentialsHandler
	System                *handler.SystemHandler
	AuditHandler          *handler.AuditLogHandler
	TenantSettings        *handler.TenantHandler
}

func NewRouter(p RouterParams) *gin.Engine {
	r := gin.New()
	r.ContextWithFallback = true
	if err := r.SetTrustedProxies(nil); err != nil {
		panic(err)
	}
	r.Use(middleware.MultipartFormCleanup(), middleware.RequestID(), middleware.Language(),
		middleware.Logger(), middleware.Recovery(), middleware.ErrorHandler())
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/ready", readiness(p))

	g := newRBACGuards(p.Config, p.KBHandler, p.KnowledgeHandler, p.ChunkHandler, p.WikiHandler,
		p.KnowledgeBases, p.Knowledge, p.Chunks, nil, nil)
	keyAuth := middleware.RequireServiceKey(p.Tenants, p.Keys)
	r.Use(func(c *gin.Context) {
		if p.Usage != nil {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), types.UsageRecorderContextKey, p.Usage))
		}
		c.Next()
	})
	v1 := r.Group("/api/v1", keyAuth, handler.OperationStore(p.Operations),
		middleware.AuditServiceProvider(p.Audit), g.apiKeyAuthorizer.Middleware())
	// File references must remain revocable through the knowledge API.
	v1.Use(func(c *gin.Context) {
		mode, err := storageurl.ParseMode(c.Query(storageurl.QueryParam))
		switch {
		case err != nil:
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		case mode == storageurl.ModePublic:
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Use authenticated knowledge file references"})
		default:
			c.Request = c.Request.WithContext(storageurl.WithForcedHandleMode(c.Request.Context()))
			c.Next()
		}
	})

	RegisterKnowledgeBaseRoutes(v1, p.KBHandler, g)
	RegisterKnowledgeRoutes(v1, p.KnowledgeHandler, g)
	g.apiKeyRoute(v1, http.MethodGet, "/operations/:id", apiKeyIngest(apiKeyFullAccess()), p.KnowledgeHandler.GetSourceOperation)
	RegisterChunkRoutes(v1, p.ChunkHandler, g)
	RegisterFAQRoutes(v1, p.FAQHandler, g)
	RegisterKnowledgeTagRoutes(v1, p.TagHandler, g)
	RegisterWikiPageRoutes(v1, p.WikiHandler, g)
	RegisterImageAttrRoutes(v1, p.KBHandler, g)
	RegisterKnowledgeBaseActivityRoutes(v1, p.AuditHandler, g)
	if ModuleEnabled("CHUNK_PREVIEW") {
		RegisterChunkerDebugRoutes(v1, g)
	}
	serveKBScopedFiles(v1, g, p.Tenants, p.Files, p.Storage, p.Resources)
	g.apiKeyRoute(v1, http.MethodPost, "/knowledge-search", apiKeyRetrieve(apiKeyFullAccess()), p.SearchHandler.Search)
	if ModuleEnabled("AGENT_TOOLS") {
		knowledgeTools := handler.KnowledgeTools{Bases: p.KnowledgeBases, Documents: p.Knowledge,
			Chunks: p.Chunks, Models: p.Models, Wiki: p.WikiService}
		g.apiKeyRoute(v1, http.MethodPost, "/knowledge-tools/:tool", apiKeyRetrieve(apiKeyFullAccess()), knowledgeTools.Run)
		g.apiKeyRoute(v1, http.MethodPost, "/knowledge-wiki-issues", apiKeyIngest(apiKeyFullAccess()), knowledgeTools.FlagWikiIssue)
	}

	RegisterModelRoutes(v1, p.ModelHandler, p.ModelCredentials, g)
	if ModuleEnabled("INITIALIZATION") {
		RegisterInitializationRoutes(v1, p.Initialization, g)
	}
	RegisterVectorStoreRoutes(v1, p.VectorStores, g)
	RegisterStorageBackendRoutes(v1, p.StorageBackends, g)
	RegisterDataSourceRoutes(v1, p.DataSources, p.DataSourceCredentials, g)
	g.apiKeyRoute(v1, http.MethodGet, "/tenants/kv/:key", apiKeyManageTenantSettings(apiKeyFullAccess()), p.TenantSettings.GetTenantKV)
	g.apiKeyRoute(v1, http.MethodPut, "/tenants/kv/:key", apiKeyManageTenantSettings(apiKeyFullAccess()), p.TenantSettings.UpdateTenantKV)
	registerOperations(v1, p.System, p.AuditHandler, g)
	g.apiKeyRoute(v1, http.MethodGet, "/system/admin/runtime/metrics", apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeRead, types.APIKeyCapabilitySystemRuntimeManage), runtimeMetrics(p))
	g.assertAPIKeyPoliciesMatchRoutes(r)
	return r
}

func registerOperations(v1 *gin.RouterGroup, h *handler.SystemHandler, audit *handler.AuditLogHandler, g *rbacGuards) {
	system := g.apiKeyGroup(v1.Group("/system"), apiKeyManageVectorStores(apiKeyFullAccess()))
	system.GET("/info", h.GetSystemInfo)
	system.GET("/parser-engines", h.ListParserEngines)
	system.POST("/parser-engines/check", h.CheckParserEngines)
	system.GET("/storage-engine-status", h.GetStorageEngineStatus)
	system.POST("/storage-engine-check", h.CheckStorageEngine)

	admin := v1.Group("/system/admin")
	read := g.apiKeyGroup(admin, apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeRead, types.APIKeyCapabilitySystemRuntimeManage))
	write := g.apiKeyGroup(admin, apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeManage))
	read.GET("/runtime/queues", h.GetRuntimeQueues)
	read.GET("/runtime/documents", h.ListDocumentProgress)
	read.GET("/runtime/documents/:knowledge_id", h.GetDocumentProgress)
	read.GET("/runtime/queues/:queue/tasks", h.ListRuntimeTasks)
	write.POST("/runtime/documents/wiki-start", h.StartDocumentWiki)
	write.POST("/runtime/queues/:queue/tasks/:task_id/actions/:action", h.MutateRuntimeTask)
	write.DELETE("/runtime/queues/:queue/archived", h.PurgeArchivedRuntimeTasks)
	g.apiKeyRoute(admin, http.MethodGet, "/audit-log", apiKeyPlatform(types.APIKeyCapabilitySystemAuditRead), audit.ListSystemAuditLog)
}
