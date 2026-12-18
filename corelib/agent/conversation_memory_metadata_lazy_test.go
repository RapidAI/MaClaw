package agent

import (
	"path/filepath"
	"testing"
)

// Metadata-only accessors (semantic residue, parent execution tools, produced
// document) must not hydrate a SQLite session's whole transcript just to read
// or write one field. Hydrating here defeated lazy loading on every turn.
func TestConversationMetadataAccessorsDoNotHydrateTranscript(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	cm.Save("desktop-user:task", []ConversationEntry{
		{Role: "user", Content: "root"},
		{Role: "assistant", Content: "answer"},
	})
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reopened := NewPersistentConversationMemory(storePath)
	defer reopened.Stop()

	sh := reopened.metadataShard("desktop-user:task")
	sh.mu.RLock()
	session := sh.sessions["desktop-user:task"]
	if session == nil || session.entriesLoaded {
		sh.mu.RUnlock()
		t.Fatalf("reopened session should be metadata-only: %#v", session)
	}
	sh.mu.RUnlock()

	var loads []string
	prev := noteSessionEntriesLoad
	noteSessionEntriesLoad = func(userID string) { loads = append(loads, userID) }
	t.Cleanup(func() { noteSessionEntriesLoad = prev })

	reopened.SetSemanticSessionResidue("desktop-user:task", SemanticSessionResidue{
		Generation: 3,
		Status:     "open",
		Summary:    "继续执行",
		Needs:      []SemanticSessionResidueNeed{{ID: "need:one", Capability: "document.write.office"}},
	})
	if got, ok := reopened.SemanticSessionResidue("desktop-user:task"); !ok || got.Generation != 3 || got.Summary != "继续执行" {
		t.Fatalf("residue=%#v ok=%v", got, ok)
	}
	reopened.SetParentExecutionTools("desktop-user:task", []string{"bash", "ssh"})
	if names, known := reopened.ParentExecutionTools("desktop-user:task"); !known || len(names) != 2 || names[0] != "bash" {
		t.Fatalf("parent tools=%v known=%v", names, known)
	}
	reopened.SetProducedDocument("desktop-user:task", PersistedProducedDocument{
		CanonicalPath: filepath.Join("workspace", "report.pdf"),
		Format:        "pdf",
		Digest:        "0123456789abcdef0123456789abcdef",
	})
	if doc, ok := reopened.ProducedDocument("desktop-user:task"); !ok || doc.Format != "pdf" {
		t.Fatalf("doc=%#v ok=%v", doc, ok)
	}
	reopened.ClearParentExecutionTools("desktop-user:task")
	reopened.ClearProducedDocument("desktop-user:task")
	reopened.ClearSemanticSessionResidue("desktop-user:task")

	if len(loads) != 0 {
		t.Fatalf("metadata accessors hydrated transcript: %v", loads)
	}
	sh.mu.RLock()
	session = sh.sessions["desktop-user:task"]
	if session == nil || session.entriesLoaded {
		sh.mu.RUnlock()
		t.Fatalf("metadata accessors left transcript loaded: %#v", session)
	}
	sh.mu.RUnlock()

	// The transcript rows must also survive a metadata-only flush.
	if err := reopened.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if len(loads) != 0 {
		t.Fatalf("metadata flush hydrated transcript: %v", loads)
	}
	entries := reopened.LoadActiveBranch("desktop-user:task")
	if len(entries) != 2 || entries[0].Content != "root" || entries[1].Content != "answer" {
		t.Fatalf("entries after metadata flush = %#v", entries)
	}

	// A metadata-only session that never had entries must persist its fields
	// without inventing a transcript, and later appends still work.
	reopened.SetParentExecutionTools("desktop-user:metadata-only", []string{"bash"})
	if err := reopened.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reopened.Append("desktop-user:metadata-only", ConversationEntry{Role: "user", Content: "later"})
	if err := reopened.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reopened.Stop()

	again := NewPersistentConversationMemory(storePath)
	defer again.Stop()
	names, known := again.ParentExecutionTools("desktop-user:metadata-only")
	if !known || len(names) != 1 || names[0] != "bash" {
		t.Fatalf("reloaded parent tools=%v known=%v", names, known)
	}
	if got := again.LoadActiveBranch("desktop-user:metadata-only"); len(got) != 1 || got[0].Content != "later" {
		t.Fatalf("reloaded entries=%#v", got)
	}
}
