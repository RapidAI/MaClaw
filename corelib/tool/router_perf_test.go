package tool

import (
	"sync"
	"testing"
	"time"
)

type blockingTestReranker struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingTestReranker) Rerank(query string, candidates []CandidateSummary, topK int) ([]string, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	if len(candidates) == 0 {
		return nil, nil
	}
	return []string{candidates[0].Name}, nil
}

func makeRouterTestTool(name, desc string) map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        name,
			"description": desc,
			"parameters":  map[string]interface{}{"type": "object"},
		},
	}
}

func TestRouterBM25CacheReusesIndexAcrossAlternatingPools(t *testing.T) {
	r := NewRouter(nil)
	poolA := []map[string]interface{}{
		makeRouterTestTool("read_file", "Read contents of a local file from disk"),
		makeRouterTestTool("write_file", "Write contents to a local file on disk"),
		makeRouterTestTool("web_search", "Search the public web for information"),
	}
	poolB := []map[string]interface{}{
		makeRouterTestTool("read_file", "Read contents of a local file from disk"),
		makeRouterTestTool("list_directory", "List files and directories inside a folder"),
		makeRouterTestTool("web_fetch", "Fetch a web page by URL"),
	}

	_ = r.RouteWithOptions("read local file", poolA, RouteOptions{SkipUnifiedClassifier: true})
	_ = r.RouteWithOptions("list directory files", poolB, RouteOptions{SkipUnifiedClassifier: true})

	r.bm25CacheMu.Lock()
	if len(r.bm25Cache) != 2 {
		r.bm25CacheMu.Unlock()
		t.Fatalf("expected 2 cached BM25 indexes after alternating pools, got %d", len(r.bm25Cache))
	}
	idxB := r.bm25Cache[0].index
	idxA := r.bm25Cache[1].index
	r.bm25CacheMu.Unlock()

	// Alternating back to poolA must hit the LRU entry without rebuilding a new index.
	_ = r.RouteWithOptions("read local file", poolA, RouteOptions{SkipUnifiedClassifier: true})

	r.bm25CacheMu.Lock()
	defer r.bm25CacheMu.Unlock()
	if len(r.bm25Cache) != 2 {
		t.Fatalf("expected cache size to remain 2, got %d", len(r.bm25Cache))
	}
	if r.bm25Cache[0].index != idxA {
		t.Fatalf("expected poolA index pointer to be reused and promoted to MRU")
	}
	if r.bm25Cache[1].index != idxB {
		t.Fatalf("expected poolB index pointer to remain warm in LRU slot 1")
	}
}

func TestRouterConcurrentRouteDoesNotBlockBehindReranker(t *testing.T) {
	r := NewRouter(nil)
	blocker := &blockingTestReranker{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	r.SetReranker(blocker)

	// Build enough provisioned candidate tools (> MaxToolBudget) so reranker triggers on call 1.
	names := numberedFixtureNames("perf_tool_", MaxToolBudget+6)
	provisionRouterFixtureTools(t, names...)
	manyTools := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		manyTools = append(manyTools, makeRouterTestTool(name, "Custom utility tool "+name))
	}
	smallTools := []map[string]interface{}{
		makeRouterTestTool("read_file", "Read a file"),
		makeRouterTestTool("write_file", "Write a file"),
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = r.RouteWithOptions("run custom utility tool", manyTools, RouteOptions{SkipUnifiedClassifier: true})
	}()

	select {
	case <-blocker.started:
	case <-time.After(5 * time.Second):
		close(blocker.release)
		t.Fatal("timed out waiting for first route call to enter reranker")
	}

	// Second concurrent RouteWithOptions / RecommendWithOptions on a smaller tool
	// pool (no reranker) must complete promptly while call 1 is blocked in reranker.
	done := make(chan struct{})
	go func() {
		_, _ = r.RecommendWithOptions("read file", smallTools, RouteOptions{SkipUnifiedClassifier: true})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(blocker.release)
		t.Fatal("concurrent RecommendWithOptions blocked behind slow reranker; r.mu must not be held during inference")
	}

	close(blocker.release)
	wg.Wait()
}
