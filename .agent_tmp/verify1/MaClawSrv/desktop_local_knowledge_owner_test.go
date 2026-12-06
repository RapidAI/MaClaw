package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The cloud half must ask under the identity the turn runs as: the desktop
// space that owns this bot. Asking under any other owner reads somebody
// else's rows, and asking under none of them reads an empty library while
// the person's own rows sit there.
func TestLocalKnowledgeSearchUsesTheTurnOwnerForTheCloudHalf(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: `{"ok":true,"query":"q","count":0,"results":[]}`}, nil
	}
	var owners []string
	localKnowledgeCloudSearch = func(_ context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error) {
		owners = append(owners, tenantID+"/"+ownerID)
		return []knowledge.SearchResult{localKnowledgeHit("cloud", "cloud row")}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_47f5d71d0cb9b98a"), localKnowledgeToolName, map[string]any{
		"query": "q",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := "desk-tenant/desk-user"
	found := false
	for _, owner := range owners {
		if owner == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("cloud half asked under %v, want the turn owner %q", owners, want)
	}

	var payload struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	for _, hit := range payload.Results {
		if hit["origin"] == localKnowledgeOriginCloud {
			return
		}
	}
	t.Fatalf("no hit marked origin=cloud: %v", payload.Results)
}
