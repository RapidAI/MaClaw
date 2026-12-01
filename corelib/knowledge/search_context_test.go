package knowledge

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// blockingQueryEmbedder ignores the search context. Embed blocks until release
// is closed, which is how a context-blind model call used to sit on the
// knowledge read until the caller’s deadline had already expired.
type blockingQueryEmbedder struct {
	model   string
	started chan struct{}
	release <-chan struct{}
	once    sync.Once
	mu      sync.Mutex
	embeds  int
}

func (e *blockingQueryEmbedder) Embed(string) ([]float32, error) {
	e.mu.Lock()
	e.embeds++
	e.mu.Unlock()
	e.once.Do(func() { close(e.started) })
	<-e.release
	return []float32{1, 0}, nil
}

func (e *blockingQueryEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		vec, err := e.Embed(texts[i])
		if err != nil {
			return nil, err
		}
		out[i] = vec
	}
	return out, nil
}

func (e *blockingQueryEmbedder) Dim() int        { return 2 }
func (e *blockingQueryEmbedder) Close()          {}
func (e *blockingQueryEmbedder) ModelID() string { return e.model }

func (e *blockingQueryEmbedder) embedCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.embeds
}

func TestSearchReturnsLexicalHitsWhenQueryEmbedMissesDeadline(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const marker = "域名配置"
	// The tail sits past the 32-token FTS highlight. The deadline page has
	// consulted the library only when that stored node text comes back.
	const tail = "TAILMARKER-dns-key-9f3a"
	body := "域名配置 hub3.maclaw.top 的解析记录在这里。" + strings.Repeat("填充字", 200) + tail
	if _, err := store.SaveText(ctx, TextSaveRequest{
		Title: marker,
		Text:  body,
	}); err != nil {
		t.Fatal(err)
	}
	var nodeID string
	if err := store.db.QueryRow(`SELECT id FROM document_nodes LIMIT 1`).Scan(&nodeID); err != nil {
		t.Fatal(err)
	}

	releaseCh := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCh) }) }
	emb := &blockingQueryEmbedder{
		model:   "deadline-model",
		started: make(chan struct{}),
		release: releaseCh,
	}
	t.Cleanup(func() {
		release()
		deadline := time.Now().Add(3 * time.Second)
		for interactiveQueryEmbedHeld.Load() != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	time.AfterFunc(3*time.Second, release)

	store.UseEmbedder(emb)
	if err := store.upsertEmbeddingMetadata(ctx, embeddingEntityNode, nodeID, emb.ModelID(), emb.Dim()); err != nil {
		t.Fatal(err)
	}

	query := "参考已保存的服务器资料查找域名配置"
	searchCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	results, err := store.Search(searchCtx, SearchOptions{
		Query: query, Limit: 5, Retrieval: knowledgeRetrievalHybrid,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("search returned %v after %s; a finished lexical read must survive a query embed that misses the deadline", err, elapsed)
	}
	if len(results) == 0 {
		t.Fatalf("search returned no hits after %s", elapsed)
	}
	if !nodeSnippetHas(results, tail) {
		t.Fatalf("deadline page kept the FTS highlight and dropped the stored node: %#v", snippetsOf(results))
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("search waited %s for the embedder; the deadline is 400ms", elapsed)
	}
	// The trusted read expands neighbors on the same context after Search.
	// That expansion is not a second consult: the deadline has already
	// expired, and the hits Search returned must still come back.
	attached, attachErr := store.AttachSearchNodeContext(searchCtx, query, results)
	if attachErr != nil {
		t.Fatalf("neighbor expansion after the deadline: %v", attachErr)
	}
	if len(attached) == 0 {
		t.Fatal("neighbor expansion dropped the lexical hits")
	}
	select {
	case <-emb.started:
	case <-time.After(2 * time.Second):
		t.Fatal("query embed did not start")
	}

	// The forward still holds the only interactive embed slot. The retry must
	// answer from the lexical read instead of queueing another forward.
	missCtx, missCancel := context.WithTimeout(ctx, 2*time.Second)
	missStart := time.Now()
	miss, missErr := store.Search(missCtx, SearchOptions{
		Query: "zzzz-not-in-the-library", Limit: 5, Retrieval: knowledgeRetrievalHybrid,
	})
	missCancel()
	if missErr != nil {
		t.Fatalf("second search: %v", missErr)
	}
	if len(miss) != 0 {
		t.Fatalf("second search hits = %#v", miss)
	}
	if waited := time.Since(missStart); waited > 800*time.Millisecond {
		t.Fatalf("second search waited %s behind the in-flight embed", waited)
	}
	if got := emb.embedCount(); got != 1 {
		t.Fatalf("embeds = %d, want 1 while the first forward is still running", got)
	}

	// Vector-only never read the library. A busy embed slot must not look
	// like an empty result.
	vecCtx, vecCancel := context.WithTimeout(ctx, 2*time.Second)
	vecStart := time.Now()
	_, vecErr := store.Search(vecCtx, SearchOptions{
		Query: query, Limit: 5, Retrieval: knowledgeRetrievalVector,
	})
	vecCancel()
	if !errors.Is(vecErr, errInteractiveQueryEmbedBusy) {
		t.Fatalf("vector-only search while the embed slot is busy returned %v", vecErr)
	}
	if waited := time.Since(vecStart); waited > 800*time.Millisecond {
		t.Fatalf("vector-only search waited %s behind the in-flight embed", waited)
	}
	if got := emb.embedCount(); got != 1 {
		t.Fatalf("embeds = %d, want 1 while the first forward is still running", got)
	}

	release()
	waitDeadline := time.Now().Add(3 * time.Second)
	for interactiveQueryEmbedHeld.Load() != 0 && time.Now().Before(waitDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if interactiveQueryEmbedHeld.Load() != 0 {
		t.Fatal("query embed slot was not released")
	}

	dead, deadCancel := context.WithCancel(ctx)
	deadCancel()
	if _, err := store.Search(dead, SearchOptions{Query: query, Limit: 5}); err == nil {
		t.Fatal("a cancelled context before the read must still fail")
	}

	live, liveErr := store.Search(ctx, SearchOptions{
		Query: query, Limit: 5, Retrieval: knowledgeRetrievalHybrid,
	})
	if liveErr != nil {
		t.Fatal(liveErr)
	}
	if len(live) == 0 {
		t.Fatal("live search lost the lexical hit")
	}
	if !nodeSnippetHas(live, tail) {
		t.Fatalf("live search dropped the stored node: %#v", snippetsOf(live))
	}
	if got := emb.embedCount(); got < 2 {
		t.Fatalf("embeds = %d, want the live search to embed again once the slot is free", got)
	}
}

func TestKeepFirstLexicalPageWhenWiderPassFails(t *testing.T) {
	first := []SearchResult{{ResultType: "node", NodeID: "first"}}
	wider := []SearchResult{{ResultType: "node", NodeID: "wider"}}
	if got := keepFirstLexicalPage(first, nil, errors.New("database is locked")); len(got) != 1 || got[0].NodeID != "first" {
		t.Fatalf("wider failure discarded the finished page: %#v", got)
	}
	if got := keepFirstLexicalPage(first, wider, nil); len(got) != 1 || got[0].NodeID != "wider" {
		t.Fatalf("wider page = %#v", got)
	}
}

func TestEmbeddingProbeReportsQueryErrors(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	has, err := store.hasCurrentModelEmbeddings(context.Background(), "probe-model", 2)
	if err != nil || has {
		t.Fatalf("missing vectors = %v %v", has, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	has, err = store.hasCurrentModelEmbeddings(cancelled, "probe-model", 2)
	if err == nil || has {
		t.Fatalf("cancelled probe = %v %v", has, err)
	}
}

func TestFinishedRecallKeepsEarlierLikeHits(t *testing.T) {
	recallErr := errors.New("database is locked")
	cards := []SearchResult{{ResultType: "card", CardID: "c1", Snippet: "已保存"}}
	got, err := finishedRecall(cards, recallErr)
	if !errors.Is(err, recallErr) || len(got) != 1 || got[0].CardID != "c1" {
		t.Fatalf("finished cards = %#v %v", got, err)
	}
	got, err = finishedRecall(nil, recallErr)
	if !errors.Is(err, recallErr) || got != nil {
		t.Fatalf("unread scan = %#v %v", got, err)
	}
	// The card scan finished, then the node scan failed. Those rows are not
	// part of the returned page, and the error must not hide the cards.
	page := appendFinishedRecall(nil, cards)
	if err := unreadRecallError(page, recallErr); err != nil || len(page) != 1 || page[0].CardID != "c1" {
		t.Fatalf("finished card scan treated as unread: %#v %v", page, err)
	}
	page = appendFinishedRecall(nil, nil)
	if err := unreadRecallError(page, recallErr); !errors.Is(err, recallErr) {
		t.Fatalf("empty recall hid %v", err)
	}
	same := []SearchResult{{ResultType: "card", CardID: "c1"}, {ResultType: "fact", FactID: "f1"}}
	page = appendFinishedRecall(cards, same)
	if len(page) != 2 || page[0].CardID != "c1" || page[1].FactID != "f1" {
		t.Fatalf("dedup = %#v", page)
	}
}

func TestUnreadRecallErrorDoesNotHideAnEmptyLibrary(t *testing.T) {
	recallErr := errors.New("like failed")
	if got := unreadRecallError(nil, recallErr); !errors.Is(got, recallErr) {
		t.Fatalf("empty lexical page hid %v", got)
	}
	hits := []SearchResult{{ResultType: "node", NodeID: "kept"}}
	if got := unreadRecallError(hits, recallErr); got != nil {
		t.Fatalf("recall failure discarded hits: %v", got)
	}
	if got := unreadRecallError(nil, nil); got != nil {
		t.Fatalf("finished empty scan = %v", got)
	}
}

func TestFinishSearchLeavesCallerPageOrder(t *testing.T) {
	page := []SearchResult{
		{ResultType: "node", NodeID: "low", Score: 1, Citation: "b", Snippet: "reranked-first"},
		{ResultType: "node", NodeID: "high", Score: 9, Citation: "a", Snippet: "reranked-second"},
	}
	got := finishSearchWithoutOptionalWork(SearchOptions{
		Query:       "how does the saved note differ",
		Limit:       5,
		ResultTypes: []string{"node"},
	}, page)
	if page[0].NodeID != "low" || page[1].NodeID != "high" {
		t.Fatalf("caller page reordered: %#v", page)
	}
	if len(got) != 2 || got[0].NodeID != "high" || got[1].NodeID != "low" {
		t.Fatalf("returned page = %#v", got)
	}
}

func nodeSnippetHas(results []SearchResult, needle string) bool {
	for _, result := range results {
		if result.ResultType == "node" && strings.Contains(result.Snippet, needle) {
			return true
		}
	}
	return false
}

func snippetsOf(results []SearchResult) []string {
	out := make([]string, 0, len(results))
	for _, result := range results {
		out = append(out, result.ResultType+":"+result.Snippet)
	}
	return out
}
