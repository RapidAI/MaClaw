package guiapp

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	_ "modernc.org/sqlite"
)

type guiExtractionQueueLLM struct{}

func (guiExtractionQueueLLM) ChatCall([]map[string]string) (string, error) { return `[]`, nil }
func (guiExtractionQueueLLM) IsConfigured() bool                           { return true }

func TestPostConversationPersistsExtractionBeforeCancellableWork(t *testing.T) {
	store, err := memory.NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Stop()
	extractor := memory.NewOnlineExtractor(store, guiExtractionQueueLLM{})
	extractor.SetQueuePauseChecker(func(string) bool { return true })
	defer extractor.Stop()
	store.SetOnlineExtractor(extractor)
	app := &App{memoryStore: store, testHomeDir: t.TempDir()}
	handler := &IMMessageHandler{app: app, memoryStore: store}
	history := []agent.ConversationEntry{
		{ID: "u1", Role: "user", Content: "remember the project convention"},
		{ID: "a1", Role: "assistant", Content: "understood"},
		{ID: "u2", Role: "user", Content: "use concise answers"},
		{ID: "a2", Role: "assistant", Content: "done"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	handler.runPostConversationProcessing(ctx, desktopUserID, "request-1", history, nil)
	dbPath := filepath.Join(filepath.Dir(store.Path()), "online_extraction_queue.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open extraction queue db: %v", err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT msg_id FROM online_extraction_queue_messages`)
	if err != nil {
		t.Fatalf("extraction outbox was not persisted to sqlite before cancellation: %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		seen[id] = true
	}
	for _, id := range []string{"u1", "a1", "u2", "a2"} {
		if !seen[id] {
			t.Fatalf("outbox missing message %s: %+v", id, seen)
		}
	}
}

func TestConversationExtractionIDsAreStableForLegacyEntries(t *testing.T) {
	history := []agent.ConversationEntry{
		{Role: "user", Content: "first", Timestamp: 123},
		{Role: "assistant", Content: "answer", Timestamp: 124},
	}
	first := convertHistoryToMessages(history, 10)
	second := convertHistoryToMessages(history, 10)
	for i := range first {
		if first[i].ID == "" || first[i].ID != second[i].ID {
			t.Fatalf("legacy extraction ID is not stable: %q vs %q", first[i].ID, second[i].ID)
		}
	}
	withID := convertHistoryToMessages([]agent.ConversationEntry{{ID: "stable-id", Role: "user", Content: "hello"}}, 10)
	if len(withID) != 1 || withID[0].ID != "stable-id" {
		t.Fatalf("existing conversation ID was not preserved: %+v", withID)
	}
}
