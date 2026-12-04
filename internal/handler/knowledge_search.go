package handler

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/application/service"
	"knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	secutils "knowledge-base-core/internal/utils"
)

type KnowledgeSearchHandler struct {
	retrieval  *service.KnowledgeSearchService
	references *KnowledgeBaseHandler
}

func NewKnowledgeSearchHandler(retrieval *service.KnowledgeSearchService, references *KnowledgeBaseHandler) *KnowledgeSearchHandler {
	return &KnowledgeSearchHandler{retrieval: retrieval, references: references}
}

type MentionedItemRequest struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	KBID string `json:"kb_id"`
}

// SearchKnowledgeRequest defines the request structure for searching knowledge without LLM summarization
type SearchKnowledgeRequest struct {
	// Query is the text query. It is required unless QueryImage is set: an
	// image-only request searches by visual similarity.
	Query string `json:"query"`
	// KnowledgeBaseID is a single KB (for backward compatibility).
	KnowledgeBaseID string `json:"knowledge_base_id"`
	// KnowledgeBaseIDs lists the KBs to search (multi-KB support).
	KnowledgeBaseIDs []string `json:"knowledge_base_ids"`
	// KnowledgeIDs narrows the search to specific knowledge (file) IDs.
	KnowledgeIDs []string `json:"knowledge_ids"`
	// TagIDs filters within a single KB.
	TagIDs []string `json:"tag_ids"`
	// MentionedItems carries optional scoped tag mentions.
	MentionedItems []MentionedItemRequest `json:"mentioned_items"`
	// QueryImage is a base64 (optionally a data URI) image used as the vector
	// query instead of Query text. When both are set the image drives vector
	// recall and the text drives keyword recall and rerank.
	QueryImage string `json:"query_image,omitempty"`

	// Optional overrides of the tenant retrieval config. Omitted fields keep it.
	VectorThreshold      *float64 `json:"vector_threshold,omitempty"`       // Minimum vector similarity
	KeywordThreshold     *float64 `json:"keyword_threshold,omitempty"`      // Minimum keyword score
	MatchCount           int      `json:"match_count,omitempty"`            // Number of results to return
	DisableKeywordsMatch bool     `json:"disable_keywords_match,omitempty"` // Vector recall only
	DisableVectorMatch   bool     `json:"disable_vector_match,omitempty"`   // Keyword recall only
	// ParentSlotAggregation gives one top-k slot to all hits sharing a parent
	// chunk, returning the parent body with the matched child ids.
	ParentSlotAggregation bool                 `json:"parent_slot_aggregation,omitempty"`
	Rerank                *types.RerankOptions `json:"rerank,omitempty"` // Rerank override
}

func (h *KnowledgeSearchHandler) Search(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	logger.Info(ctx, "Start processing knowledge search request")

	// Parse request body
	var request SearchKnowledgeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		logger.Error(ctx, "Failed to parse request data", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	// Validate request parameters. A request needs a text query, a query
	// image, or both: an image alone searches by visual similarity. Whitespace
	// is not text, and a whitespace-only query with no image used to run a
	// search for nothing.
	if strings.TrimSpace(request.Query) == "" && strings.TrimSpace(request.QueryImage) == "" {
		logger.Error(ctx, "Query content is empty")
		c.Error(errors.NewBadRequestError("Query content cannot be empty"))
		return
	}
	queryImage, queryImageType, imageErr := decodeQueryImage(request.QueryImage)
	if imageErr != nil {
		logger.Warnf(ctx, "Rejected query image: %v", imageErr)
		_ = c.Error(errors.NewBadRequestError(imageErr.Error()))
		return
	}

	// Resolve the storage-reference representation before retrieving, so a typo
	// or a rejected scope costs nothing.
	rewriter, err := h.references.resolveResourceRewriter(c)
	if err != nil {
		logger.Warnf(ctx, "Rejected resource URL mode: %v", err)
		_ = c.Error(err)
		return
	}

	// Merge single knowledge_base_id into knowledge_base_ids for backward compatibility
	knowledgeBaseIDs := request.KnowledgeBaseIDs
	if request.KnowledgeBaseID != "" {
		// Check if it's already in the list to avoid duplicates
		found := false
		for _, id := range knowledgeBaseIDs {
			if id == request.KnowledgeBaseID {
				found = true
				break
			}
		}
		if !found {
			knowledgeBaseIDs = append(knowledgeBaseIDs, request.KnowledgeBaseID)
		}
	}

	mentionScopes := tagScopesFromMentionedItems(request.MentionedItems)
	requestTagIDs := dedupRequestStrings(request.TagIDs)
	if err := validateUnscopedTagIDs(orphanTagIDsForScope(requestTagIDs, mentionScopes), secutils.SanitizeForLogArray(knowledgeBaseIDs)); err != nil {
		logger.Error(ctx, err.Error())
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	tagScopes := mergeTagScopesFromRequestIDs(mentionScopes, requestTagIDs, secutils.SanitizeForLogArray(knowledgeBaseIDs))

	if len(knowledgeBaseIDs) == 0 && len(request.KnowledgeIDs) == 0 && len(tagScopes) == 0 {
		logger.Error(ctx, "No knowledge base IDs, knowledge IDs, or tag scopes provided")
		c.Error(errors.NewBadRequestError("At least one knowledge_base_id, knowledge_base_ids, knowledge_ids, or scoped tag must be provided"))
		return
	}
	opts, err := knowledgeSearchOptions(&request)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	opts.QueryImage = queryImage
	opts.QueryImageMediaType = queryImageType
	// An image query has no keyword form: recall runs in the image vector
	// space the index stored image chunks in, so with vector match disabled
	// this request can never return a result.
	if queryImage != nil && opts.DisableVectorMatch {
		_ = c.Error(errors.NewBadRequestError(
			"query_image matches by vector similarity; disable_vector_match leaves it nothing to search"))
		return
	}

	logger.Infof(
		ctx,
		"Knowledge search request, knowledge base IDs: %v, knowledge IDs: %v, tag scopes: %d, query: %s",
		secutils.SanitizeForLogArray(knowledgeBaseIDs),
		secutils.SanitizeForLogArray(request.KnowledgeIDs),
		len(tagScopes),
		secutils.SanitizeForLog(request.Query),
	)

	// Directly call knowledge retrieval service without LLM summarization
	retrieval, err := h.retrieval.SearchKnowledge(
		ctx, knowledgeBaseIDs, request.KnowledgeIDs, tagScopes, request.Query, opts,
	)
	if err != nil {
		// Typed AppErrors (e.g. an unknown rerank model_id) keep their code.
		if appErr, ok := errors.IsAppError(err); ok {
			_ = c.Error(appErr)
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Knowledge search completed, found %d results", len(retrieval.Results))
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    rewriter.CopyReferences(ctx, retrieval.Results),
		"meta":    retrieval.Meta,
	})
}

// maxQueryImageBytes bounds a query image so one request cannot turn into a
// large embed call. Multimodal embedding models work on far smaller images.
const maxQueryImageBytes = 8 << 20 // 8 MiB

// queryImageMediaTypes are the image types a multimodal embedder accepts.
var queryImageMediaTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

// decodeQueryImage decodes a base64 or data-URI query image and reports its
// MIME type. An empty value means "no image". Anything undecodable, too large,
// or not a supported image type is an error: silently dropping it would run a
// text search the caller did not ask for.
func decodeQueryImage(raw string) ([]byte, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}
	declared := ""
	if strings.HasPrefix(raw, "data:") {
		header, payload, ok := strings.Cut(raw, ",")
		if !ok {
			return nil, "", fmt.Errorf("query_image data URI is missing its payload")
		}
		if !strings.HasSuffix(header, ";base64") {
			return nil, "", fmt.Errorf("query_image data URI must be base64 encoded")
		}
		declared = strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
		raw = payload
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, "", fmt.Errorf("query_image is not valid base64: %w", err)
	}
	if len(decoded) == 0 {
		return nil, "", fmt.Errorf("query_image decoded to no bytes")
	}
	if len(decoded) > maxQueryImageBytes {
		return nil, "", fmt.Errorf("query_image exceeds %d bytes", maxQueryImageBytes)
	}
	// The bytes decide, not the declaration: whatever the label says, the
	// embedder receives these bytes as this type, and a text payload labelled
	// image/png used to pass this gate only to fail downstream as a 500. A
	// declaration that disagrees with the content is a client bug worth
	// naming here, not a label to quietly adopt.
	mediaType := http.DetectContentType(decoded)
	if declared != "" && normalizeImageMediaType(declared) != mediaType {
		return nil, "", fmt.Errorf("query_image is declared as %q but its content is %s", declared, mediaType)
	}
	if _, ok := queryImageMediaTypes[mediaType]; !ok {
		return nil, "", fmt.Errorf("query_image must be one of png, jpeg, webp or gif, got %q", mediaType)
	}
	return decoded, mediaType, nil
}

// normalizeImageMediaType folds the common "image/jpg" spelling into the
// registered name so a harmless alias does not read as a mismatch.
func normalizeImageMediaType(mediaType string) string {
	if mediaType == "image/jpg" {
		return "image/jpeg"
	}
	return mediaType
}

// knowledgeSearchOptions validates the retrieval overrides of a
// knowledge-search request.
func knowledgeSearchOptions(request *SearchKnowledgeRequest) (*types.KnowledgeSearchOptions, error) {
	if request.MatchCount < 0 {
		return nil, fmt.Errorf("match_count must not be negative")
	}
	if request.MatchCount > types.MaxRequestedResults {
		return nil, fmt.Errorf("match_count must not exceed %d", types.MaxRequestedResults)
	}
	if request.DisableVectorMatch && request.DisableKeywordsMatch {
		return nil, fmt.Errorf("disable_vector_match and disable_keywords_match cannot both be true")
	}
	if err := request.Rerank.Validate(); err != nil {
		return nil, err
	}
	return &types.KnowledgeSearchOptions{
		VectorThreshold:       request.VectorThreshold,
		KeywordThreshold:      request.KeywordThreshold,
		MatchCount:            request.MatchCount,
		DisableKeywordsMatch:  request.DisableKeywordsMatch,
		DisableVectorMatch:    request.DisableVectorMatch,
		ParentSlotAggregation: request.ParentSlotAggregation,
		Rerank:                request.Rerank,
	}, nil
}

func tagScopesFromMentionedItems(items []MentionedItemRequest) []types.TagScope {
	byKB := make(map[string][]string)
	seen := make(map[string]map[string]bool)
	for _, item := range items {
		if item.Type != "tag" || item.ID == "" || item.KBID == "" {
			continue
		}
		if seen[item.KBID] == nil {
			seen[item.KBID] = make(map[string]bool)
		}
		if seen[item.KBID][item.ID] {
			continue
		}
		seen[item.KBID][item.ID] = true
		byKB[item.KBID] = append(byKB[item.KBID], item.ID)
	}
	scopes := make([]types.TagScope, 0, len(byKB))
	for kbID, tagIDs := range byKB {
		scopes = append(scopes, types.TagScope{KnowledgeBaseID: kbID, TagIDs: tagIDs})
	}
	return scopes
}

// orphanTagIDsForScope returns tag IDs from the request that are not already
// covered by scoped mentions.
func orphanTagIDsForScope(tagIDs []string, scopes []types.TagScope) []string {
	if len(tagIDs) == 0 {
		return nil
	}
	covered := make(map[string]bool)
	for _, scope := range scopes {
		for _, id := range scope.TagIDs {
			covered[id] = true
		}
	}
	orphan := make([]string, 0, len(tagIDs))
	for _, id := range tagIDs {
		if id != "" && !covered[id] {
			orphan = append(orphan, id)
		}
	}
	return orphan
}

// validateUnscopedTagIDs rejects bare tag_ids that cannot be attached to a KB.
func validateUnscopedTagIDs(orphan []string, kbIDs []string) error {
	if len(orphan) == 0 {
		return nil
	}
	if len(kbIDs) == 1 {
		return nil
	}
	return fmt.Errorf("tag_ids must be scoped via mentioned_items or exactly one knowledge_base_id")
}

// mergeTagScopesFromRequestIDs supplements tag scopes built from mentioned_items
// with bare tag_ids when the client did not send kb_id on each tag mention.
// Orphan tag IDs are attached to the sole knowledge_base_id when unambiguous.
func mergeTagScopesFromRequestIDs(scopes []types.TagScope, tagIDs, kbIDs []string) []types.TagScope {
	orphan := orphanTagIDsForScope(tagIDs, scopes)
	if len(orphan) == 0 {
		return scopes
	}
	if len(kbIDs) != 1 {
		return scopes
	}
	kbID := kbIDs[0]
	for i, scope := range scopes {
		if scope.KnowledgeBaseID == kbID {
			merged := append(append([]string(nil), scope.TagIDs...), orphan...)
			scopes[i].TagIDs = dedupRequestStrings(merged)
			return scopes
		}
	}
	return append(scopes, types.TagScope{KnowledgeBaseID: kbID, TagIDs: dedupRequestStrings(orphan)})
}

func dedupRequestStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}
