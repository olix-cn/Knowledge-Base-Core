package chatpipeline

import (
	"context"
	"fmt"
	"strings"

	"knowledge-base-core/internal/models/rerank"
	"knowledge-base-core/internal/reranking"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// PluginRerank implements reranking functionality for chat pipeline
type PluginRerank struct {
	modelService interfaces.ModelService // Service to access rerank models
	// kbService reads the images of image hits for a reranker that scores
	// images. Nil scores them by their text.
	kbService interfaces.KnowledgeBaseService
}

// NewPluginRerank creates a new rerank plugin instance
func NewPluginRerank(
	eventManager *EventManager, modelService interfaces.ModelService, kbService interfaces.KnowledgeBaseService,
) *PluginRerank {
	res := &PluginRerank{
		modelService: modelService,
		kbService:    kbService,
	}
	eventManager.Register(res)
	return res
}

// ActivationEvents returns the event types this plugin handles
func (p *PluginRerank) ActivationEvents() []types.EventType {
	return []types.EventType{types.CHUNK_RERANK}
}

// OnEvent handles reranking events in the chat pipeline
func (p *PluginRerank) OnEvent(ctx context.Context,
	eventType types.EventType, pipeline *types.RetrievalPipeline, next func() *PluginError,
) *PluginError {
	pipelineInfo(ctx, "Rerank", "input", map[string]interface{}{
		"candidate_cnt": len(pipeline.SearchResult),
		"rerank_model":  pipeline.RerankModelID,
		"rerank_thresh": pipeline.RerankThreshold,
		"query":         pipeline.Query,
	})
	diag := &types.RerankDiagnostics{
		ModelID:            pipeline.RerankModelID,
		Threshold:          pipeline.RerankThreshold,
		EffectiveThreshold: pipeline.RerankThreshold,
		CandidateCount:     len(pipeline.SearchResult),
		ResultCount:        len(pipeline.SearchResult),
	}
	pipeline.RerankDiagnostics = diag
	if len(pipeline.SearchResult) == 0 {
		diag.Outcome = types.RerankOutcomeNoCandidates
		pipelineInfo(ctx, "Rerank", "skip", map[string]interface{}{
			"reason": "empty_search_result",
		})
		return next()
	}
	// A pure-image query carries no text to rerank with. Calling the model
	// with an empty query only earns a vendor rejection — recorded as
	// model_error with the vendor's complaint in the diagnostics — before the
	// retrieval order is returned anyway. The candidates and their image
	// content stand on their own.
	if strings.TrimSpace(pipeline.Query) == "" {
		diag.Outcome = types.RerankOutcomeNoQuery
		pipelineWarn(ctx, "Rerank", "skip", map[string]interface{}{
			"reason": "empty_query",
		})
		return next()
	}
	if pipeline.RerankModelID == "" {
		diag.Outcome = types.RerankOutcomeNoModel
		pipelineWarn(ctx, "Rerank", "skip", map[string]interface{}{
			"reason": "empty_model_id",
		})
		return next()
	}

	// Get rerank model from service. A model that cannot be loaded (deleted,
	// misconfigured) degrades to retrieval order like a failed rerank call,
	// as the search APIs do, rather than failing every turn of the session.
	rerankModel, err := func() (rerank.Reranker, error) {
		if r := Request(ctx); r != nil && r.Model != nil && r.ModelID == pipeline.RerankModelID {
			return r.Model, nil
		}
		return p.modelService.GetRerankModel(ctx, pipeline.RerankModelID)
	}()
	if err != nil {
		diag.Outcome = types.RerankOutcomeModelUnavailable
		diag.Error = err.Error()
		pipelineWarn(ctx, "Rerank", "get_model_fallback", map[string]interface{}{
			"model_id": pipeline.RerankModelID,
			"error":    err.Error(),
		})
		return next()
	}

	logRerankInputScoreSample(ctx, pipeline.SearchResult)
	p.skipDisabledGeneratedQuestions(ctx, pipeline.SearchResult)

	opts := reranking.Options{
		Threshold:        pipeline.RerankThreshold,
		TopK:             max(1, pipeline.RerankTopK),
		MaxCandidates:    max(reranking.DefaultMaxCandidates, pipeline.RerankTopK),
		FallbackMinScore: reranking.FallbackMinScore(pipeline.SearchTargets.HasRecallThresholdOverride()),
		ImageKeepScore:   reranking.ImageKeepScoreFor(pipeline.VectorThreshold),
	}
	if p.kbService != nil {
		opts.LoadImage = p.kbService.ReadChunkImage
	}
	res := reranking.Rerank(ctx, rerankModel, pipeline.Query, pipeline.SearchResult, opts)
	*diag = res.Diagnostics
	diag.ModelID = pipeline.RerankModelID

	if diag.Outcome == types.RerankOutcomeModelError {
		// Rerank API failed — fall back to the retrieval results so the
		// pipeline can still return something useful to the caller.
		pipelineWarn(ctx, "Rerank", "api_error_fallback", map[string]interface{}{
			"error":         diag.Error,
			"candidate_cnt": diag.CandidateCount,
		})
		pipeline.SearchResult = res.Results
		return next()
	}

	pipeline.RerankResult = res.Results
	for i := 0; i < min(3, len(res.Scored)); i++ {
		pipelineInfo(ctx, "Rerank", "composite_top", map[string]interface{}{
			"rank":        i + 1,
			"chunk_id":    res.Scored[i].ID,
			"base_score":  res.Scored[i].Metadata["base_score"],
			"final_score": fmt.Sprintf("%.4f", res.Scored[i].Score),
		})
	}

	if len(pipeline.RerankResult) == 0 {
		pipelineWarn(ctx, "Rerank", "output", map[string]interface{}{
			"filtered_cnt": 0,
			"outcome":      diag.Outcome,
			"top_score":    diag.TopScore,
			"threshold":    diag.EffectiveThreshold,
		})
		return ErrSearchNothing
	}
	// Rerank drops candidates before FILTER_TOP_K ever runs: threshold
	// rejection, the MaxCandidates cap and the MMR top-k all hide passage
	// candidates that retrieval produced. Record the cut from the pool the
	// stage received so the prompt can say its passages are a subset, whether
	// or not FILTER_TOP_K finds anything left to cut.
	if dropped := len(pipeline.SearchResult) - len(pipeline.RerankResult); dropped > 0 {
		pipeline.RecordRetrievalCut(types.RetrievalStageRerank, len(pipeline.SearchResult))
		pipelineInfo(ctx, "Rerank", "truncation", map[string]interface{}{
			"stage":      types.RetrievalStageRerank,
			"candidates": len(pipeline.SearchResult),
			"kept":       len(pipeline.RerankResult),
			"dropped":    dropped,
		})
	}
	pipelineInfo(ctx, "Rerank", "output", map[string]interface{}{
		"filtered_cnt": len(pipeline.RerankResult),
		"outcome":      diag.Outcome,
	})
	return next()
}

// skipDisabledGeneratedQuestions applies the live question-generation switch
// to passages that were added after hybrid search, such as graph hits.
func (p *PluginRerank) skipDisabledGeneratedQuestions(ctx context.Context, results []*types.SearchResult) {
	if p.kbService == nil || len(results) == 0 {
		return
	}
	ids := types.SearchResultKnowledgeBaseIDs(results)
	if len(ids) == 0 {
		return
	}
	kbs, err := LoadBases(ctx, ids, p.kbService.GetKnowledgeBasesByIDsOnly)
	if err != nil {
		pipelineWarn(ctx, "Rerank", "question_generation_lookup", map[string]interface{}{
			"error": err.Error(),
		})
		return
	}
	types.ApplySkipGeneratedQuestions(results, types.QuestionGenerationOffIDs(kbs))
}

func logRerankInputScoreSample(ctx context.Context, results []*types.SearchResult) {
	const maxLogRows = 8
	limit := min(maxLogRows, len(results))
	for i := 0; i < limit; i++ {
		sr := results[i]
		pipelineInfo(ctx, "Rerank", "input_score", map[string]interface{}{
			"index":      i,
			"chunk_id":   sr.ID,
			"score":      fmt.Sprintf("%.4f", sr.Score),
			"match_type": sr.MatchType,
		})
	}
	if len(results) > limit {
		pipelineInfo(ctx, "Rerank", "input_score_summary", map[string]interface{}{
			"total":     len(results),
			"logged":    limit,
			"truncated": len(results) - limit,
		})
	}
}
