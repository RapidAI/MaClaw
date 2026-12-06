package main

// The readable source list is capped per scope, so a library past the cap
// shows only part of itself. The list must say that: the desktop's sync
// reads a row that is missing from the list as a note that was deleted, and
// that reading would drop a note that is still in the cloud.

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestListReadableKnowledgeSourcesReportsATruncatedList(t *testing.T) {
	ctx := context.Background()
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	for _, text := range []string{"truncated one", "truncated two"} {
		if _, err := store.SaveText(ctx, knowledge.TextSaveRequest{Text: text, Title: text, TenantID: "tenant-a", OwnerID: "user-a"}); err != nil {
			t.Fatalf("SaveText: %v", err)
		}
	}

	previous := maxReadableKnowledgeSourcesPerScope
	maxReadableKnowledgeSourcesPerScope = 1
	t.Cleanup(func() { maxReadableKnowledgeSourcesPerScope = previous })

	server := &HTTPServer{knowledgeMgr: &knowledgeStoreManager{store: store}}
	sources, truncated, err := server.listReadableKnowledgeSourcesWithTruncation(ctx, agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"})
	if err != nil {
		t.Fatalf("listReadableKnowledgeSourcesWithTruncation: %v", err)
	}
	if len(sources) != 1 {
		t.Fatalf("expected the list to be cut short, got %d rows", len(sources))
	}
	if !truncated {
		t.Fatal("a list cut short was not reported as truncated")
	}

	// A list that fits is complete, and says so.
	maxReadableKnowledgeSourcesPerScope = 5000
	sources, truncated, err = server.listReadableKnowledgeSourcesWithTruncation(ctx, agentservice.Principal{TenantID: "tenant-a", UserID: "user-a"})
	if err != nil {
		t.Fatalf("listReadableKnowledgeSourcesWithTruncation: %v", err)
	}
	if len(sources) != 2 || truncated {
		t.Fatalf("expected a complete list of two rows, got %d rows truncated=%v", len(sources), truncated)
	}
}
