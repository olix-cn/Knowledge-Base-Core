package chatpipeline

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"knowledge-base-core/internal/types"
)

func TestSearchRequestIsolationAndCancellation(t *testing.T) {
	t.Setenv("KB_CORE_SEARCH_CONCURRENCY", "2")
	ctx, r := WithSearchRequest(context.Background())
	r.Bases = map[string]*types.KnowledgeBase{"a": {ID: "a"}}
	calls := 0
	load := func(context.Context, []string) ([]*types.KnowledgeBase, error) { calls++; return nil, nil }
	rows, err := LoadBases(ctx, []string{"a"}, load)
	if err != nil || len(rows) != 1 || calls != 0 {
		t.Fatal("did not reuse authorized snapshot")
	}
	rows[0].ID = "changed"
	_, _ = LoadBases(ctx, []string{"b"}, load)
	if r.Bases["a"].ID != "a" || calls != 1 {
		t.Fatal("lookup mutated or broadened request scope")
	}
	first, _ := AcquireSearch(ctx)
	second, _ := AcquireSearch(ctx)
	if len(r.slots) != 2 || cap(r.slots) != 2 {
		t.Fatal("unexpected concurrency limit")
	}
	wait, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := AcquireSearch(wait); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	first()
	second()
	if len(r.slots) != 0 {
		t.Fatal("leaked permit")
	}
}

type concurrentSearchProbe struct {
	partialSearchKnowledgeBaseService
	active, peak, calls atomic.Int32
}

func (s *concurrentSearchProbe) HybridSearch(ctx context.Context, id string, _ types.SearchParams) ([]*types.SearchResult, error) {
	n := s.active.Add(1)
	defer s.active.Add(-1)
	s.calls.Add(1)
	for old := s.peak.Load(); n > old && !s.peak.CompareAndSwap(old, n); old = s.peak.Load() {
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Millisecond):
		return []*types.SearchResult{{ID: id, KnowledgeID: id, Content: id}}, nil
	}
}

func TestSearchTwentyTargetsBounded(t *testing.T) {
	t.Setenv("KB_CORE_SEARCH_CONCURRENCY", "4")
	ctx, request := WithSearchRequest(context.Background())
	request.Bases = map[string]*types.KnowledgeBase{}
	s := &concurrentSearchProbe{}
	p := &PluginSearch{knowledgeBaseService: s}
	pipeline := &types.RetrievalPipeline{}
	pipeline.Query = "sample"
	for i := 0; i < 20; i++ {
		id := fmt.Sprint(i)
		request.Bases[id] = &types.KnowledgeBase{ID: id, EmbeddingModelID: id, IndexingStrategy: types.DefaultIndexingStrategy()}
		pipeline.SearchTargets = append(pipeline.SearchTargets, &types.SearchTarget{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: id})
	}
	rows, err := p.searchByTargets(ctx, pipeline)
	t.Logf("targets=%d peak=%d", len(rows), s.peak.Load())
	if err != nil || len(rows) != 20 || s.peak.Load() > 4 || s.peak.Load() < 2 {
		t.Fatalf("unexpected fan-out: %v", err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	_, err = p.searchByTargets(cancelled, pipeline)
	if !errors.Is(err, context.Canceled) || s.calls.Load() != 20 {
		t.Fatal("cancelled request dispatched new work")
	}
}
