package types

// PipelineRequest is the query and its resolved retrieval options.
type PipelineRequest struct {
	Query                 string
	SearchTargets         SearchTargets
	EmbeddingTopK         int
	VectorThreshold       float64
	KeywordThreshold      float64
	DisableVectorMatch    bool
	DisableKeywordsMatch  bool
	ParentSlotAggregation bool
	QueryImage            []byte
	RerankModelID         string
	RerankTopK            int
	RerankThreshold       float64
}

type PipelineState struct {
	SearchResult      []*SearchResult
	RerankResult      []*SearchResult
	MergeResult       []*SearchResult
	Truncation        *RetrievalTruncation
	RerankDiagnostics *RerankDiagnostics
}

type RetrievalPipeline struct {
	PipelineRequest
	PipelineState
}

const (
	RetrievalStageRerank     = "rerank"
	RetrievalStageMerge      = "merge"
	RetrievalStageFilterTopK = "filter_top_k"
)

// RetrievalTruncation records the first stage that cut the ranked results and
// how many candidates that stage considered.
type RetrievalTruncation struct {
	Stage      string `json:"stage"`
	Candidates int    `json:"candidates"`
}

func (p *RetrievalPipeline) RecordRetrievalCut(stage string, candidates int) {
	if p.Truncation == nil && candidates > 0 {
		p.Truncation = &RetrievalTruncation{Stage: stage, Candidates: candidates}
	}
}

// EventType identifies a retrieval stage in the plugin manager and traces.
type EventType string

const (
	CHUNK_SEARCH EventType = "chunk_search"
	CHUNK_RERANK EventType = "chunk_rerank"
	CHUNK_MERGE  EventType = "chunk_merge"
	FILTER_TOP_K EventType = "filter_top_k"
)
