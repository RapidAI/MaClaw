package llmcache

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestCacheDoesNotServeExpiredRepositoryEntry(t *testing.T) {
	now := time.Now().UTC()
	expired := now.Add(-time.Second)
	repo := &mockRepo{items: map[string]*store.LLMPromptCacheEntry{
		"k": {CacheKey: "k", Payload: []byte("stale"), PayloadBytes: 5, ExpiresAt: &expired, CreatedAt: now.Add(-time.Hour), AccessedAt: now.Add(-time.Hour)},
	}}
	cache := New(repo, Config{MemoryMaxEntries: 4, MemoryMaxBytes: 64})
	got, err := cache.Get(context.Background(), "k")
	if err != nil || got != nil {
		t.Fatalf("Get(expired) = %#v/%v, want nil/nil", got, err)
	}
	if _, exists := repo.items["k"]; exists {
		t.Fatal("expired repository entry was not deleted")
	}
	status, err := cache.Status(context.Background(), now)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.MemoryEntries != 0 {
		t.Fatalf("expired entry promoted into memory: %#v", status)
	}
}
