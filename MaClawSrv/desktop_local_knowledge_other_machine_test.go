package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// A turn the service resumed carries no sender machine, so the bridge
// answered on another computer of the same account. That computer holds
// another library: an empty page from it must not read as "the person has no
// such note" (2026-12-12: the bot told the person their own Windows held no
// Mac mini address after reading a different machine's library).
func TestLocalKnowledgeSearchNamesTheComputerItSearched(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Machine: "m_other", Text: `{"ok":true,"query":"macmini","count":0,"results":[]}`}, nil
	}
	localKnowledgeCloudSearch = func(context.Context, string, string, string, int) ([]knowledge.SearchResult, error) {
		return nil, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_sender"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Count        int    `json:"count"`
		Guidance     string `json:"guidance"`
		Sender       string `json:"sender_machine"`
		Local        string `json:"local_machine"`
		OtherMachine bool   `json:"answered_by_other_machine"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.Count != 0 {
		t.Fatalf("count = %d", payload.Count)
	}
	if payload.Sender != "m_sender" || payload.Local != "m_other" {
		t.Fatalf("sender=%q local=%q", payload.Sender, payload.Local)
	}
	if !payload.OtherMachine {
		t.Fatalf("answered_by_other_machine missing: %s", text)
	}
	if !strings.Contains(payload.Guidance, "m_other") || !strings.Contains(payload.Guidance, "m_sender") {
		t.Fatalf("guidance does not name both computers: %q", payload.Guidance)
	}
	if strings.Contains(payload.Guidance, knowledge.EmptySearchResultMessage) {
		t.Fatalf("guidance still reads as a plain empty result: %q", payload.Guidance)
	}
}

// A turn with no sender machine at all cannot claim the answering computer is
// the person's own, but it must still name the computer that was searched.
func TestLocalKnowledgeSearchWithoutSenderMachineStillNamesTheComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Machine: "m_other", Text: `{"ok":true,"query":"macmini","count":0,"results":[]}`}, nil
	}
	localKnowledgeCloudSearch = func(context.Context, string, string, string, int) ([]knowledge.SearchResult, error) {
		return nil, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", ""), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Guidance string `json:"guidance"`
		Local    string `json:"local_machine"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v\n%s", err, text)
	}
	if payload.Local != "m_other" {
		t.Fatalf("local_machine = %q", payload.Local)
	}
	if !strings.Contains(payload.Guidance, "m_other") {
		t.Fatalf("guidance does not name the searched computer: %q", payload.Guidance)
	}
	if !strings.Contains(payload.Guidance, "did not record which computer") {
		t.Fatalf("guidance does not say the sender computer is unknown: %q", payload.Guidance)
	}
	if strings.Contains(payload.Guidance, knowledge.EmptySearchResultMessage) {
		t.Fatalf("guidance still reads as a plain empty result: %q", payload.Guidance)
	}
}
