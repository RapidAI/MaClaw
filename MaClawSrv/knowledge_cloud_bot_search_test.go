package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// The last mile of the automatic update: a note that was written on the
// person's computer and pushed to the account's library must be answerable
// by the bot WHILE THAT COMPUTER IS UNREACHABLE, and the answer must still
// say which computer the note was written on.
//
// The push itself is the GUI's job and the forwarding is the Hub's; this
// test covers what the person actually asked for: the bot finds the note
// about that machine, and the note does not lose its computer on the way.
func TestBotFindsThePushedNoteWhileTheComputerIsOffline(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	// The person's computer does not answer: it is asleep, or the app is
	// closed. The relay half is empty, and that is not evidence that the
	// person never wrote the note down.
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{}, &localrelay.Err{Code: localrelay.CodeOffline, Message: "the person's computer did not answer in time"}
	}

	// The library the bot reads: the account's own library, into which the
	// pushed package was imported (owner = the account the turn runs as).
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	imported := knowledge.ImportPackageSources(context.Background(), store, []knowledge.PackageSource{{
		ID:        "ksrc_macmini",
		Kind:      "text",
		Title:     "Mac mini 连接信息",
		Content:   "the intranet box lives at 192.168.1.155",
		MachineID: "m_macmini",
	}}, knowledge.PackageImportOptions{
		OwnerID:  "desk-user",
		TenantID: "desk-tenant",
	})
	if imported.Imported != 1 {
		t.Fatalf("imported %d notes, want 1: %+v", imported.Imported, imported.Warnings)
	}
	if len(imported.ImportedSourceIDs) != 1 {
		t.Fatalf("the import reported %v", imported.ImportedSourceIDs)
	}
	// The library mints its own source id (the pusher keeps the mapping
	// book), so the note is looked up under the id the import reported.
	machines, err := store.SourceMachines(context.Background(), []string{imported.ImportedSourceIDs[0]})
	if err != nil {
		t.Fatalf("SourceMachines: %v", err)
	}
	if machines[imported.ImportedSourceIDs[0]] != "m_macmini" {
		t.Fatalf("the pushed note lost the computer it was written on: %q", machines[imported.ImportedSourceIDs[0]])
	}

	localKnowledgeCloudSearch = func(ctx context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error) {
		return store.Search(ctx, knowledge.SearchOptions{
			Query:    query,
			TenantID: tenantID,
			OwnerID:  ownerID,
			Limit:    limit,
		})
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_macmini"), localKnowledgeToolName, map[string]any{
		"query": "192.168.1.155",
	})
	if err != nil {
		t.Fatalf("InvokeTool: %v", err)
	}
	var payload struct {
		Count  int              `json:"count"`
		Local  string           `json:"local_status"`
		Source map[string]any   `json:"sources"`
		Cloud  string           `json:"cloud_status"`
		Result []map[string]any `json:"results"`
		Text   string           `json:"guidance"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.Local != localKnowledgeStatusOffline {
		t.Fatalf("local_status = %q, want %q", payload.Local, localKnowledgeStatusOffline)
	}
	if payload.Count == 0 {
		t.Fatalf("the bot found nothing while the computer was offline: %s", text)
	}
	found := false
	for _, hit := range payload.Result {
		if machine, _ := hit["source_machine"].(string); machine == "m_macmini" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the answer does not name the computer the note was written on: %s", text)
	}
	// The answer says where the hits came from, so the model does not read
	// the person's own computer as the cloud library.
	if payload.Source[localKnowledgeOriginCloud] == 0 {
		t.Fatalf("the cloud library is not counted: %s", text)
	}
	if !strings.Contains(payload.Text, "not searched") && !strings.Contains(payload.Text, "did not answer") {
		t.Fatalf("the answer does not tell the model the computer was unreachable: %q", payload.Text)
	}
}
