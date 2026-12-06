package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// localKnowledgeOneHitPayload is what the person's computer answers with
// when it holds one hit.
const localKnowledgeOneHitPayload = `{"ok":true,"query":"macmini","count":1,"results":[{"card_id":"card-local","card_title":"Mac mini","snippet":"192.168.1.155","score":1}]}`

// A service without a cloud store never searched the cloud library. The
// answer says so, instead of letting "nothing found" stand for a search that
// never happened.
func TestLocalKnowledgeSearchReportsAnUnavailableCloudLibrary(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: localKnowledgeOneHitPayload}, nil
	}
	localKnowledgeCloudSearch = nil

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_47f5d71d0cb9b98a"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Count       int            `json:"count"`
		Sources     map[string]int `json:"sources"`
		CloudStatus string         `json:"cloud_status"`
		Guidance    string         `json:"guidance"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Count != 1 {
		t.Fatalf("count = %d, the computer half must still answer", payload.Count)
	}
	if payload.CloudStatus != localKnowledgeCloudStatusSkipped {
		t.Fatalf("cloud_status = %q", payload.CloudStatus)
	}
	if payload.Sources["cloud"] != 0 {
		t.Fatalf("sources = %v", payload.Sources)
	}
	if !strings.Contains(payload.Guidance, "not available") {
		t.Fatalf("guidance = %q", payload.Guidance)
	}
}
