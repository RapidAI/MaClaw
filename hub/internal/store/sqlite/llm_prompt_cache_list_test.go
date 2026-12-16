package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestLLMPromptCacheRepositoryListRecentOmitsPayload(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	entries := []*store.LLMPromptCacheEntry{
		{CacheKey: "older", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h1", Payload: []byte("older-payload"), CreatedAt: now.Add(-time.Hour), AccessedAt: now.Add(-time.Hour)},
		{CacheKey: "newer", ProviderID: "p", Model: "m", Kind: "metadata", InputHash: "h2", Payload: []byte("newer-payload"), CreatedAt: now, AccessedAt: now},
	}
	for _, entry := range entries {
		if err := st.LLMPromptCache.Put(ctx, entry); err != nil {
			t.Fatalf("put %s: %v", entry.CacheKey, err)
		}
	}
	items, err := st.LLMPromptCache.ListRecent(ctx, 10)
	if err != nil {
		t.Fatalf("list recent: %v", err)
	}
	if len(items) != 2 || items[0].CacheKey != "newer" || items[1].CacheKey != "older" {
		t.Fatalf("unexpected recent items: %#v", items)
	}
	for _, item := range items {
		if len(item.Payload) != 0 {
			t.Fatalf("ListRecent must omit payload, got %q for %s", item.Payload, item.CacheKey)
		}
	}
	if items[0].PayloadBytes != int64(len("newer-payload")) {
		t.Fatalf("PayloadBytes = %d, want %d", items[0].PayloadBytes, len("newer-payload"))
	}
	got, err := st.LLMPromptCache.Get(ctx, "newer")
	if err != nil {
		t.Fatalf("get newer: %v", err)
	}
	if got == nil || string(got.Payload) != "newer-payload" {
		t.Fatalf("Get must still return payload, got %#v", got)
	}
}
