package chatpipeline

import (
	"context"
	"os"
	"strconv"

	"knowledge-base-core/internal/models/rerank"
	"knowledge-base-core/internal/types"
)

type searchRequestKey struct{}

// Request-local; never share authorization decisions or models across requests.
type SearchRequest struct {
	Bases   map[string]*types.KnowledgeBase
	Model   rerank.Reranker
	ModelID string
	slots   chan struct{}
}

func WithSearchRequest(ctx context.Context) (context.Context, *SearchRequest) {
	n, err := strconv.Atoi(os.Getenv("KB_CORE_SEARCH_CONCURRENCY"))
	if err != nil || n < 1 || n > 64 {
		n = 4
	}
	r := &SearchRequest{slots: make(chan struct{}, n)}
	return context.WithValue(ctx, searchRequestKey{}, r), r
}

func Request(ctx context.Context) *SearchRequest {
	r, _ := ctx.Value(searchRequestKey{}).(*SearchRequest)
	return r
}

func LoadBases(ctx context.Context, ids []string, load func(context.Context, []string) ([]*types.KnowledgeBase, error)) ([]*types.KnowledgeBase, error) {
	r := Request(ctx)
	if r == nil || r.Bases == nil {
		return load(ctx, ids)
	}
	out := make([]*types.KnowledgeBase, 0, len(ids))
	for _, id := range ids {
		kb := r.Bases[id]
		if kb == nil {
			return load(ctx, ids)
		}
		copy := *kb
		out = append(out, &copy)
	}
	return out, nil
}

// Acquire only at leaf calls. Group coordinators wait for children and must
// not hold a permit while doing so.
func AcquireSearch(ctx context.Context) (func(), error) {
	r := Request(ctx)
	if r == nil {
		return func() {}, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-r.slots
			return nil, err
		}
		return func() { <-r.slots }, nil
	}
}
