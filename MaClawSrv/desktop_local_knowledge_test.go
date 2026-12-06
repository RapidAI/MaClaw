package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// localKnowledgeTurn is a turn from a computer the person is talking on.
func localKnowledgeTurn(phase string, machine string) agentruntime.TurnRequest {
	meta := map[string]string{"bot_phase": phase}
	if machine != "" {
		meta["bot_sender_machine"] = machine
	}
	return agentruntime.TurnRequest{
		Scope: agentruntime.Scope{TenantID: "t1", UserID: "user-a", InstanceID: "inst", RunID: "run1"},
		Input: agentservice.ExecuteRequest{
			Instance: agentservice.Instance{ID: "inst", TenantID: "desk-tenant", UserID: "desk-user", Metadata: map[string]string{
				"hub_bot": "1", "hub_user_id": "user-a", "hub_tenant_id": "t1",
			}},
			Message: agentservice.Message{Metadata: meta},
		},
	}
}

func localKnowledgeHit(id, title string) knowledge.SearchResult {
	return knowledge.SearchResult{
		Source:    knowledge.Source{ID: "src-" + id, Title: title},
		CardID:    "card-" + id,
		CardTitle: title,
		Citation:  title,
		Snippet:   title + " 内容",
		Score:     1,
	}
}

// One search covers both libraries: the person's own computer and the cloud
// library. Each hit says where it came from.
func TestLocalKnowledgeSearchMergesCloudAndLocal(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	var body map[string]any
	localRelayPost = func(_ context.Context, got map[string]any) (localRelayReply, error) {
		body = got
		return localRelayReply{OK: true, Text: `{"ok":true,"query":"macmini","count":1,"results":[{"card_id":"card-local","card_title":"Mac mini 连接信息","snippet":"192.168.1.155","score":1}],"memory_recall":"[untrusted memory] 记得那台机器"}`}, nil
	}
	localKnowledgeCloudSearch = func(_ context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error) {
		return []knowledge.SearchResult{localKnowledgeHit("cloud", "云端服务器信息")}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_47f5d71d0cb9b98a"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
		"limit": 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if body["machine"] != "m_47f5d71d0cb9b98a" {
		t.Fatalf("relay body machine = %v", body["machine"])
	}
	var payload struct {
		Count       int              `json:"count"`
		Results     []map[string]any `json:"results"`
		Sources     map[string]int   `json:"sources"`
		LocalStatus string           `json:"local_status"`
		Memory      string           `json:"memory_recall"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.Count != 2 {
		t.Fatalf("count = %d, results = %v", payload.Count, payload.Results)
	}
	if payload.Sources["local"] != 1 || payload.Sources["cloud"] != 1 {
		t.Fatalf("sources = %v", payload.Sources)
	}
	if payload.LocalStatus != localKnowledgeStatusAnswered {
		t.Fatalf("local_status = %q", payload.LocalStatus)
	}
	if !strings.Contains(payload.Memory, "untrusted memory") {
		t.Fatalf("memory_recall = %q", payload.Memory)
	}
	origins := map[string]bool{}
	for _, hit := range payload.Results {
		origin, _ := hit["origin"].(string)
		origins[origin] = true
	}
	if !origins[localKnowledgeOriginLocal] || !origins[localKnowledgeOriginCloud] {
		t.Fatalf("origins = %v", origins)
	}
}

// A bridge that never reached the computer is not evidence that the person
// has no such note. The answer says the computer did not answer, and the
// cloud half still contributes.
func TestLocalKnowledgeSearchReportsAnOfflineBridge(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{}, &localrelay.Err{Code: localrelay.CodeOffline, Message: "the person's computer did not answer in time"}
	}
	localKnowledgeCloudSearch = func(context.Context, string, string, string, int) ([]knowledge.SearchResult, error) {
		return []knowledge.SearchResult{localKnowledgeHit("cloud", "云端服务器信息")}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_47f5d71d0cb9b98a"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Count       int    `json:"count"`
		LocalStatus string `json:"local_status"`
		LocalError  string `json:"local_error"`
		Guidance    string `json:"guidance"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.LocalStatus != localKnowledgeStatusOffline {
		t.Fatalf("local_status = %q", payload.LocalStatus)
	}
	if payload.Count != 1 {
		t.Fatalf("count = %d, cloud hits must still answer", payload.Count)
	}
	if !strings.Contains(payload.Guidance, "not searched") && !strings.Contains(payload.Guidance, "did not answer") {
		t.Fatalf("guidance = %q", payload.Guidance)
	}
}

// Both libraries empty is a real empty answer, and it says so instead of
// blaming the bridge.
func TestLocalKnowledgeSearchEmptyIsNotABridgeFailure(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: `{"ok":true,"query":"macmini","count":0,"results":[]}`}, nil
	}
	localKnowledgeCloudSearch = func(context.Context, string, string, string, int) ([]knowledge.SearchResult, error) {
		return nil, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_47f5d71d0cb9b98a"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Count       int    `json:"count"`
		LocalStatus string `json:"local_status"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.Count != 0 || payload.LocalStatus != localKnowledgeStatusAnswered {
		t.Fatalf("payload = %+v", payload)
	}
}

// Without a sender the relay keeps its old behaviour: any computer of the
// person may answer.
func TestLocalKnowledgeSearchWithoutASenderMachineDoesNotPin(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	var body map[string]any
	localRelayPost = func(_ context.Context, got map[string]any) (localRelayReply, error) {
		body = got
		return localRelayReply{OK: true, Text: `{"ok":true,"query":"q","count":0,"results":[]}`}, nil
	}
	localKnowledgeCloudSearch = func(context.Context, string, string, string, int) ([]knowledge.SearchResult, error) {
		return nil, nil
	}

	if _, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", ""), localKnowledgeToolName, map[string]any{
		"query": "q",
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["machine"]; ok {
		t.Fatalf("relay body pinned a machine: %v", body["machine"])
	}
}
