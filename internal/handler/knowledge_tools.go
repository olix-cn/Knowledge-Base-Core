package handler

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apperrors "knowledge-base-core/internal/errors"
	kt "knowledge-base-core/internal/knowledgetools"
	"knowledge-base-core/internal/models/rerank"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// KnowledgeTools executes the same scoped tools as the upstream knowledge
// agent. Conversation state and model execution belong to the caller.
type KnowledgeTools struct {
	Bases     interfaces.KnowledgeBaseService
	Documents interfaces.KnowledgeService
	Chunks    interfaces.ChunkService
	Models    interfaces.ModelService
	Wiki      interfaces.WikiPageService
	Graph     interfaces.RetrieveGraphRepository
}

func (h KnowledgeTools) Run(c *gin.Context) {
	h.run(c, c.Param("tool"), false)
}

func (h KnowledgeTools) FlagWikiIssue(c *gin.Context) {
	h.run(c, kt.ToolWikiFlagIssue, true)
}

func (h KnowledgeTools) run(c *gin.Context, name string, allowIssue bool) {
	ctx := c.Request.Context()
	var in struct {
		KBs         []string        `json:"knowledge_base_ids" binding:"required,min=1"`
		Args        json.RawMessage `json:"arguments" binding:"required"`
		RerankModel *string         `json:"rerank_model_id"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if err := c.ShouldBindJSON(&in); err != nil {
		_ = c.Error(apperrors.NewBadRequestError("Invalid knowledge tool request"))
		return
	}
	if err := types.AuthorizeTenantAPIKeyKnowledgeBases(ctx, in.KBs...); err != nil {
		_ = c.Error(err)
		return
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		_ = c.Error(apperrors.NewForbiddenError("Missing tenant"))
		return
	}
	bases, err := h.Bases.GetKnowledgeBasesByIDsOnly(ctx, in.KBs)
	if err != nil {
		_ = c.Error(apperrors.NewInternalServerError("Could not resolve knowledge scope"))
		return
	}
	targets := types.SearchTargets{}
	var wikiIDs []string
	for _, kb := range bases {
		if kb == nil || kb.TenantID != tenantID {
			_ = c.Error(apperrors.NewForbiddenError("Invalid knowledge scope"))
			return
		}
		targets = append(targets, &types.SearchTarget{Type: types.SearchTargetTypeKnowledgeBase, TenantID: tenantID, KnowledgeBaseID: kb.ID})
		if kb.IsWikiEnabled() {
			wikiIDs = append(wikiIDs, kb.ID)
		}
	}
	if len(targets) != len(in.KBs) {
		_ = c.Error(apperrors.NewForbiddenError("Invalid knowledge scope"))
		return
	}
	var tool kt.Tool
	switch name {
	case kt.ToolSearchKnowledge:
		var model rerank.Reranker
		var config *types.RetrievalConfig
		if tenant, ok := types.TenantInfoFromContext(ctx); ok && tenant != nil && tenant.ID == tenantID {
			config = tenant.RetrievalConfig
		}
		id := ""
		if in.RerankModel != nil {
			id = *in.RerankModel
		} else if config != nil {
			id = config.RerankModelID
		}
		if in.RerankModel == nil && id == "" {
			models, err := h.Models.ListModels(ctx)
			if err != nil {
				_ = c.Error(apperrors.NewInternalServerError("Could not resolve rerank model"))
				return
			}
			if m := types.PickDefaultModel(models, types.ModelTypeRerank); m != nil {
				id = m.ID
			}
		}
		if id != "" {
			model, err = h.Models.GetRerankModel(ctx, id)
			if err != nil {
				_ = c.Error(apperrors.NewBadRequestError("Rerank model unavailable"))
				return
			}
		}
		tool = kt.NewSearchKnowledgeTool(h.Bases, h.Documents, h.Chunks, targets, model, config).WithBases(bases)
	case kt.ToolListDocuments:
		tool = kt.NewListDocumentsTool(h.Documents, targets)
	case kt.ToolReadDocument:
		tool = kt.NewReadDocumentTool(h.Documents, h.Chunks, targets)
	case kt.ToolWikiSearch:
		tool = kt.NewWikiSearchTool(h.Wiki, h.Documents, kt.NewWikiScopesFromSearchTargets(targets, wikiIDs), nil)
	case kt.ToolWikiReadPage:
		tool = kt.NewWikiReadPageTool(h.Wiki, h.Documents, kt.NewWikiScopesFromSearchTargets(targets, wikiIDs), nil)
	case kt.ToolWikiFlagIssue:
		if !allowIssue {
			_ = c.Error(apperrors.NewForbiddenError("Issue reporting requires write access"))
			return
		}
		tool = kt.NewWikiFlagIssueTool(h.Wiki, wikiIDs).WithKnowledgeScope(h.Documents, targets)
	case kt.ToolQueryKnowledgeGraph:
		tool = kt.NewQueryKnowledgeGraphTool(h.Bases, targets).WithKnowledgeScope(h.Documents).WithGraph(h.Graph, h.Chunks.GetRepository())
	default:
		_ = c.Error(apperrors.NewBadRequestError("Unknown knowledge tool"))
		return
	}
	result, err := tool.Execute(ctx, in.Args)
	if result == nil {
		_ = c.Error(apperrors.NewInternalServerError("Knowledge tool failed"))
		return
	}
	// Tool-level failures (e.g. an out-of-range offset) carry actionable
	// continuation metadata and must reach the model as tool responses.
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"ok": err == nil && result.Success, "output": result.Output, "data": result.Data, "error": result.Error,
	}})
}
