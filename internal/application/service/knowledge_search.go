package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"sort"

	chatpipeline "knowledge-base-core/internal/application/service/chat_pipeline"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/tracing/langfuse"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type KnowledgeSearchService struct {
	tenantService        interfaces.TenantService
	knowledgeBaseService interfaces.KnowledgeBaseService
	knowledgeService     interfaces.KnowledgeService
	modelService         interfaces.ModelService
	eventManager         *chatpipeline.EventManager
}

func NewKnowledgeSearchService(tenants interfaces.TenantService, bases interfaces.KnowledgeBaseService,
	knowledge interfaces.KnowledgeService, models interfaces.ModelService, chunks interfaces.ChunkRepository,
	chunkService interfaces.ChunkService,
) *KnowledgeSearchService {
	events := chatpipeline.NewEventManager()
	chatpipeline.NewPluginSearch(events, bases, knowledge)
	chatpipeline.NewPluginRerank(events, models, bases)
	chatpipeline.NewPluginMerge(events, chunks, chunkService)
	chatpipeline.NewPluginFilterTopK(events)
	return &KnowledgeSearchService{tenants, bases, knowledge, models, events}
}

// SearchKnowledge performs knowledge base search without LLM summarization
// knowledgeBaseIDs: list of knowledge base IDs to search (supports multi-KB)
// knowledgeIDs: list of specific knowledge (file) IDs to search
// opts: caller overrides of the tenant RetrievalConfig; nil keeps it
func (s *KnowledgeSearchService) SearchKnowledge(ctx context.Context,
	knowledgeBaseIDs []string, knowledgeIDs []string, tagScopes []types.TagScope, query string,
	opts *types.KnowledgeSearchOptions,
) (*types.RetrievalResult, error) {
	logger.Info(ctx, "Start knowledge base search without LLM summary")
	logger.Infof(ctx, "Knowledge base search parameters, knowledge base IDs: %v, knowledge IDs: %v, tag scopes: %d, query: %s",
		knowledgeBaseIDs, knowledgeIDs, len(tagScopes), query)
	if opts == nil {
		opts = &types.KnowledgeSearchOptions{}
	}
	if opts.DisableVectorMatch && opts.DisableKeywordsMatch {
		return nil, apperrors.NewBadRequestError("disable_vector_match and disable_keywords_match cannot both be true")
	}

	// Get tenant ID from context
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		logger.Error(ctx, "Failed to get tenant ID from context")
		return nil, fmt.Errorf("workspace ID not found in context")
	}

	// Load tenant-level retrieval config (nil is safe — GetEffective* methods handle nil receiver)
	var rc *types.RetrievalConfig
	if tenant, ok := types.TenantInfoFromContext(ctx); ok && tenant != nil && tenant.ID == tenantID {
		rc = tenant.RetrievalConfig
	} else if tenant, err := s.tenantService.GetTenantByID(ctx, tenantID); err == nil && tenant != nil {
		rc = tenant.RetrievalConfig
	}

	// Resolve the rerank model before retrieving so a bad model_id costs
	// nothing. No rerank object means "rerank with the tenant config", which
	// is what this endpoint has always done.
	rerankDisabled := opts.Rerank != nil && !opts.Rerank.IsEnabled()
	var rerankModelID, rerankModelSource string
	if !rerankDisabled {
		requested := ""
		if opts.Rerank != nil {
			requested = opts.Rerank.ModelID
		}
		var err error
		rerankModelID, rerankModelSource, err = resolveRerankModelID(ctx, s.modelService, requested, rc)
		if err != nil {
			return nil, err
		}
	}
	// A model that cannot be loaded degrades to the retrieval order, as on
	// hybrid-search, instead of failing the search in the rerank stage.
	var unavailable *types.RerankDiagnostics
	if rerankModelID != "" {
		if _, err := s.modelService.GetRerankModel(ctx, rerankModelID); err != nil {
			logger.Warnf(ctx, "Rerank model %s unavailable, searching without rerank: %v", rerankModelID, err)
			unavailable = &types.RerankDiagnostics{
				Outcome: types.RerankOutcomeModelUnavailable,
				ModelID: rerankModelID,
				Error:   err.Error(),
			}
			rerankModelID = ""
		}
	}

	// Build unified search targets (computed once, used throughout pipeline)
	searchTargets, err := s.buildSearchTargets(ctx, tenantID, knowledgeBaseIDs, knowledgeIDs, tagScopes)
	if err != nil {
		return nil, err
	}

	pipeline := &types.RetrievalPipeline{
		PipelineRequest: types.PipelineRequest{
			Query:                query,
			SearchTargets:        searchTargets,
			EmbeddingTopK:        rc.GetEffectiveEmbeddingTopK(),
			VectorThreshold:      rc.GetEffectiveVectorThreshold(),
			KeywordThreshold:     rc.GetEffectiveKeywordThreshold(),
			DisableVectorMatch:   opts.DisableVectorMatch,
			DisableKeywordsMatch: opts.DisableKeywordsMatch,
			QueryImage:           opts.QueryImage,
			RerankModelID:        rerankModelID,
			RerankTopK:           rc.GetEffectiveRerankTopK(),
			RerankThreshold:      rc.GetEffectiveRerankThreshold(),
		},
	}
	applyKnowledgeSearchOverrides(pipeline, opts)

	results, err := s.runKnowledgeSearchPipeline(ctx, pipeline, len(searchTargets))
	if err != nil {
		// A request-level failure wrapped by the pipeline (a KB whose
		// embedding model has no image side, an unembeddable query image)
		// keeps its status code: IsAppError is a bare assertion and does not
		// unwrap, so re-surface the typed error here or it reaches the
		// client as a 500.
		var appErr *apperrors.AppError
		if stderrors.As(err, &appErr) {
			return nil, appErr
		}
		return nil, err
	}

	diag := pipeline.RerankDiagnostics
	switch {
	case rerankDisabled:
		diag = &types.RerankDiagnostics{Outcome: types.RerankOutcomeDisabled}
	case unavailable != nil:
		diag = unavailable
		diag.Threshold, diag.EffectiveThreshold = pipeline.RerankThreshold, pipeline.RerankThreshold
	case diag == nil:
		// Retrieval found nothing, so the rerank stage never ran.
		diag = &types.RerankDiagnostics{
			Outcome:            types.RerankOutcomeNoCandidates,
			ModelID:            rerankModelID,
			Threshold:          pipeline.RerankThreshold,
			EffectiveThreshold: pipeline.RerankThreshold,
		}
	}
	diag.ModelSource = rerankModelSource
	if rerankDisabled {
		diag.ModelSource = ""
	}
	if rerankDisabled || unavailable != nil {
		// The rerank stage did not run; the results are the retrieval order.
		diag.CandidateCount = len(results)
	}
	diag.ResultCount = len(results)

	logger.Infof(ctx, "Knowledge base search completed, found %d results, rerank outcome: %s",
		len(results), diag.Outcome)
	return &types.RetrievalResult{Results: results, Meta: types.RetrievalMeta{Rerank: diag}}, nil
}

func (s *KnowledgeSearchService) buildSearchTargets(ctx context.Context, tenantID uint64, kbIDs, documentIDs []string, tagScopes []types.TagScope) (types.SearchTargets, error) {
	kbIDs = uniqueNonEmptyStrings(kbIDs)
	documentIDs = uniqueNonEmptyStrings(documentIDs)
	tagsByKB := mergeTagScopesByKB(tagScopes)
	scopedKBs := append([]string(nil), kbIDs...)
	for kbID := range tagsByKB {
		scopedKBs = append(scopedKBs, kbID)
	}
	if err := types.AuthorizeTenantAPIKeyKnowledgeBases(ctx, scopedKBs...); err != nil {
		return nil, err
	}

	filesByKB := make(map[string][]string)
	if len(documentIDs) > 0 {
		documents, err := s.knowledgeService.GetKnowledgeBatch(ctx, tenantID, documentIDs)
		if err != nil {
			return nil, fmt.Errorf("load search documents: %w", err)
		}
		found := make(map[string]bool, len(documents))
		for _, doc := range documents {
			if doc == nil || doc.TenantID != tenantID || doc.KnowledgeBaseID == "" {
				continue
			}
			found[doc.ID] = true
			filesByKB[doc.KnowledgeBaseID] = append(filesByKB[doc.KnowledgeBaseID], doc.ID)
			scopedKBs = append(scopedKBs, doc.KnowledgeBaseID)
		}
		if len(found) != len(documentIDs) {
			return nil, apperrors.NewForbiddenError("One or more search documents are outside the accessible scope")
		}
	}

	scopedKBs = uniqueNonEmptyStrings(scopedKBs)
	if err := types.AuthorizeTenantAPIKeyKnowledgeBases(ctx, scopedKBs...); err != nil {
		return nil, err
	}
	bases, err := s.knowledgeBaseService.GetKnowledgeBasesByIDsOnly(ctx, scopedKBs)
	if err != nil {
		return nil, fmt.Errorf("load search knowledge bases: %w", err)
	}
	byID := make(map[string]*types.KnowledgeBase, len(bases))
	for _, kb := range bases {
		if kb != nil && kb.TenantID == tenantID {
			byID[kb.ID] = kb
		}
	}
	fullKBs := make(map[string]bool, len(kbIDs))
	for _, id := range kbIDs {
		fullKBs[id] = true
	}
	sort.Strings(scopedKBs)
	targets := make(types.SearchTargets, 0, len(scopedKBs))
	for _, kbID := range scopedKBs {
		kb := byID[kbID]
		if kb == nil {
			return nil, apperrors.NewForbiddenError("One or more search knowledge bases are outside the accessible scope")
		}
		target := &types.SearchTarget{
			Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: kbID, TenantID: tenantID,
		}
		tagIDs := tagsByKB[kbID]
		fileIDs := uniqueNonEmptyStrings(filesByKB[kbID])
		switch {
		case len(tagIDs) > 0:
			target.ScopeTagIDs = tagIDs
			target.DisableRecallThresholds = true
			if kb.Type == types.KnowledgeBaseTypeFAQ {
				target.TagIDs = tagIDs
			} else {
				matching, err := s.knowledgeService.ListKnowledgeIDsByTagIDs(ctx, tenantID, kbID, tagIDs)
				if err != nil {
					return nil, fmt.Errorf("resolve tagged search documents: %w", err)
				}
				if len(fileIDs) > 0 {
					matching = intersectStrings(matching, fileIDs)
				}
				fileIDs = uniqueNonEmptyStrings(matching)
				if len(fileIDs) == 0 {
					continue
				}
			}
		case fullKBs[kbID]:
			fileIDs = nil
		}
		if len(fileIDs) > 0 {
			target.Type = types.SearchTargetTypeKnowledge
			target.KnowledgeIDs = fileIDs
			target.DisableRecallThresholds = true
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// applyKnowledgeSearchOverrides applies the caller's knowledge-search
// overrides on top of the tenant RetrievalConfig defaults in pipeline.
func applyKnowledgeSearchOverrides(pipeline *types.RetrievalPipeline, opts *types.KnowledgeSearchOptions) {
	if opts.VectorThreshold != nil {
		pipeline.VectorThreshold = *opts.VectorThreshold
	}
	if opts.KeywordThreshold != nil {
		pipeline.KeywordThreshold = *opts.KeywordThreshold
	}
	pipeline.ParentSlotAggregation = opts.ParentSlotAggregation
	// The final FILTER_TOP_K stage cuts to RerankTopK whether or not the
	// rerank stage runs, so it is the result count. Recall must be at least
	// as deep for the count to be reachable.
	if opts.MatchCount > 0 {
		pipeline.RerankTopK = opts.MatchCount
	}
	if opts.Rerank != nil {
		if opts.Rerank.TopK > 0 {
			pipeline.RerankTopK = opts.Rerank.TopK
		}
		if opts.Rerank.Threshold != nil {
			pipeline.RerankThreshold = *opts.Rerank.Threshold
		}
	}
	pipeline.EmbeddingTopK = max(pipeline.EmbeddingTopK, pipeline.RerankTopK)
}

// runKnowledgeSearchPipeline runs the retrieval-only pipeline stages and
// returns the merged results. An empty search or an all-rejecting rerank is
// an empty result, not an error.
func (s *KnowledgeSearchService) runKnowledgeSearchPipeline(
	ctx context.Context,
	pipeline *types.RetrievalPipeline,
	targetCount int,
) ([]*types.SearchResult, error) {
	if targetCount == 0 {
		logger.Warn(ctx, "No search targets available, returning empty results")
		return []*types.SearchResult{}, nil
	}

	// Use specific event list, only including retrieval-related events, not LLM summarization
	searchEvents := []types.EventType{
		types.CHUNK_SEARCH, // Vector search
		types.CHUNK_RERANK, // Rerank search results
		types.CHUNK_MERGE,  // Merge search results
		types.FILTER_TOP_K, // Filter top K results
	}

	logger.Infof(ctx, "Trigger search event list: %v", searchEvents)

	for _, event := range searchEvents {
		logger.Infof(ctx, "Starting to trigger search event: %v", event)
		stageCtx, stageSpan := langfuse.GetManager().StartSpan(ctx, langfuse.SpanOptions{
			Name: "pipeline." + string(event),
			Metadata: map[string]interface{}{
				"event_type": string(event),
				"flow":       "search_knowledge",
			},
		})
		err := s.eventManager.Trigger(stageCtx, event, pipeline)
		var spanErr error
		if err != nil && err != chatpipeline.ErrSearchNothing {
			spanErr = err.Err
		}
		stageSpan.Finish(nil, nil, spanErr)

		if err == chatpipeline.ErrSearchNothing {
			logger.Warnf(ctx, "Event %v triggered, search result is empty", event)
			return []*types.SearchResult{}, nil
		}

		if err != nil {
			logger.Errorf(ctx, "Event triggering failed, event: %v, error type: %s, description: %s, error: %v",
				event, err.ErrorType, err.Description, err.Err)
			return nil, err.Err
		}
		logger.Infof(ctx, "Event %v triggered successfully", event)
	}
	return pipeline.MergeResult, nil
}

func mergeTagScopesByKB(scopes []types.TagScope) map[string][]string {
	byKB := make(map[string][]string)
	seen := make(map[string]map[string]bool)
	for _, scope := range scopes {
		if scope.KnowledgeBaseID == "" {
			continue
		}
		if seen[scope.KnowledgeBaseID] == nil {
			seen[scope.KnowledgeBaseID] = make(map[string]bool)
		}
		for _, tagID := range scope.TagIDs {
			if tagID == "" || seen[scope.KnowledgeBaseID][tagID] {
				continue
			}
			seen[scope.KnowledgeBaseID][tagID] = true
			byKB[scope.KnowledgeBaseID] = append(byKB[scope.KnowledgeBaseID], tagID)
		}
	}
	return byKB
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func intersectStrings(left []string, right []string) []string {
	if len(left) == 0 || len(right) == 0 {
		return nil
	}
	rightSet := make(map[string]bool, len(right))
	for _, value := range right {
		rightSet[value] = true
	}
	out := make([]string, 0)
	for _, value := range left {
		if rightSet[value] {
			out = append(out, value)
		}
	}
	return out
}
