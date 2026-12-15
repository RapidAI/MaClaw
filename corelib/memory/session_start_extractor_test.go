package memory

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type sessionStartExtractorTestLLM struct {
	response string
}

func (l sessionStartExtractorTestLLM) ChatCall(messages []map[string]string) (string, error) {
	return l.response, nil
}

func (l sessionStartExtractorTestLLM) IsConfigured() bool { return true }

func TestSessionStartExtractorStoresDerivedArtifactMetadata(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	extractor := NewSessionStartExtractor(store, sessionStartExtractorTestLLM{
		response: "# Previous session\n- Important workflow evidence for future recall.",
	})
	extractor.extract(context.Background(), "owner-a", []ConversationMessage{
		{Role: "user", Content: "continue the memory consolidation work"},
		{Role: "assistant", Content: "I inspected the consolidation code and tests."},
		{Role: "tool", Content: "go test ./corelib/memory"},
		{Role: "assistant", Content: "The tests passed and the next step is metadata coverage."},
	})

	entries := store.List(CategoryTaskArtifact, "workflow evidence")
	if len(entries) != 1 {
		t.Fatalf("expected one session-start artifact, got %+v", entries)
	}
	entry := entries[0]
	if entry.SourceType != "session_start_extraction" || entry.DerivedKind != "summary:session_start" {
		t.Fatalf("unexpected source/derived metadata: %+v", entry)
	}
	if entry.Boundary == nil || entry.Boundary.OwnerID != "owner-a" || entry.Boundary.SourceScope != "session_start_extraction" {
		t.Fatalf("unexpected boundary: %+v", entry.Boundary)
	}
}

type contextualSessionStartExtractorTestLLM struct {
	called bool
}

func (l *contextualSessionStartExtractorTestLLM) ChatCall(messages []map[string]string) (string, error) {
	return "", nil
}

func (l *contextualSessionStartExtractorTestLLM) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	l.called = true
	return "# Previous session\n- Important workflow evidence for future recall.", ctx.Err()
}

func (l *contextualSessionStartExtractorTestLLM) IsConfigured() bool { return true }

func TestSessionStartExtractorHonorsCanceledContext(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	llm := &contextualSessionStartExtractorTestLLM{}
	extractor := NewSessionStartExtractor(store, llm)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	extractor.MaybeExtract(ctx, "owner-a", []ConversationMessage{
		{Role: "user", Content: "continue the memory consolidation work"},
		{Role: "assistant", Content: strings.Repeat("substantial assistant result ", 8)},
		{Role: "user", Content: "next"},
		{Role: "assistant", Content: strings.Repeat("another substantial result ", 8)},
		{Role: "tool", Content: "go test ./corelib/memory"},
		{Role: "assistant", Content: strings.Repeat("final substantial result ", 8)},
	})
	if llm.called {
		t.Fatal("canceled context still reached LLM")
	}
}

type countingSessionExtractorLLM struct {
	calls int
}

func (l *countingSessionExtractorLLM) ChatCall(messages []map[string]string) (string, error) {
	l.calls++
	return "# DeepSeek deployment\n- Updated summary version " + string(rune('0'+l.calls)), nil
}

func (l *countingSessionExtractorLLM) IsConfigured() bool { return true }

func TestSessionStartExtractorUpdatesSameSessionInPlaceAndThrottlesSmallGrowth(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	llm := &countingSessionExtractorLLM{}
	extractor := NewSessionStartExtractor(store, llm)

	base := []ConversationMessage{
		{Role: "user", Content: "Deploy DeepSeek 4.1 Flash on cluster nodes 192.168.1.201 and 202"},
		{Role: "assistant", Content: strings.Repeat("Checked GPU and NCCL topology across cluster nodes. ", 4)},
		{Role: "user", Content: "Proceed with model download"},
		{Role: "assistant", Content: "Downloading weights to /data/models/deepseek-v4.1-flash."},
		{Role: "tool", Content: "download ok"},
		{Role: "assistant", Content: "Weights verified on node 201."},
	}
	extractor.MaybeExtract(context.Background(), "desktop-user", base)
	if llm.calls != 1 {
		t.Fatalf("calls after initial extract = %d, want 1", llm.calls)
	}

	// Small growth (+2 entries) for the same session should be throttled.
	smallGrowth := append(append([]ConversationMessage(nil), base...),
		ConversationMessage{Role: "user", Content: "check status"},
		ConversationMessage{Role: "assistant", Content: "Still running."},
	)
	extractor.MaybeExtract(context.Background(), "desktop-user", smallGrowth)
	if llm.calls != 1 {
		t.Fatalf("small growth should be throttled, calls = %d, want 1", llm.calls)
	}

	// Significant growth (+6 entries) should re-extract AND update the single
	// existing entry in place (still 1 entry in the store, not 2).
	bigGrowth := append(append([]ConversationMessage(nil), base...),
		ConversationMessage{Role: "user", Content: "step 2"},
		ConversationMessage{Role: "assistant", Content: "Started vLLM server on 201."},
		ConversationMessage{Role: "user", Content: "step 3"},
		ConversationMessage{Role: "assistant", Content: "Started worker on 202."},
		ConversationMessage{Role: "user", Content: "step 4"},
		ConversationMessage{Role: "assistant", Content: "Health check passed."},
	)
	extractor.MaybeExtract(context.Background(), "desktop-user", bigGrowth)
	if llm.calls != 2 {
		t.Fatalf("calls after significant growth = %d, want 2", llm.calls)
	}
	entries := store.List(CategoryTaskArtifact, "")
	if len(entries) != 1 {
		t.Fatalf("expected 1 updated session summary in place, got %d: %+v", len(entries), entries)
	}
	if !strings.Contains(entries[0].Content, "version 2") {
		t.Fatalf("entry was not updated in place: %q", entries[0].Content)
	}
}

type failOnceSessionExtractorLLM struct {
	calls int
}

func (l *failOnceSessionExtractorLLM) ChatCall(messages []map[string]string) (string, error) {
	l.calls++
	if l.calls == 1 {
		return "", errors.New("429 rate limited")
	}
	return "# Retry succeeded\n- Recovered summary after transient error.", nil
}

func (l *failOnceSessionExtractorLLM) IsConfigured() bool { return true }

func TestSessionStartExtractorRetriesAfterFailedExtraction(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	llm := &failOnceSessionExtractorLLM{}
	extractor := NewSessionStartExtractor(store, llm)
	msgs := []ConversationMessage{
		{Role: "user", Content: "Investigate high context load"},
		{Role: "assistant", Content: strings.Repeat("Analyzed logs and memory database entries in detail. ", 4)},
		{Role: "user", Content: "Fix it"},
		{Role: "assistant", Content: "Applying compaction cap."},
		{Role: "tool", Content: "go test ok"},
		{Role: "assistant", Content: "All checks passed."},
	}

	extractor.MaybeExtract(context.Background(), "desktop-user", msgs)
	if llm.calls != 1 {
		t.Fatalf("first attempt calls = %d, want 1", llm.calls)
	}
	if got := len(store.List(CategoryTaskArtifact, "")); got != 0 {
		t.Fatalf("expected 0 entries after failed LLM call, got %d", got)
	}

	// Retry on the same history must NOT be blocked by the failed attempt's throttle.
	extractor.MaybeExtract(context.Background(), "desktop-user", msgs)
	if llm.calls != 2 {
		t.Fatalf("retry attempt calls = %d, want 2", llm.calls)
	}
	if got := len(store.List(CategoryTaskArtifact, "")); got != 1 {
		t.Fatalf("expected 1 entry after retry succeeded, got %d", got)
	}
}

func TestSessionAnchorSkipsCompactionCheckpoints(t *testing.T) {
	checkpointPrefix := "[context_checkpoint]\nEarlier conversation history was spilled to a lossless handle."
	sessionA := []ConversationMessage{
		{Role: "user", Content: checkpointPrefix},
		{Role: "user", Content: "Deploy DeepSeek 4.1 Flash on cluster nodes"},
		{Role: "assistant", Content: "Done."},
	}
	sessionB := []ConversationMessage{
		{Role: "user", Content: checkpointPrefix},
		{Role: "user", Content: "Audit PostgreSQL replication lag"},
		{Role: "assistant", Content: "Done."},
	}
	uncompactedA := []ConversationMessage{
		{Role: "user", Content: "Deploy DeepSeek 4.1 Flash on cluster nodes"},
		{Role: "assistant", Content: "Working."},
	}

	anchorA := sessionAnchor(sessionA)
	anchorB := sessionAnchor(sessionB)
	if anchorA == anchorB {
		t.Fatalf("distinct compacted sessions collided on checkpoint boilerplate anchor %q", anchorA)
	}
	if anchorA != sessionAnchor(uncompactedA) {
		t.Fatalf("compacted session anchor %q drifted from pre-compaction anchor %q", anchorA, sessionAnchor(uncompactedA))
	}
}

type blockingFailSessionExtractorLLM struct {
	mu      sync.Mutex
	blocked bool
	started chan struct{}
	release chan struct{}
}

func (l *blockingFailSessionExtractorLLM) ChatCall(messages []map[string]string) (string, error) {
	l.mu.Lock()
	first := !l.blocked
	if first {
		l.blocked = true
	}
	l.mu.Unlock()
	if first {
		close(l.started)
		<-l.release
		return "", errors.New("stale run failed")
	}
	return "# Newer summary\n- Succeeded concurrently.", nil
}

func (l *blockingFailSessionExtractorLLM) IsConfigured() bool { return true }

func TestSessionStartExtractorFailedOlderRunDoesNotClobberNewerThrottle(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()

	llm := &blockingFailSessionExtractorLLM{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	extractor := NewSessionStartExtractor(store, llm)

	base := []ConversationMessage{
		{Role: "user", Content: "Concurrent session extraction test"},
		{Role: "assistant", Content: strings.Repeat("Substantial assistant content for extraction. ", 4)},
		{Role: "user", Content: "step 2"},
		{Role: "assistant", Content: "step 2 reply"},
		{Role: "tool", Content: "ok"},
		{Role: "assistant", Content: "done 1"},
	}
	newer := append(append([]ConversationMessage(nil), base...),
		ConversationMessage{Role: "user", Content: "step 3"},
		ConversationMessage{Role: "assistant", Content: "reply 3"},
		ConversationMessage{Role: "user", Content: "step 4"},
		ConversationMessage{Role: "assistant", Content: "reply 4"},
		ConversationMessage{Role: "user", Content: "step 5"},
		ConversationMessage{Role: "assistant", Content: "reply 5"},
	)

	doneOld := make(chan struct{})
	go func() {
		defer close(doneOld)
		extractor.MaybeExtract(context.Background(), "desktop-user", base)
	}()
	<-llm.started

	// Newer run advances extractedLen to 12 and succeeds while older run (len=6) is in flight.
	extractor.MaybeExtract(context.Background(), "desktop-user", newer)
	close(llm.release)
	<-doneOld

	anchorKey := "desktop-user|" + sessionAnchor(base)
	extractor.mu.Lock()
	gotLen := extractor.extractedLen[anchorKey]
	extractor.mu.Unlock()
	if gotLen != len(newer) {
		t.Fatalf("failed older run clobbered newer throttle length: got %d, want %d", gotLen, len(newer))
	}
}
